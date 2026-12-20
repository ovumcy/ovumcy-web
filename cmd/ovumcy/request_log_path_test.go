package main

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
)

// TestRefusalsInsideMountedMiddlewareLogTheRequestPath drives the production
// stack with the request logger in front and asserts that a refusal raised by
// mounted middleware (the login limiter, the CSRF check, the not-found
// fallback) logs the path of the request, in the request line, the
// rate-limit line and the security event alike. Each of those used to print
// the middleware's mount prefix, "/", for every refusal.
func TestRefusalsInsideMountedMiddlewareLogTheRequestPath(t *testing.T) {
	handler, _ := newRateLimitTestHandlerAndDB(t)
	settings := uniformRateLimits(t, 100000, time.Hour)
	settings.LoginMax = 1
	config := runtimeConfig{Location: time.UTC, DefaultLanguage: "en", RateLimits: settings}

	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var stdLog bytes.Buffer
	log.SetOutput(&stdLog)

	var requestLog bytes.Buffer
	app := fiber.New(fiberConfig(config.Proxy, handler))
	app.Use(newRequestLogger(&requestLog))
	configureFiberMiddleware(app, config, handler)
	registerStaticContentTypes()
	api.RegisterRoutes(app, handler)
	app.Use(handler.NotFound)

	send := func(method, target string) int {
		response, err := app.Test(httptest.NewRequest(method, target, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		_ = response.Body.Close()
		return response.StatusCode
	}

	tripped := false
	for attempt := 0; attempt < 5 && !tripped; attempt++ {
		// An HTML client's refusal is a redirect back to /login, a JSON client's a 429;
		// the unrefused request is the CSRF 403.
		tripped = send(http.MethodPost, "/api/v1/sessions") != http.StatusForbidden
	}
	if !tripped || !strings.Contains(stdLog.String(), "rate limit reached:") {
		t.Fatalf("the login limiter never refused, which the log assertions need; log:\n%s", stdLog.String())
	}
	if status := send(http.MethodPost, "/api/v1/users"); status != http.StatusForbidden {
		t.Fatalf("POST /api/v1/users without a CSRF token answered %d, want 403", status)
	}
	if status := send(http.MethodGet, "/zz-unknown/deeper"); status != http.StatusNotFound {
		t.Fatalf("unknown path answered %d, want 404", status)
	}

	// A feed URL keeps its token out of every sink now that the raw path is the
	// fallback for more refusals.
	const feedValue = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789ABCDEFGHJKLMNP"
	send(http.MethodGet, "/calendar/feed/"+feedValue+".ics")
	send(http.MethodGet, "/calendar/feed/"+feedValue+".ics.bak")
	send(http.MethodPost, "/calendar/feed/"+feedValue+".ics")

	lines := stdLog.String()
	if strings.Contains(lines+requestLog.String(), feedValue) {
		t.Fatalf("a feed token reached the log; request log:\n%s\nstandard log:\n%s", requestLog.String(), lines)
	}
	if !strings.Contains(requestLog.String(), "/calendar/feed/:token") {
		t.Fatalf("the feed requests left no masked line, so the absence check proves nothing:\n%s", requestLog.String())
	}
	for _, want := range []string{
		"rate limit reached: method=POST path=/api/v1/sessions ",
		`action="csrf"`,
		`path="/api/v1/users"`,
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("log lacks %q; log:\n%s", want, lines)
		}
	}
	requests := requestLog.String()
	for _, want := range []string{
		"| POST | /api/v1/sessions |",
		"| 403 | ",
		"| POST | /api/v1/users |",
		"| GET | /zz-unknown/deeper |",
	} {
		if !strings.Contains(requests, want) {
			t.Errorf("request log lacks %q; log:\n%s", want, requests)
		}
	}
	for _, sink := range []struct{ name, text string }{{"request log", requests}, {"standard log", lines}} {
		for _, line := range strings.Split(sink.text, "\n") {
			if strings.Contains(line, "| POST | / |") || strings.Contains(line, "| GET | / |") ||
				strings.Contains(line, "path=/ ") || strings.HasSuffix(line, "path=/") || strings.Contains(line, `path="/"`) {
				t.Errorf("%s still names the mount prefix instead of the request path: %q", sink.name, line)
			}
		}
	}
}
