package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// An answer that carries every stored day with its note can be larger than the
// server's memory, so it is read and written part by part.
const (
	// concurrentHistoryReads is how many requests at once hold a whole history
	// in memory, one per account; the others wait their turn (historygate).
	concurrentHistoryReads = 4
	// concurrentLongAnswers is how many long answers are on their way at once,
	// one per account. Each holds one part.
	concurrentLongAnswers = 16
	// longAnswerDays is how many days an answer may hold without a turn: a
	// calendar month, which one part covers.
	longAnswerDays = 31
	// wholeAnswerBytes is how much of a long answer is built before the first
	// byte goes out. An answer that ends within it is sent whole, with its
	// length, and an error within it still gets a mapped error response.
	wholeAnswerBytes = 256 << 10
)

// answerPart returns the next bytes of an answer, or io.EOF after the last ones.
type answerPart func(ctx context.Context) ([]byte, error)

// errAnswerSessionEnded breaks an answer off because the session it was asked
// with no longer stands.
var errAnswerSessionEnded = errors.New("the session ended while its answer was on the way")

// errAnswerClientLeft is the end of an answer whose client left, or read it more
// slowly than the server's write timeout allows.
var errAnswerClientLeft = errors.New("the client left while its answer was on the way")

// historyReadTurns gives every request a turn it takes with its first
// whole-history read and holds until it is answered.
func historyReadTurns(gate *historygate.Gate) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx, end := gate.Bind(c.Context())
		defer end()
		c.SetContext(ctx)
		return c.Next()
	}
}

// sendInParts answers with the parts next yields. days is how many days the
// answer covers. An error it returns means nothing was sent. One that comes
// later breaks the download off, so a client cannot take a cut file for a whole
// one. A session that was signed out, or whose account was cleared or deleted,
// gets no further part. Unless sendInParts returns an error, onEnd is called
// once when the answer ends: with nil after the last part, else with the reason.
func (handler *Handler) sendInParts(c fiber.Ctx, owner uint, days int, next answerPart, onEnd func(error)) error {
	checkSession := handler.sessionCheck(c)
	return handler.sendParts(c, owner, days, func(ctx context.Context) ([]byte, error) {
		if err := checkSession(ctx); err != nil {
			return nil, err
		}
		return next(ctx)
	}, onEnd)
}

// sessionCheck returns the check authenticateRequest made of this request's
// session, to be made again after the handler has returned.
func (handler *Handler) sessionCheck(c fiber.Ctx) func(context.Context) error {
	token, tokenErr := handler.decodeSealedAuthCookieToken(handler.requestSealedCookie(c, authCookieSpec))
	return func(ctx context.Context) error {
		if tokenErr != nil {
			return errAnswerSessionEnded
		}
		_, _, err := handler.authService.ResolveAuthSession(ctx, handler.secretKey, token, time.Now())
		if err != nil && !errors.Is(err, services.ErrAuthSessionLookupFailed) {
			return errAnswerSessionEnded
		}
		return err
	}
}

// unsentAnswerSpec maps an error sendInParts returned: a session that ended
// before the first byte is a refusal, anything else is the given failed read.
func unsentAnswerSpec(err error, failedRead APIErrorSpec) APIErrorSpec {
	if errors.Is(err, errAnswerSessionEnded) {
		return unauthorizedErrorSpec()
	}
	return failedRead
}

func (handler *Handler) sendParts(c fiber.Ctx, owner uint, days int, next answerPart, onEnd func(error)) error {
	var release func()
	streaming := false
	defer func() {
		if !streaming && release != nil {
			release()
		}
	}()
	takeTurn := func() (err error) {
		release, err = handler.longAnswers.Acquire(c.Context(), owner)
		return err
	}
	long := days > longAnswerDays
	if long {
		if err := takeTurn(); err != nil {
			return err
		}
	}

	var built []byte
	for len(built) < wholeAnswerBytes {
		part, err := next(c.Context())
		if errors.Is(err, io.EOF) {
			onEnd(nil)
			return c.Send(built)
		}
		if err != nil {
			return err
		}
		built = append(built, part...)
	}
	// Days added since the answer was planned can make a short one long.
	if !long {
		if err := takeTurn(); err != nil {
			return err
		}
	}

	// The request's own context ends with the handler, before the body is
	// written, so the stream gets the same budget of its own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), RequestBudget)
	finish := sync.OnceFunc(func() {
		cancel()
		release()
	})
	context.AfterFunc(ctx, finish)
	streaming = true
	stream := &partStream{ctx: ctx, next: next, built: built, finish: finish, onEnd: onEnd}
	// The server closes the body of a HEAD unread, which is not a client leaving.
	if c.Method() == fiber.MethodHead {
		stream.tell(nil)
	}
	return c.SendStream(stream)
}

// partStream is the body of a long answer.
type partStream struct {
	ctx    context.Context
	next   answerPart
	built  []byte
	ended  error
	finish func()
	onEnd  func(error)
	told   sync.Once
}

// Read runs after the handler has returned, outside the recover middleware, so
// it answers a panic itself: one here would otherwise end the process.
func (stream *partStream) Read(into []byte) (count int, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			count, err = 0, stream.end(fmt.Errorf("panic while building an answer: %v", recovered))
		}
	}()
	for len(stream.built) == 0 {
		if stream.ended != nil {
			return 0, stream.ended
		}
		part, err := stream.next(stream.ctx)
		if err != nil {
			return 0, stream.end(err)
		}
		stream.built = part
	}
	count = copy(into, stream.built)
	stream.built = stream.built[count:]
	return count, nil
}

func (stream *partStream) end(err error) error {
	clientLeft := errors.Is(stream.ctx.Err(), context.Canceled)
	switch {
	case errors.Is(err, io.EOF):
		stream.tell(nil)
	case clientLeft:
		stream.tell(errAnswerClientLeft)
	case errors.Is(err, errAnswerSessionEnded):
		log.Print("answer broken off: its session ended")
		stream.tell(err)
	default:
		log.Print("answer broken off: a later part could not be read")
		stream.tell(err)
	}
	stream.ended = err
	stream.finish()
	return err
}

// Close is called by the server when the body was sent or is no longer wanted.
func (stream *partStream) Close() error {
	stream.tell(errAnswerClientLeft)
	stream.finish()
	return nil
}

// tell passes on the first end of the answer; a later one changes nothing.
func (stream *partStream) tell(err error) {
	stream.told.Do(func() { stream.onEnd(err) })
}

// jsonArray is a JSON document split around the one array in it that is written
// in parts.
type jsonArray struct {
	head, tail []byte
	// itemIndent goes before every item and endIndent before the closing
	// bracket of a non-empty array.
	itemIndent, endIndent string
}

// jsonArrayParts writes the document with the items next yields.
func jsonArrayParts[Item any](document jsonArray, next func(ctx context.Context) ([]Item, error), encode func(Item) ([]byte, error)) answerPart {
	opened, filled, closed := false, false, false
	return func(ctx context.Context) ([]byte, error) {
		if closed {
			return nil, io.EOF
		}
		items, err := next(ctx)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		var part bytes.Buffer
		if !opened {
			opened = true
			part.Write(document.head)
			part.WriteByte('[')
		}
		if err != nil {
			closed = true
			if filled {
				part.WriteString(document.endIndent)
			}
			part.WriteByte(']')
			part.Write(document.tail)
			return part.Bytes(), nil
		}
		for _, item := range items {
			encoded, err := encode(item)
			if err != nil {
				return nil, err // codecov:ignore -- unreachable: the day DTOs always marshal
			}
			if filled {
				part.WriteByte(',')
			}
			filled = true
			part.WriteString(document.itemIndent)
			part.Write(encoded)
		}
		return part.Bytes(), nil
	}
}
