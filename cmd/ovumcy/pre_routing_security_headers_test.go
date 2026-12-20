package main

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Fiber answers an unknown request method (501) and a request naming too many
// trailers (431) straight from its request handler, before any middleware and
// without the configured error handler. These drive both over a REAL listener on
// the production app: app.Test would build the request through net/http, which
// cannot even spell the verb, and never reaches that path.
func TestPreRoutingAnswersCarryTheSecurityHeaders(t *testing.T) {
	app := newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		HSTSEnabled:     true,
		RateLimits:      uniformRateLimits(t, 100, time.Minute),
	}, newRateLimitTestHandler(t))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	time.Sleep(300 * time.Millisecond)
	address := listener.Addr().String()

	trailerNames := make([]string, 17)
	for i := range trailerNames {
		trailerNames[i] = "X-T" + string(rune('a'+i))
	}

	cases := []struct {
		name string
		raw  string
		want int
		path string
	}{
		{"unknown method", "PROPFIND /login HTTP/1.1\r\nHost: " + address + "\r\nConnection: close\r\n\r\n", http.StatusNotImplemented, "/login"},
		{"unknown method under the static mount", "PROPFIND /static/js/app.js HTTP/1.1\r\nHost: " + address + "\r\nConnection: close\r\n\r\n", http.StatusNotImplemented, "/static/js/app.js"},
		{"too many trailer names", "GET /login HTTP/1.1\r\nHost: " + address + "\r\nTrailer: " + strings.Join(trailerNames, ", ") + "\r\nConnection: close\r\n\r\n", http.StatusRequestHeaderFieldsTooLarge, "/login"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, headers := sendRawRequest(t, address, tc.raw)
			if status != tc.want {
				t.Fatalf("status = %d, want %d — the probe no longer reaches the pre-routing answer", status, tc.want)
			}
			want := map[string]string{
				"X-Content-Type-Options":       "nosniff",
				"Referrer-Policy":              "same-origin",
				"Content-Security-Policy":      contentSecurityPolicyDefault,
				"Strict-Transport-Security":    strictTransportSecurityDefault,
				"X-Frame-Options":              "DENY",
				"Cross-Origin-Opener-Policy":   "same-origin",
				"Cross-Origin-Resource-Policy": "same-origin",
				"Permissions-Policy":           permissionsPolicyDefault,
			}
			if !strings.HasPrefix(tc.path, "/static/") {
				want["Cache-Control"] = "no-store"
			}
			for name, value := range want {
				if got := headers.Get(name); got != value {
					t.Fatalf("%d answer %s = %q, want %q", tc.want, name, got, value)
				}
			}
		})
	}

	// Known methods keep their routed answer: the stamp must not touch them.
	status, _, headers := sendRawRequest(t, address, "GET /login HTTP/1.1\r\nHost: "+address+"\r\nConnection: close\r\n\r\n")
	if status != http.StatusOK {
		t.Fatalf("anchor: GET /login = %d, want 200", status)
	}
	if got := headers.Values("Content-Security-Policy"); len(got) != 1 {
		t.Fatalf("a routed answer carries exactly one CSP, got %q", got)
	}
}
