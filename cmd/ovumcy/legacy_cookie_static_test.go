package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func newSecureLegacyCookieTestApp(t *testing.T) *fiber.App {
	t.Helper()

	handler, _ := newRateLimitTestHandlerAndDBWith(t, time.UTC, true)
	config := runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		CookieSecure:    true,
		RateLimits:      uniformRateLimits(t, 100000, time.Hour),
	}
	return newFiberApp(config, handler)
}

// A browser still holding a pre-prefix cookie must see it retired on an
// ordinary page, but the public static files and probes set no cookie at all:
// a shared cache would replay the expiry to the next visitor.
func TestLegacyCookieExpiriesSkipPublicStaticAndProbes(t *testing.T) {
	app := newSecureLegacyCookieTestApp(t)
	asset := "/static/" + firstEmbeddedStaticFile(t)
	const legacy = "ovumcy_auth=stale; ovumcy_csrf=stale"

	probe := func(method, path string) *http.Response {
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Cookie", legacy)
		response, err := app.Test(request)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return response
	}

	page := probe(http.MethodGet, "/login")
	retired := false
	for _, value := range page.Header.Values("Set-Cookie") {
		if strings.HasPrefix(value, "ovumcy_auth=") {
			retired = true
		}
	}
	if !retired {
		t.Fatalf("control: an ordinary page must still expire the legacy auth cookie, got %v", page.Header.Values("Set-Cookie"))
	}

	for _, target := range []struct{ method, path string }{
		{http.MethodGet, asset},
		{http.MethodHead, asset},
		{http.MethodGet, "/healthz"},
		{http.MethodGet, "/readyz"},
	} {
		response := probe(target.method, target.path)
		if cookies := response.Header.Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("%s %s with a legacy cookie must set no cookie, got %v", target.method, target.path, cookies)
		}
	}
}
