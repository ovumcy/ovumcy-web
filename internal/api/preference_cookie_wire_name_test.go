package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// WEB-582: under COOKIE_SECURE ovumcy_tz and ovumcy_lang live as `__Host-`
// cookies. A sibling subdomain can still plant the unprefixed name for the
// parent domain; the server must not read it.

// hostPrefixedPreferenceCookie is a preference cookie's name on a COOKIE_SECURE
// deployment, for tests that drive a secure app by base name.
func hostPrefixedPreferenceCookie(name string) string {
	return (&Handler{cookieSecure: true}).preferenceCookieName(name)
}

func TestPreferenceCookieNameFollowsCookieSecure(t *testing.T) {
	t.Parallel()

	secure := &Handler{cookieSecure: true}
	plain := &Handler{cookieSecure: false}
	for _, name := range []string{languageCookieName, timezoneCookieName} {
		if got := secure.preferenceCookieName(name); got != "__Host-"+name {
			t.Fatalf("under COOKIE_SECURE %s went out as %q, want __Host-%s", name, got, name)
		}
		if got := plain.preferenceCookieName(name); got != name {
			t.Fatalf("with COOKIE_SECURE off %s became %q", name, got)
		}
	}
}

func TestDashboardTodayIgnoresAPlantedUnprefixedTimezoneCookie(t *testing.T) {
	app, database := newOnboardingTestAppWithCookieSecure(t, true)
	user := createOnboardingTestUser(t, database, "planted-tz-dashboard@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookieNamed(t, app, user.Email, "StrongPass1", secureWireName(t, authCookieName))

	nowUTC := time.Now().UTC()
	plantedZone, plantedLocation := timezoneWithDifferentCalendarDay(t, nowUTC)
	instanceToday := services.DateAtLocation(nowUTC, time.UTC).Format("2006-01-02")
	plantedToday := services.DateAtLocation(nowUTC.In(plantedLocation), plantedLocation).Format("2006-01-02")
	autosaveTarget := func(day string) string { return `hx-put="/api/v1/days/` + day + `"` }

	planted := dashboardBodyWithCookieHeader(t, app, joinCookieHeader(authCookie, timezoneCookieName+"="+plantedZone))
	if !strings.Contains(planted, autosaveTarget(instanceToday)) || strings.Contains(planted, autosaveTarget(plantedToday)) {
		t.Fatalf("a planted unprefixed %s=%s moved the dashboard's today off %s", timezoneCookieName, plantedZone, instanceToday)
	}

	// The page scripts write the cookie under the name the page hands them.
	if !strings.Contains(planted, `<meta name="ovumcy-timezone-cookie" content="__Host-ovumcy_tz">`) {
		t.Fatal("a COOKIE_SECURE page did not hand its scripts __Host-ovumcy_tz as the timezone cookie's name")
	}

	// The control: the wire-name cookie is read, so the refusal above is the
	// prefix at work and not a request that reads no cookie at all.
	wire := dashboardBodyWithCookieHeader(t, app, joinCookieHeader(authCookie, "__Host-"+timezoneCookieName+"="+plantedZone))
	if !strings.Contains(wire, autosaveTarget(plantedToday)) {
		t.Fatalf("__Host-%s=%s did not set the dashboard's today to %s", timezoneCookieName, plantedZone, plantedToday)
	}
}

func TestOnboardingIgnoresAPlantedUnprefixedTimezoneCookie(t *testing.T) {
	app, database := newOnboardingTestAppWithCookieSecure(t, true)
	user := createOnboardingTestUser(t, database, "planted-tz-onboarding@example.com", "StrongPass1", false)
	authCookie := loginAndExtractAuthCookieNamed(t, app, user.Email, "StrongPass1", secureWireName(t, authCookieName))

	nowUTC := time.Now().UTC()
	formZone, _ := timezoneWithDifferentCalendarDay(t, nowUTC)
	const plantedZone = "Etc/GMT+12"
	form := url.Values{
		"last_period_start":         {nowUTC.AddDate(0, 0, -3).Format("2006-01-02")},
		onboardingTimezoneFieldName: {formZone},
	}

	// The cookie branch outranks the form field, so a planted cookie read as
	// the zone would leave the form's zone unused and set no cookie.
	planted := onboardingHTMXResponse(t, app, user.ID, http.MethodPost, "/api/v1/onboarding/steps/1",
		joinCookieHeader(authCookie, timezoneCookieName+"="+plantedZone), "", form)
	assertStatusCode(t, planted, http.StatusNoContent)
	written := responseCookie(planted.Cookies(), "__Host-"+timezoneCookieName)
	if written == nil || written.Value != formZone {
		t.Fatalf("onboarding with a planted unprefixed %s did not fall through to the form zone %q; Set-Cookie: %q",
			timezoneCookieName, formZone, planted.Header.Values("Set-Cookie"))
	}
	if !written.Secure || written.Path != "/" || written.Domain != "" {
		t.Fatalf("__Host-%s went out without the prefix's attributes: %q", timezoneCookieName, planted.Header.Values("Set-Cookie"))
	}

	wire := onboardingHTMXResponse(t, app, user.ID, http.MethodPost, "/api/v1/onboarding/steps/1",
		joinCookieHeader(authCookie, "__Host-"+timezoneCookieName+"="+plantedZone), "", form)
	assertStatusCode(t, wire, http.StatusNoContent)
	if rewritten := responseCookie(wire.Cookies(), "__Host-"+timezoneCookieName); rewritten != nil {
		t.Fatalf("the wire-name cookie was not read as the zone: onboarding rewrote it to %q", rewritten.Value)
	}
}

func TestLanguageIgnoresAPlantedUnprefixedLanguageCookie(t *testing.T) {
	app, _ := newOnboardingTestAppWithCookieSecure(t, true)

	pageLanguage := func(cookieHeader string) string {
		request := httptest.NewRequest(http.MethodGet, "/login", nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", cookieHeader)
		body := mustReadBodyString(t, mustAppResponse(t, app, request).Body)
		start := strings.Index(body, `<html lang="`)
		if start < 0 {
			t.Fatal("no <html lang> on /login")
		}
		rest := body[start+len(`<html lang="`):]
		return rest[:strings.IndexByte(rest, '"')]
	}

	if got := pageLanguage(languageCookieName + "=ru"); got != "en" {
		t.Fatalf("a planted unprefixed %s=ru rendered /login in %q", languageCookieName, got)
	}
	if got := pageLanguage("__Host-" + languageCookieName + "=ru"); got != "ru" {
		t.Fatalf("__Host-%s=ru rendered /login in %q", languageCookieName, got)
	}
}

func TestLanguageSwitchWritesTheHostPrefixedCookieUnderCookieSecure(t *testing.T) {
	app, _ := newOnboardingTestAppWithCookieSecure(t, true)
	form := url.Values{"lang": {"en"}, "next": {"/login"}}
	request := httptest.NewRequest(http.MethodPost, "/lang", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusSeeOther)

	if stale := responseCookie(response.Cookies(), languageCookieName); stale != nil {
		t.Fatalf("the language switch wrote the unprefixed %s under COOKIE_SECURE", languageCookieName)
	}
	written := responseCookie(response.Cookies(), "__Host-"+languageCookieName)
	if written == nil || written.Value != "en" || !written.Secure || written.Path != "/" || written.Domain != "" {
		t.Fatalf("expected __Host-%s=en, Secure, Path=/, no Domain; Set-Cookie: %q", languageCookieName, response.Header.Values("Set-Cookie"))
	}
}

// TestLanguageCookieIsHttpOnlyAndTheTimezoneCookieStaysScriptWritable pins the
// split: the language cookie is written and retracted HttpOnly, while the
// timezone cookie keeps its flags because the page scripts write it (a script's
// write over an HttpOnly cookie is refused by the browser).
func TestLanguageCookieIsHttpOnlyAndTheTimezoneCookieStaysScriptWritable(t *testing.T) {
	app, database := newOnboardingTestAppWithCookieSecure(t, false)

	form := url.Values{"lang": {"en"}, "next": {"/login"}}
	request := httptest.NewRequest(http.MethodPost, "/lang", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	written := responseCookie(mustAppResponse(t, app, request).Cookies(), languageCookieName)
	if written == nil || written.Value != "en" || !written.HttpOnly {
		t.Fatalf("expected the language cookie to be written HttpOnly, got %+v", written)
	}

	user := createOnboardingTestUser(t, database, "prefs-httponly@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookieNamed(t, app, user.Email, "StrongPass1", authCookieName)
	logout := httptest.NewRequest(http.MethodDelete, "/api/v1/sessions/current", nil)
	logout.Header.Set("Cookie", joinCookieHeader(authCookie, languageCookieName+"=ru", timezoneCookieName+"=America/Toronto"))
	response := mustAppResponse(t, app, logout)
	cleared := responseCookie(response.Cookies(), languageCookieName)
	if cleared == nil || !cleared.HttpOnly {
		t.Fatalf("expected the language cookie to be retracted with the attributes it was written with, got %+v", cleared)
	}
	if tz := responseCookie(response.Cookies(), timezoneCookieName); tz == nil || tz.HttpOnly {
		t.Fatalf("the timezone cookie must keep its script-writable flags, got %+v", tz)
	}
}

// TestNoPageScriptTouchesTheLanguageCookie is the premise of the HttpOnly flag
// above, read from the source: the page scripts and templates never name the
// language cookie, and every document.cookie use in them is an assignment (the
// timezone writers), never a read that could see it.
func TestNoPageScriptTouchesTheLanguageCookie(t *testing.T) {
	assignment := regexp.MustCompile(`document\.cookie\s*=[^=]`)
	cookieUses := 0
	for _, root := range []string{"../../web/src/js", "../templates"} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() {
				return walkErr
			}
			if strings.Contains(path, "__tests__") || (!strings.HasSuffix(path, ".js") && !strings.HasSuffix(path, ".mjs") && !strings.HasSuffix(path, ".html")) {
				return nil
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text := string(source)
			if strings.Contains(text, languageCookieName) || strings.Contains(text, "LanguageCookieName") {
				t.Errorf("%s names the language cookie, which only HttpOnly keeps from page scripts", path)
			}
			for _, index := range regexp.MustCompile(`document\.cookie`).FindAllStringIndex(text, -1) {
				cookieUses++
				if !assignment.MatchString(text[index[0]:min(len(text), index[1]+8)]) {
					t.Errorf("%s reads document.cookie, which could see the language cookie", path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if cookieUses == 0 {
		t.Fatal("expected the timezone writers to be found: the scan found no document.cookie use at all")
	}
}

func TestLogoutRetractsBothHostPrefixedPreferenceCookiesUnderCookieSecure(t *testing.T) {
	app, database := newOnboardingTestAppWithCookieSecure(t, true)
	user := createOnboardingTestUser(t, database, "secure-logout-prefs@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookieNamed(t, app, user.Email, "StrongPass1", secureWireName(t, authCookieName))

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/sessions/current", nil)
	request.Header.Set("Cookie", joinCookieHeader(authCookie,
		"__Host-"+languageCookieName+"=ru", "__Host-"+timezoneCookieName+"=America/Toronto"))
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusSeeOther)

	for _, name := range []string{languageCookieName, timezoneCookieName} {
		cleared := responseCookie(response.Cookies(), "__Host-"+name)
		if cleared == nil || cleared.Value != "" || !cleared.Expires.Before(time.Now()) || !cleared.Secure || cleared.Path != "/" || cleared.Domain != "" {
			t.Fatalf("sign-out did not retract __Host-%s; Set-Cookie: %q", name, response.Header.Values("Set-Cookie"))
		}
	}
}

func TestRetiredPreferenceCookiesExpireUnderCookieSecureOnly(t *testing.T) {
	expire := func(handler *Handler, cookies map[string]string) *http.Response {
		return runSealedCookieProbeRequest(t, cookies, func(c fiber.Ctx) error {
			handler.expireRetiredPreferenceCookies(c)
			return nil
		})
	}
	stale := map[string]string{languageCookieName: "ru", timezoneCookieName: "Etc/GMT+12"}

	secure := newSealedExpirySweepHandler()
	response := expire(secure, stale)
	defer func() { _ = response.Body.Close() }()
	for _, name := range []string{languageCookieName, timezoneCookieName} {
		cookie := responseCookie(response.Cookies(), name)
		if cookie == nil || cookie.Value != "" || !cookie.Expires.Before(time.Now()) || cookie.Path != "/" || !cookie.Secure || cookie.Domain != "" {
			t.Fatalf("a secure deployment did not expire the unprefixed %s at Path=/; Set-Cookie: %q", name, response.Header.Values("Set-Cookie"))
		}
	}

	absent := expire(secure, nil)
	defer func() { _ = absent.Body.Close() }()
	if values := absent.Header.Values("Set-Cookie"); len(values) != 0 {
		t.Fatalf("a request carrying no unprefixed preference cookie got Set-Cookie %q", values)
	}

	// RetirePrePrefixCookies is the one caller and gates on COOKIE_SECURE; with
	// it off the unprefixed names are the live ones.
	plain := newSealedExpirySweepHandler()
	plain.cookieSecure = false
	kept := runSealedCookieProbeRequest(t, stale, func(c fiber.Ctx) error {
		_ = plain.RetirePrePrefixCookies(c)
		return nil
	})
	defer func() { _ = kept.Body.Close() }()
	if values := kept.Header.Values("Set-Cookie"); len(values) != 0 {
		t.Fatalf("with COOKIE_SECURE off the unprefixed names are the live ones, yet got Set-Cookie %q", values)
	}
}

func dashboardBodyWithCookieHeader(t *testing.T, app *fiber.App, cookieHeader string) string {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Cookie", cookieHeader)
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	return mustReadBodyString(t, response.Body)
}
