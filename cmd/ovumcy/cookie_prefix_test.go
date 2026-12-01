package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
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

// TestSecureProductionStackRefusesAnUnprefixedCSRFCookie is the CSRF half of the
// cookie-tossing defence (WEB-573): a sibling subdomain can plant `ovumcy_csrf`
// for the parent domain together with a token it knows, so under COOKIE_SECURE
// the double-submit check must read `__Host-ovumcy_csrf` only. The same value
// and token under the prefixed name pass the check, which shows the refusal is
// the name's doing and not a stale token's.
func TestSecureProductionStackRefusesAnUnprefixedCSRFCookie(t *testing.T) {
	app, _ := newCookiePrefixTestApp(t, true)
	token, prefixed := issueCSRFFormCredentialsNamed(t, app, "__Host-ovumcy_csrf")
	planted := "ovumcy_csrf=" + strings.TrimPrefix(prefixed, "__Host-ovumcy_csrf=")

	post := func(t *testing.T, cookie string, viaHeader bool) int {
		t.Helper()
		form := url.Values{"email": {"csrf-prefix@example.com"}, "password": {"WrongPass9"}}
		if !viaHeader {
			form.Set("csrf_token", token)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if viaHeader {
			request.Header.Set("X-CSRF-Token", token)
		}
		request.Header.Set("Cookie", cookie)
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("POST /api/v1/sessions: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		return response.StatusCode
	}

	for _, viaHeader := range []bool{false, true} {
		name := "form"
		if viaHeader {
			name = "header"
		}
		t.Run(name, func(t *testing.T) {
			if status := post(t, planted, viaHeader); status != http.StatusForbidden {
				t.Fatalf("a planted unprefixed ovumcy_csrf with its matching token passed the CSRF check: %d", status)
			}
			if status := post(t, prefixed, viaHeader); status == http.StatusForbidden {
				t.Fatal("the same token under __Host-ovumcy_csrf was refused too; the refusal above proves nothing about the name")
			}
		})
	}
}

// TestSecureProductionStackExpiresPrePrefixCookies pins the upgrade path: a
// browser holding the pre-prefix cookies has them expired on its next request,
// except on the calendar feed, which never sets a cookie. A plain stack keeps
// those names live and expires nothing.
func TestSecureProductionStackExpiresPrePrefixCookies(t *testing.T) {
	const stale = "ovumcy_auth=stale-session; ovumcy_csrf=stale-token; ovumcy_lang=ru; ovumcy_tz=Pacific/Kiritimati"

	secureApp, _ := newCookiePrefixTestApp(t, true)
	page := cookiePrefixGet(t, secureApp, "/privacy", stale)
	for _, name := range []string{"ovumcy_auth", "ovumcy_csrf", "ovumcy_lang", "ovumcy_tz"} {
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
	dashboard := cookiePrefixGet(t, plainApp, "/dashboard", authCookie+"; ovumcy_lang=ru; ovumcy_tz=Pacific/Kiritimati")
	if dashboard.StatusCode != http.StatusOK {
		t.Fatalf("a plain stack's ovumcy_auth session did not reach /dashboard: %d", dashboard.StatusCode)
	}
	for _, cookie := range dashboard.Cookies() {
		if (cookie.Name == "ovumcy_auth" || cookie.Name == "ovumcy_csrf" || cookie.Name == "ovumcy_lang" || cookie.Name == "ovumcy_tz") && cookieIsExpired(cookie) {
			t.Fatalf("a plain stack expired its live %s", cookie.Name)
		}
	}
}
