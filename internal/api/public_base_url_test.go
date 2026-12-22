package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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

// TestCalendarFeedSubscribeURLPrefersTheConfiguredOrigin pins the host of the
// bearer URL to PUBLIC_BASE_URL; unset, the URL carries no host at all.
func TestCalendarFeedSubscribeURLPrefersTheConfiguredOrigin(t *testing.T) {
	const token = "selector0000000Averifier0000000000000000000000000000"

	configured := &Handler{}
	if err := configured.SetPublicBaseURL("https://ovumcy.example/"); err != nil {
		t.Fatalf("SetPublicBaseURL: %v", err)
	}
	if got, want := configured.calendarFeedSubscribeURL(token), "https://ovumcy.example/calendar/feed/"+token+".ics"; got != want {
		t.Fatalf("configured subscribe URL = %q, want %q", got, want)
	}
	if got, want := (&Handler{}).calendarFeedSubscribeURL(token), "/calendar/feed/"+token+".ics"; got != want {
		t.Fatalf("unconfigured subscribe URL = %q, want the path alone %q", got, want)
	}
}

// ASVS V1.2.2: the revealed link is built from the configured origin or carries
// none; a hostile Host or X-Forwarded-Host on either request never reaches it.
func TestASVS_V1_2_2_CalendarFeedURLNeverTakesARequestHost(t *testing.T) {
	const hostile = "evil.example"
	ctx := newSettingsSecurityTestContext(t, "feed-hostile-host@example.com")

	for _, path := range []string{"/api/v1/users/current/calendar-feed", "/api/v1/users/current/calendar-feed/rotate"} {
		issued := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "http://"+hostile+path, url.Values{}, map[string]string{
			fiber.HeaderXForwardedHost: hostile,
		})
		if issued.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: status %d, want 303", path, issued.StatusCode)
		}

		reveal := httptest.NewRequest(http.MethodGet, "http://"+hostile+"/settings/calendar-feed", nil)
		reveal.Header.Set("Accept-Language", "en")
		reveal.Header.Set(fiber.HeaderXForwardedHost, hostile)
		reveal.Header.Set("Cookie", joinCookieHeader(ctx.authCookie, cookiePair(responseCookie(issued.Cookies(), calendarFeedRevealCookieName))))
		response := mustAppResponse(t, ctx.app, reveal)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s: reveal status %d, want 200", path, response.StatusCode)
		}
		body := mustReadBodyString(t, response.Body)
		if strings.Contains(body, hostile) {
			t.Fatalf("%s: the reveal page names the request's host", path)
		}
		node := htmlElementByID(mustParseHTMLDocument(t, body), "calendar-feed-url")
		if node == nil {
			t.Fatalf("%s: the reveal page carries no subscribe URL", path)
		}
		if link := strings.TrimSpace(htmlNodeText(node)); !strings.HasPrefix(link, "/calendar/feed/") {
			t.Fatalf("%s: the revealed link does not start at the path", path)
		}
		for _, hook := range []string{"data-calendar-feed-no-host", "data-calendar-feed-host-note"} {
			if !strings.Contains(body, hook) {
				t.Errorf("%s: the reveal page lacks %s", path, hook)
			}
		}
	}
}
