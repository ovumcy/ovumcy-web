package api

import (
	"maps"
	"strconv"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

const (
	// MaxConcurrentLargeRestores is how many restores past
	// MaxOrdinaryRequestBodyBytes the server takes at once, one per account.
	// fasthttp sets the declared body aside as soon as the head is in, so
	// without this a signed-in client could stall a few dozen uploads and take
	// the whole 512 MiB the example stacks give the app.
	MaxConcurrentLargeRestores = 2

	// restoreUploadSlotLifetime ends a slot whose request never came back to
	// ReleaseRestoreUpload (fasthttp reports a few broken connections to nobody).
	// It outlasts the server's 30-second read limit plus RequestBudget, so a
	// restore still running keeps its slot.
	restoreUploadSlotLifetime = 2 * time.Minute

	// restoreUploadRetryAfter is the longest a stalled upload keeps its slot:
	// the server's read limit.
	restoreUploadRetryAfter = 30 * time.Second
)

// restoreUploadSlots holds the restores in progress, keyed by the request head:
// it is the only thing fasthttp hands to its HeaderReceived callback, and the
// handler and the server's error handler get the same one.
type restoreUploadSlots struct {
	mu   sync.Mutex
	held map[*fasthttp.RequestHeader]restoreUploadSlot
}

type restoreUploadSlot struct {
	userID  uint
	expires time.Time
}

// take gives a new request a slot when its account has none and the server has
// one left.
func (slots *restoreUploadSlots) take(request *fasthttp.RequestHeader, userID uint, now time.Time) bool {
	slots.mu.Lock()
	defer slots.mu.Unlock()
	maps.DeleteFunc(slots.held, func(_ *fasthttp.RequestHeader, slot restoreUploadSlot) bool {
		return !now.Before(slot.expires)
	})
	// fasthttp reuses a head once its request is over, so a slot already on it
	// is a finished request's.
	delete(slots.held, request)
	if len(slots.held) >= MaxConcurrentLargeRestores {
		return false
	}
	for _, slot := range slots.held {
		if slot.userID == userID {
			return false
		}
	}
	if slots.held == nil {
		slots.held = make(map[*fasthttp.RequestHeader]restoreUploadSlot, MaxConcurrentLargeRestores)
	}
	slots.held[request] = restoreUploadSlot{userID: userID, expires: now.Add(restoreUploadSlotLifetime)}
	return true
}

func (slots *restoreUploadSlots) release(request *fasthttp.RequestHeader) {
	slots.mu.Lock()
	defer slots.mu.Unlock()
	delete(slots.held, request)
}

func (slots *restoreUploadSlots) holds(request *fasthttp.RequestHeader) bool {
	slots.mu.Lock()
	defer slots.mu.Unlock()
	_, ok := slots.held[request]
	return ok
}

// restoreNeedsSlot reports whether the head announces a body that may take more
// memory than an ordinary request: a longer one, one of undeclared length, or a
// compressed one, whose decoded size is unknown.
func restoreNeedsSlot(header *fasthttp.RequestHeader) bool {
	length := header.ContentLength()
	return length > MaxOrdinaryRequestBodyBytes || length == -1 || len(headerContentCodings(header)) != 0
}

// ReleaseRestoreUpload ends the request's restore slot, if it has one, and drops
// a body buffer larger than an ordinary request needs: fasthttp would keep it
// for the connection's next request, and then for another connection's.
func (handler *Handler) ReleaseRestoreUpload(request *fasthttp.Request) {
	request.ReleaseBody(MaxOrdinaryRequestBodyBytes)
	handler.restoreUploads.release(&request.Header)
}

// RespondRequestBodyOverLimit answers a body past its cap. A restore within the
// app's BodyLimit is not too large: it got the ordinary cap because its session
// cookie does not verify (401) or because no slot was free (429). Everything
// else is a 413. A body of undeclared length that the server stopped reading
// does not come here: see newOvumcyErrorHandler.
func (handler *Handler) RespondRequestBodyOverLimit(c fiber.Ctx) error {
	header := &c.Request().Header
	if !isRestoreRequest(header) || header.ContentLength() > c.App().Config().BodyLimit || handler.restoreUploads.holds(header) {
		return handler.RespondRequestEntityTooLarge(c)
	}
	if _, signedIn := handler.requestHeadSessionOwner(header); !signedIn {
		return handler.respondGlobalMappedError(c, unauthorizedErrorSpec())
	}
	if !restoreNeedsSlot(header) {
		return handler.RespondRequestEntityTooLarge(c)
	}
	handler.LogSecurityEvent(c, "rate_limit", "blocked",
		SecurityEventField{Key: "scope", Value: "restore_uploads"},
		SecurityEventField{Key: "reason", Value: "too many requests"},
	)
	c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(restoreUploadRetryAfter.Seconds())))
	return handler.RespondAPIRateLimited(c)
}
