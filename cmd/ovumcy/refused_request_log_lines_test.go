package main

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// syncBuffer guards a bytes.Buffer that the server goroutine writes while the
// test reads it.
type syncBuffer struct {
	mu  chan struct{}
	buf bytes.Buffer
}

func newSyncBuffer() *syncBuffer { return &syncBuffer{mu: make(chan struct{}, 1)} }

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu <- struct{}{}
	defer func() { <-b.mu }()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu <- struct{}{}
	defer func() { <-b.mu }()
	return b.buf.String()
}

// TestRefusedRequestHeadLogsItsRealStatus pins G9: a head that overflows the
// read buffer reaches the chain reset, and the request logger used to record it
// as "404 | GET | /". It is now left to the error handler's own 431 line, while
// a parsed request that carries no header at all (HTTP/1.0) is still logged.
func TestRefusedRequestHeadLogsItsRealStatus(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	logged := newSyncBuffer()
	log.SetOutput(logged)

	requests := newSyncBuffer()
	app := fiber.New(fiber.Config{
		ErrorHandler:   newOvumcyErrorHandler(newRateLimitTestHandler(t), false),
		ReadBufferSize: requestHeadersMaxBytesDefault,
	})
	app.Use(newRequestLogger(requests))
	app.Get("/login", func(c fiber.Ctx) error { return c.SendString("ok") })
	address := listenRawTestApp(t, app)

	if status, _, _ := requestWithCookieOfSize(t, address, requestHeadersMaxBytesDefault); status != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("expected 431 for a head past the read buffer, got %d", status)
	}
	if status, _, _ := sendRawRequest(t, address, "GET /login HTTP/1.0\r\n\r\n"); status != http.StatusOK {
		t.Fatalf("a header-less HTTP/1.0 request must still be served, got %d", status)
	}
	time.Sleep(200 * time.Millisecond)

	if strings.Contains(requests.String(), "| 404 |") {
		t.Fatalf("the refused head must not log as a 404: %q", requests.String())
	}
	if !strings.Contains(requests.String(), "| 200 |") {
		t.Fatalf("a header-less HTTP/1.0 request must still reach the request log: %q", requests.String())
	}
	if !strings.Contains(logged.String(), "431 request header fields too large") {
		t.Fatalf("expected the explicit 431 line, got %q", logged.String())
	}
}

// TestPreRoutingAnswersLogTheirStatus pins G9's other half: fiber answers an
// unknown method (501) and too many trailer names (431) before any middleware,
// so without the stamp's line neither leaves a trace in the log.
func TestPreRoutingAnswersLogTheirStatus(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	logged := newSyncBuffer()
	log.SetOutput(logged)

	app := fiber.New()
	app.Get("/login", func(c fiber.Ctx) error { return c.SendString("ok") })
	stampPreRoutingResponses(app, false)
	address := listenRawTestApp(t, app)

	trailerNames := make([]string, 17)
	for i := range trailerNames {
		trailerNames[i] = "X-T" + string(rune('a'+i))
	}
	for _, probe := range []struct{ raw, want string }{
		{"PROPFIND /login HTTP/1.1\r\nHost: " + address + "\r\nConnection: close\r\n\r\n", "request rejected before routing: 501"},
		{"GET /login HTTP/1.1\r\nHost: " + address + "\r\nTrailer: " + strings.Join(trailerNames, ", ") + "\r\nConnection: close\r\n\r\n", "request rejected before routing: 431"},
	} {
		sendRawRequest(t, address, probe.raw)
		time.Sleep(100 * time.Millisecond)
		if !strings.Contains(logged.String(), probe.want) {
			t.Fatalf("expected %q in the log, got %q", probe.want, logged.String())
		}
	}
	if strings.Contains(logged.String(), "PROPFIND") {
		t.Fatalf("the line must not echo the client-chosen method: %q", logged.String())
	}
}
