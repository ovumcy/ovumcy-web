package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// TestEachProbeIsRateLimitedPerClient: /healthz and /readyz answer without a
// session outside /api, and /readyz queries storage, so each is refused once a
// client spends its budget.
func TestEachProbeIsRateLimitedPerClient(t *testing.T) {
	handler := newRateLimitTestHandler(t)
	app := fiber.New()
	configureFiberMiddleware(app, runtimeConfig{
		RateLimits: rateLimitSettings{
			LoginMax:             8,
			LoginWindow:          time.Minute,
			ForgotPasswordMax:    8,
			ForgotPasswordWindow: time.Hour,
			APIMax:               2,
			APIWindow:            time.Minute,
		},
	}, handler)
	for _, path := range []string{"/healthz", "/readyz"} {
		app.Get(path, func(c fiber.Ctx) error { return c.SendStatus(http.StatusNoContent) })
	}

	probe := func(path, remoteAddr string) int {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.RemoteAddr = remoteAddr
		return mustRateLimitedResponse(t, app, request).StatusCode
	}
	const client = "203.0.113.10:43123"
	for _, path := range []string{"/healthz", "/readyz"} {
		for attempt := 1; attempt <= 2; attempt++ {
			if got := probe(path, client); got != http.StatusNoContent {
				t.Fatalf("%s attempt %d inside the budget: expected 204, got %d", path, attempt, got)
			}
		}
		if got := probe(path, client); got != http.StatusTooManyRequests {
			t.Fatalf("%s past its budget: expected 429, got %d", path, got)
		}
	}
}
