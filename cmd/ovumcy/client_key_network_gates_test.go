package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestEdgeClientKeyEngagesTheIPv6NetworkGates drives sign-in and the
// password-reset start through the shipped app, so the policy sees the key the
// edge generator really publishes (an IPv6 client's masked /64) and not the bare
// address the service tests pass. Every request names a new account, so only a
// client gate can refuse. With a limit of one, a /56 holds two failures and a
// /48 four.
func TestEdgeClientKeyEngagesTheIPv6NetworkGates(t *testing.T) {
	proxy := proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}}
	handler, _ := newRateLimitTestHandlerAndDBWithAttempts(t, time.UTC, false, 1)
	app := newFiberApp(runtimeConfig{Proxy: proxy, RateLimits: uniformRateLimits(t, 1000, time.Minute)}, handler)
	csrfCookie := scopeGuardCSRFCookie(t, app)

	steps := []struct {
		client  string
		refused bool
		why     string
	}{
		{"2001:db8:7:1::1", false, "first failure in the /56"},
		{"2001:db8:7:2::1", false, "second /64 of the /56"},
		{"2001:db8:7:3::1", true, "a fresh /64 in the spent /56"},
		{"2001:db8:7:100::1", false, "a second /56 of the /48"},
		{"2001:db8:7:200::1", false, "a third /56 of the /48"},
		{"2001:db8:7:300::1", true, "a fresh /56 in the spent /48"},
		{"2001:db8:8::1", false, "another /48"},
		{"203.0.113.1", false, "IPv4"},
		{"203.0.113.2", false, "an IPv4 neighbour"},
		{"::ffff:203.0.113.3", false, "an IPv4-mapped neighbour"},
	}

	for _, endpoint := range []struct {
		name, path, body string
		failedStatus     int
		failed, refusal  string
	}{
		{
			"sign-in", "/api/v1/sessions", `{"email":%q,"password":"WrongPass1"}`,
			http.StatusUnauthorized, "invalid credentials", "too many login attempts",
		},
		{
			"reset start", "/api/v1/password-resets", `{"email":%q,"password":"WrongPass1","recovery_code":"OVUM-ABCD-2345-EFGH"}`,
			http.StatusBadRequest, "invalid recovery code", "too many recovery attempts",
		},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			for index, step := range steps {
				body := fmt.Sprintf(endpoint.body, fmt.Sprintf("nobody%d@example.com", index))
				request := httptest.NewRequest(http.MethodPost, endpoint.path, strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Accept", "application/json")
				request.Header.Set("X-Forwarded-For", step.client)
				request.Header.Set("X-CSRF-Token", csrfCookie.Value)
				request.AddCookie(csrfCookie)
				response, err := app.Test(request, testConfigNoTimeout)
				if err != nil {
					t.Fatalf("%s (%s): %v", step.client, step.why, err)
				}
				raw := mustReadAll(t, response)
				_ = response.Body.Close()
				payload := struct {
					Error string `json:"error"`
				}{}
				if err := json.Unmarshal(raw, &payload); err != nil {
					t.Fatalf("%s (%s): decode the answer: %v", step.client, step.why, err)
				}
				wantStatus, wantKey := endpoint.failedStatus, endpoint.failed
				if step.refused {
					wantStatus, wantKey = http.StatusTooManyRequests, endpoint.refusal
				}
				if response.StatusCode != wantStatus || payload.Error != wantKey {
					t.Errorf("%s (%s): got %d %q, want %d %q", step.client, step.why, response.StatusCode, payload.Error, wantStatus, wantKey)
				}
			}
		})
	}
}
