package api

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestParsePublicBaseURL(t *testing.T) {
	accepted := map[string]string{
		"":                           "",
		"   ":                        "",
		"https://ovumcy.example":     "https://ovumcy.example",
		"https://ovumcy.example/":    "https://ovumcy.example",
		"HTTP://LAN.Home:8080":       "http://lan.home:8080",
		"https://[2001:db8::1]:8443": "https://[2001:db8::1]:8443",
	}
	for raw, want := range accepted {
		got, err := ParsePublicBaseURL(raw)
		if err != nil || got != want {
			t.Errorf("ParsePublicBaseURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		"ovumcy.example", "//ovumcy.example", "ftp://ovumcy.example", "https://",
		"https://:8443", "https://ovumcy.example:", "https://user:pw@ovumcy.example",
		"https://ovumcy.example/app", "https://ovumcy.example?x=1", "https://ovumcy.example/?",
		"https://ovumcy.example#frag", "https://ovumcy.example\x7f",
		"https://ovumcy.example#", "https://ovumcy.example/%2F", "https://ovumcy.example.",
		"https://[fe80::1%25eth0]", "https://ovumcy.example:0", "https://ovumcy.example:99999",
	} {
		if got, err := ParsePublicBaseURL(raw); err == nil {
			t.Errorf("ParsePublicBaseURL(%q) = %q, want a refusal", raw, got)
		}
	}
}

// TestCalendarFeedSubscribeURLPrefersTheConfiguredOrigin pins OVW-024: with
// PUBLIC_BASE_URL set, no request header chooses the host the bearer URL is
// revealed under; unset, the request-derived URL is kept so an
// install without the setting renders exactly what it did before.
func TestCalendarFeedSubscribeURLPrefersTheConfiguredOrigin(t *testing.T) {
	const token = "selector0000000Averifier0000000000000000000000000000"
	build := func(handler *Handler) string {
		app := fiber.New()
		app.Get("/", func(c fiber.Ctx) error {
			return c.SendString(handler.calendarFeedSubscribeURL(c, token))
		})
		request := httptest.NewRequest(fiber.MethodGet, "http://owner.example/", nil)
		request.Header.Set(fiber.HeaderXForwardedHost, "evil.example")
		response, err := app.Test(request)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		return string(body)
	}

	configured := &Handler{}
	if err := configured.SetPublicBaseURL("https://ovumcy.example/"); err != nil {
		t.Fatalf("SetPublicBaseURL: %v", err)
	}
	if got, want := build(configured), "https://ovumcy.example/calendar/feed/"+token+".ics"; got != want {
		t.Fatalf("configured subscribe URL = %q, want %q", got, want)
	}

	if got := build(&Handler{}); got != "http://owner.example/calendar/feed/"+token+".ics" {
		t.Fatalf("unconfigured subscribe URL = %q, want the request-derived fallback", got)
	}
}
