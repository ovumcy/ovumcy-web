package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// partsApp answers GET / with count parts of the given size for owner 1 and
// maps an error of sendInParts to 500.
func partsApp(handler *Handler, days int, count int, size int, onPart func(part int) error) *fiber.App {
	app := fiber.New()
	app.Use(RequestDeadlineGuard(RequestBudget, handler))
	answer := func(c fiber.Ctx) error {
		sent := 0
		err := handler.sendParts(c, 1, days, func(context.Context) ([]byte, error) {
			if sent == count {
				return nil, io.EOF
			}
			sent++
			if err := onPart(sent); err != nil {
				return nil, err
			}
			return []byte(strings.Repeat("x", size)), nil
		}, handler.egressBrokenOff(c, exportCSVEgress))
		if err != nil {
			return c.SendStatus(http.StatusInternalServerError)
		}
		return nil
	}
	app.Get("/", answer)
	app.Head("/", answer)
	return app
}

func assertLongAnswerTurnIsFree(t *testing.T, handler *Handler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	release, err := handler.longAnswers.Acquire(ctx, 1)
	if err != nil {
		t.Fatalf("the answer kept its turn: %v", err)
	}
	release()
}

func TestSendInPartsGivesTheTurnBackHoweverTheAnswerEnds(t *testing.T) {
	const size = 100 << 10
	failure := errors.New("read failed")
	for name, testCase := range map[string]struct {
		method     string
		parts      int
		onPart     func(part int) error
		wantStatus int
		wantBytes  int
		wantBroken bool
	}{
		"ends within the first bytes": {method: http.MethodGet, parts: 2, wantStatus: http.StatusOK, wantBytes: 2 * size},
		"goes on after them":          {method: http.MethodGet, parts: 9, wantStatus: http.StatusOK, wantBytes: 9 * size},
		"HEAD never reads the body":   {method: http.MethodHead, parts: 9, wantStatus: http.StatusOK},
		"fails before the first byte": {method: http.MethodGet, parts: 9, wantStatus: http.StatusInternalServerError, wantBytes: len("Internal Server Error"), onPart: func(int) error { return failure }},
		"fails later":                 {method: http.MethodGet, parts: 9, wantStatus: http.StatusOK, wantBroken: true, onPart: failAt(6, func() error { return failure })},
		"panics later":                {method: http.MethodGet, parts: 9, wantStatus: http.StatusOK, wantBroken: true, onPart: failAt(6, func() error { panic("read failed") })},
	} {
		t.Run(name, func(t *testing.T) {
			onPart := testCase.onPart
			if onPart == nil {
				onPart = func(int) error { return nil }
			}
			handler := &Handler{longAnswers: historygate.New(concurrentLongAnswers)}
			app := partsApp(handler, longAnswerDays+1, testCase.parts, size, onPart)
			response, err := app.Test(httptest.NewRequest(testCase.method, "/", nil), fiber.TestConfig{Timeout: 10 * time.Second})
			if testCase.wantBroken {
				if err == nil {
					_, err = io.ReadAll(response.Body)
					_ = response.Body.Close()
				}
				if err == nil {
					t.Fatal("a cut answer ended cleanly")
				}
				assertLongAnswerTurnIsFree(t, handler)
				return
			}
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			body, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if err != nil || response.StatusCode != testCase.wantStatus || len(body) != testCase.wantBytes {
				t.Fatalf("status %d, %d bytes, %v; want %d and %d bytes", response.StatusCode, len(body), err, testCase.wantStatus, testCase.wantBytes)
			}
			assertLongAnswerTurnIsFree(t, handler)
		})
	}
}

// A request without a readable session cookie gets no part at all.
func TestSendInPartsRefusesARequestWithoutASession(t *testing.T) {
	handler := &Handler{longAnswers: historygate.New(concurrentLongAnswers), secretKey: []byte("0123456789abcdef0123456789abcdef")}
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		err := handler.sendInParts(c, 1, longAnswerDays+1, func(context.Context) ([]byte, error) {
			t.Error("a part was read without a session")
			return nil, io.EOF
		}, func(error) {})
		return c.SendStatus(unsentAnswerSpec(err, exportFetchLogsErrorSpec()).Status)
	})
	for _, cookie := range []string{"", authCookieName + "=not-a-sealed-value"} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Cookie", cookie)
		response, err := app.Test(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Errorf("cookie %q: status %d, want 401", cookie, response.StatusCode)
		}
		assertLongAnswerTurnIsFree(t, handler)
	}
}

// A download that ends early leaves an audit line saying so beside the success
// logged when it began.
func TestABrokenOffDownloadIsAudited(t *testing.T) {
	for name, testCase := range map[string]struct {
		err             error
		outcome, reason string
	}{
		"the session ended": {errAnswerSessionEnded, "denied", "session ended during download"},
		"a read failed":     {errors.New("read failed"), "failure", "download broken off"},
	} {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			original := log.Writer()
			log.SetOutput(&output)
			defer log.SetOutput(original)

			handler := &Handler{longAnswers: historygate.New(concurrentLongAnswers), auditLogEnabled: true}
			app := partsApp(handler, longAnswerDays+1, 9, 100<<10, failAt(6, func() error { return testCase.err }))
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil), fiber.TestConfig{Timeout: 10 * time.Second})
			if err == nil {
				_, err = io.ReadAll(response.Body)
				_ = response.Body.Close()
			}
			if err == nil {
				t.Fatal("a cut answer ended cleanly")
			}
			assertLongAnswerTurnIsFree(t, handler)
			log.SetOutput(original)
			assertHealthEgressAudited(t, output.String(), dataExportAction, testCase.outcome, exportEgressTarget,
				securityEventField("export_format", "csv"), securityEventField("reason", testCase.reason))
		})
	}
}

// Days added after a short answer was planned must not make it a long one that
// runs beside the account's other.
func TestAShortAnswerThatGrewTakesATurn(t *testing.T) {
	handler := &Handler{longAnswers: historygate.New(concurrentLongAnswers)}
	release, err := handler.longAnswers.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var read atomic.Int32
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		c.SetContext(ctx)
		return handler.sendParts(c, 1, longAnswerDays, func(context.Context) ([]byte, error) {
			read.Add(1)
			return make([]byte, 100<<10), nil
		}, func(error) {})
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil), fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode == http.StatusOK || read.Load() != 3 {
		t.Fatalf("status %d after %d parts, want a refusal after the 3 of the first bytes", response.StatusCode, read.Load())
	}
}

// A reader that asks again after the end gets the same end and starts no read.
// Only an end that is not the client's own is reported.
func TestPartStreamStaysEnded(t *testing.T) {
	left, leave := context.WithCancel(t.Context())
	leave()
	for _, testCase := range []struct {
		ctx      context.Context
		end      error
		reported int
	}{
		{t.Context(), io.EOF, 0}, {t.Context(), errors.New("read failed"), 1}, {left, errors.New("read failed"), 0},
	} {
		end, reads, finished, reported := testCase.end, 0, 0, 0
		stream := &partStream{
			ctx:       testCase.ctx,
			next:      func(context.Context) ([]byte, error) { reads++; return nil, end },
			finish:    func() { finished++ },
			brokenOff: func(error) { reported++ },
		}
		for range 2 {
			if count, err := stream.Read(make([]byte, 8)); count != 0 || !errors.Is(err, end) {
				t.Fatalf("Read = %d, %v; want 0, %v", count, err, end)
			}
		}
		if reads != 1 || finished != 1 || reported != testCase.reported {
			t.Fatalf("%d reads, %d finishes and %d reports, want 1, 1 and %d", reads, finished, reported, testCase.reported)
		}
	}
}

func failAt(target int, fail func() error) func(int) error {
	return func(part int) error {
		if part == target {
			return fail()
		}
		return nil
	}
}

// A long answer waits for the account's turn until the request's deadline; one
// of a month needs none.
func TestSendInPartsTakesATurnOnlyForALongAnswer(t *testing.T) {
	handler := &Handler{longAnswers: historygate.New(concurrentLongAnswers)}
	release, err := handler.longAnswers.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for days, want := range map[int]int{longAnswerDays: http.StatusOK, longAnswerDays + 1: http.StatusInternalServerError} {
		app := fiber.New()
		app.Get("/", func(c fiber.Ctx) error {
			ctx, cancel := context.WithTimeout(c.Context(), 50*time.Millisecond)
			defer cancel()
			c.SetContext(ctx)
			sent := false
			if err := handler.sendParts(c, 1, days, func(context.Context) ([]byte, error) {
				if sent {
					return nil, io.EOF
				}
				sent = true
				return []byte("x"), nil
			}, func(error) {}); err != nil {
				return c.SendStatus(http.StatusInternalServerError)
			}
			return nil
		})
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Errorf("an answer of %d days with the turn taken = %d, want %d", days, response.StatusCode, want)
		}
	}
}

// A request keeps the turn its first history read took until its handler is done.
func TestHistoryReadTurnsHoldTheTurnForTheWholeRequest(t *testing.T) {
	gate := historygate.New(concurrentHistoryReads)
	app := fiber.New()
	app.Use(historyReadTurns(gate))
	app.Get("/", func(c fiber.Ctx) error {
		if err := historygate.Hold(c.Context(), 1); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if release, err := gate.Acquire(ctx, 1); err == nil {
			release()
			return c.SendStatus(http.StatusConflict)
		}
		return c.SendStatus(http.StatusOK)
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatal("a second read of the account's history got a turn beside the first")
	}
	release, err := gate.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatalf("the answered request kept its turn: %v", err)
	}
	release()
}

func TestValidationReferenceStatesTheHistoryLimits(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "security", "validation-reference.md"))
	if err != nil {
		t.Fatalf("read the validation reference: %v", err)
	}
	days := fmt.Sprintf("%d %03d", models.MaxStoredDaysPerOwner/1000, models.MaxStoredDaysPerOwner%1000)
	for _, want := range []string{
		fmt.Sprintf("| Account | Days with an entry | %s |", days),
		fmt.Sprintf("| Instance | The same, all accounts together | %d, and %d long exports |", concurrentHistoryReads, concurrentLongAnswers),
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the validation reference does not state %q", want)
		}
	}
}
