package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"gorm.io/gorm"
)

// newCookiePrefixTestApp is the production composition (newFiberApp) with the
// handler and the runtime config sharing one COOKIE_SECURE value, as main does.
func newCookiePrefixTestApp(t *testing.T, cookieSecure bool) (*fiber.App, *gorm.DB) {
	t.Helper()

	handler, database := newRateLimitTestHandlerAndDBWith(t, time.UTC, cookieSecure)
	app := newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		CookieSecure:    cookieSecure,
		RateLimits:      uniformRateLimits(t, 100000, time.Hour),
	}, handler)
	return app, database
}

func cookiePrefixGet(t *testing.T, app *fiber.App, target string, cookie string) *http.Response {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, target, nil)
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func cookieIsExpired(cookie *http.Cookie) bool {
	return cookie.Value == "" && (cookie.MaxAge < 0 || (!cookie.Expires.IsZero() && cookie.Expires.Before(time.Now())))
}

// TestSecureProductionStackIssuesPrefixedCookieNames pins the cookie-tossing
// defence (WEB-573): under COOKIE_SECURE the CSRF and auth cookies carry the
// `__Host-` prefix, a browser-enforced guarantee that no sibling subdomain set
// them, and the unprefixed name no longer authenticates even with a value the
// server itself sealed — reading it would reopen the planted-cookie path.
func TestSecureProductionStackIssuesPrefixedCookieNames(t *testing.T) {
	app, database := newCookiePrefixTestApp(t, true)

	page := cookiePrefixGet(t, app, "/login", "")
	csrfCookie := testResponseCookie(page.Cookies(), "__Host-ovumcy_csrf")
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatalf("GET /login set no __Host-ovumcy_csrf; Set-Cookie: %q", page.Header.Values("Set-Cookie"))
	}
	if !csrfCookie.Secure || csrfCookie.Path != "/" || csrfCookie.Domain != "" || !csrfCookie.HttpOnly {
		t.Fatalf("__Host-ovumcy_csrf needs Secure, Path=/, no Domain, HttpOnly; got %+v", csrfCookie)
	}
	if testResponseCookie(page.Cookies(), "ovumcy_csrf") != nil {
		t.Fatal("GET /login also set the unprefixed ovumcy_csrf")
	}

	authCookie := loginOnProductionStackNamed(t, app, database, "cookie-prefix@example.com", "__Host-ovumcy_csrf", "__Host-ovumcy_auth")

	signedIn := cookiePrefixGet(t, app, "/dashboard", authCookie)
	if signedIn.StatusCode != http.StatusOK {
		t.Fatalf("the __Host-ovumcy_auth session did not reach /dashboard: %d", signedIn.StatusCode)
	}

	unprefixed := "ovumcy_auth=" + strings.TrimPrefix(authCookie, "__Host-ovumcy_auth=")
	refused := cookiePrefixGet(t, app, "/dashboard", unprefixed)
	if refused.StatusCode == http.StatusOK {
		t.Fatal("the same sealed value under the unprefixed ovumcy_auth still signed in")
	}
}

// TestSecureProductionStackExpiresPrePrefixCookies pins the upgrade path: a
// browser holding the pre-prefix cookies has them expired on its next request,
// except on the calendar feed, which never sets a cookie. A plain stack keeps
// those names live and expires nothing.
func TestSecureProductionStackExpiresPrePrefixCookies(t *testing.T) {
	const stale = "ovumcy_auth=stale-session; ovumcy_csrf=stale-token"

	secureApp, _ := newCookiePrefixTestApp(t, true)
	page := cookiePrefixGet(t, secureApp, "/privacy", stale)
	for _, name := range []string{"ovumcy_auth", "ovumcy_csrf"} {
		cookie := testResponseCookie(page.Cookies(), name)
		if cookie == nil || !cookieIsExpired(cookie) || cookie.Path != "/" {
			t.Fatalf("a secure stack did not expire the pre-prefix %s; Set-Cookie: %q", name, page.Header.Values("Set-Cookie"))
		}
	}

	feed := cookiePrefixGet(t, secureApp, api.CalendarFeedRateLimitPrefix+"/"+strings.Repeat("A", 48)+".ics", stale)
	if feed.StatusCode != http.StatusNotFound {
		t.Fatalf("expected the feed's bare 404 for an unresolvable token, got %d", feed.StatusCode)
	}
	assertNoSetCookie(t, feed, "a request carrying pre-prefix cookies")

	plainApp, database := newCookiePrefixTestApp(t, false)
	authCookie := loginOnProductionStack(t, plainApp, database, "cookie-prefix-plain@example.com")
	dashboard := cookiePrefixGet(t, plainApp, "/dashboard", authCookie)
	if dashboard.StatusCode != http.StatusOK {
		t.Fatalf("a plain stack's ovumcy_auth session did not reach /dashboard: %d", dashboard.StatusCode)
	}
	for _, cookie := range dashboard.Cookies() {
		if (cookie.Name == "ovumcy_auth" || cookie.Name == "ovumcy_csrf") && cookieIsExpired(cookie) {
			t.Fatalf("a plain stack expired its live %s", cookie.Name)
		}
	}
}
