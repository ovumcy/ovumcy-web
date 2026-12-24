package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// signOutRequestFromTab is "Log out" with the cookies the browser holds now.
func signOutRequestFromTab(browser *twoTabsBrowser, method string, path string, headers map[string]string) *http.Request {
	form := url.Values{"csrf_token": {browser.ctx.csrfToken}}
	request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept-Language", "en")
	pairs := make([]string, 0, len(browser.cookies))
	for name, value := range browser.cookies {
		pairs = append(pairs, name+"="+value)
	}
	request.Header.Set("Cookie", strings.Join(pairs, "; "))
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	return request
}

func pageSignOut(browser *twoTabsBrowser) *http.Request {
	return signOutRequestFromTab(browser, http.MethodPost, "/logout", map[string]string{"Accept": twoTabsBrowserAccept})
}

func liveSessions(t *testing.T, ctx settingsSecurityTestContext) int64 {
	t.Helper()
	var count int64
	version := storedSessionVersion(t, ctx.database, ctx.user.ID)
	if err := ctx.database.Model(&models.AuthSession{}).
		Where("user_id = ? AND session_version = ? AND revoked_at IS NULL", ctx.user.ID, version).
		Count(&count).Error; err != nil {
		t.Fatalf("count live sessions: %v", err)
	}
	return count
}

// requireNothingSignedOut is the whole claim of a sign-out that ended nothing:
// it says so, it leaves every cookie and cache of the browser alone, it starts
// no provider sign-out, and the audit stream records no success.
func requireNothingSignedOut(t *testing.T, refused *http.Response, logged string, want string) {
	t.Helper()
	spec := settingsSessionChangedErrorSpec()
	if body := mustReadBodyString(t, refused.Body); refused.StatusCode != spec.Status || !strings.Contains(body, want) {
		t.Fatalf("sign-out of a session that was over = %d %q, want %d %q", refused.StatusCode, body, spec.Status, want)
	}
	for _, name := range []string{authCookieName, oidcLogoutBridgeCookieName, languageCookieName, timezoneCookieName} {
		if cookie := responseCookie(refused.Cookies(), name); cookie != nil {
			t.Errorf("a sign-out that ended nothing touched %s: %+v", name, cookie)
		}
	}
	for _, name := range []string{headerClearSiteData, "Location", "HX-Redirect"} {
		if value := refused.Header.Get(name); value != "" {
			t.Errorf("a sign-out that ended nothing sent %s: %q", name, value)
		}
	}
	if strings.Contains(logged, `action="auth.logout" outcome="success"`) {
		t.Errorf("the audit stream records a sign-out that did not happen:\n%s", logged)
	}
	if strings.Count(logged, `action="auth.logout"`) != 1 || !strings.Contains(logged, `reason="session changed nothing done"`) {
		t.Errorf("want one auth.logout line naming the refusal, got:\n%s", logged)
	}
}

// ASVS V7.4.1: "Log out" in one tab while another tab ends a device, which
// replaces the session both tabs hold. The sign-out reaches only the old
// session, so it must not be answered as done while the new one is live; the
// next press, with the new cookie, ends every session of the account.
func TestSignOutSaysSoWhenAnotherTabReplacedItsSession(t *testing.T) {
	runSignOutOfAReplacedSession(t, false)
}

func TestSignOutSaysSoWhenAnotherTabReplacedItsSessionOnPostgres(t *testing.T) {
	runSignOutOfAReplacedSession(t, true)
}

func runSignOutOfAReplacedSession(t *testing.T, postgres bool) {
	t.Helper()
	key := settingsSessionChangedErrorSpec().Key
	cases := []struct {
		name         string
		method, path string
		headers      map[string]string
		refusalFirst bool
		want         string
	}{
		{name: "page, refusal arrives last", method: http.MethodPost, path: "/logout", headers: map[string]string{"Accept": twoTabsBrowserAccept}, want: refusedByAnotherTabMessage},
		{name: "page, refusal arrives first", method: http.MethodPost, path: "/logout", headers: map[string]string{"Accept": twoTabsBrowserAccept}, refusalFirst: true, want: refusedByAnotherTabMessage},
		{name: "script", method: http.MethodDelete, path: "/api/v1/sessions/current", headers: map[string]string{"Accept": "application/json"}, want: key},
		{name: "script naming no format", method: http.MethodDelete, path: "/api/v1/sessions/current", want: key},
		{name: "htmx", method: http.MethodPost, path: "/logout", headers: map[string]string{"HX-Request": "true"}, want: refusedByAnotherTabMessage},
	}
	hooks := &revokingWriteHooks{}
	options := providerLogoutTestAppOptions()
	options.auditLogEnabled, options.revokingWrites, options.postgres = true, hooks, postgres
	app, database := newOnboardingTestAppWithOptions(t, options)
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := settingsSecurityTestContext{app: app, database: database}
			ctx.user = createOnboardingTestUser(t, database, fmt.Sprintf("sign-out-race-%d@example.com", index), "StrongPass1", true)
			ctx.authCookie = loginAndExtractAuthCookieWithCSRF(t, app, ctx.user.Email, "StrongPass1")
			ctx.csrfCookie, ctx.csrfToken = loadSettingsCSRFContext(t, app, ctx.authCookie)
			persistOIDCLogoutStateForAuthCookie(t, database, ctx.authCookie, services.OIDCLogoutState{
				UserID:                ctx.user.ID,
				EndSessionEndpoint:    testOIDCIssuerURL + "/oidc/logout",
				IDTokenHint:           "raw-id-token",
				PostLogoutRedirectURL: testOIDCPostLogoutRedirectURL,
			})
			target := seedNamedDevice(t, ctx, fmt.Sprintf("sign-out-target-%d", index))
			bystander := seedNamedDevice(t, ctx, fmt.Sprintf("sign-out-bystander-%d", index))
			browser := newTwoTabsBrowser(ctx)

			var winner *http.Response
			hooks.beforeWrite = func() {
				hooks.beforeWrite = nil
				winner = signOutFromTab(t, ctx, "/"+target, twoTabsBrowserAccept)
			}
			refused, logged := captureAuditedRequest(t, app, signOutRequestFromTab(browser, tc.method, tc.path, tc.headers))
			if winner == nil || winner.StatusCode != http.StatusSeeOther {
				t.Fatalf("anchor: the other tab's request did not go through: %+v", winner)
			}
			if live := liveSessions(t, ctx); live != 2 || !deviceIsLive(t, ctx, bystander) {
				t.Fatalf("anchor: %d live sessions, want the replacement and the bystander", live)
			}
			requireNothingSignedOut(t, refused, logged, tc.want)

			if tc.refusalFirst {
				browser.receive(refused, winner)
			} else {
				browser.receive(winner, refused)
			}
			browser.requireSignedIn(t)
			assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "the session both tabs started with")

			again, logged := captureAuditedRequest(t, app, pageSignOut(browser))
			if location := again.Header.Get("Location"); again.StatusCode != http.StatusSeeOther || location != oidcLogoutBridgePath {
				t.Fatalf("the second press = %d %q, want 303 %s", again.StatusCode, location, oidcLogoutBridgePath)
			}
			securityEventLine(t, logged, "auth.logout", "success")
			if live := liveSessions(t, ctx); live != 0 {
				t.Fatalf("%d sessions outlived the second press", live)
			}
			browser.receive(again)
			if browser.cookies[authCookieName] != "" {
				t.Fatal("the second press left the auth cookie")
			}
		})
	}
}

// The same refusal when the other tab moved the account's session version
// instead: a password change re-issues that browser's session too.
func TestSignOutSaysSoWhenAnotherTabChangedThePassword(t *testing.T) {
	hooks := &revokingWriteHooks{}
	ctx := newSettingsSecurityTestContextWithOptions(t, "sign-out-password@example.com", onboardingTestAppOptions{enableCSRF: true, auditLogEnabled: true, revokingWrites: hooks})
	browser := newTwoTabsBrowser(ctx)
	var winner *http.Response
	hooks.beforeWrite = func() {
		hooks.beforeWrite = nil
		winner = settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/password",
			url.Values{"_method": {http.MethodPut}, "current_password": {"StrongPass1"}, "new_password": {"EvenStronger2"}, "confirm_password": {"EvenStronger2"}},
			map[string]string{"Accept": twoTabsBrowserAccept, "Accept-Language": "en"})
	}
	refused, logged := captureAuditedRequest(t, ctx.app, pageSignOut(browser))
	if winner == nil || responseCookie(winner.Cookies(), authCookieName) == nil {
		t.Fatalf("anchor: the password change re-issued no session: %+v", winner)
	}
	requireNothingSignedOut(t, refused, logged, refusedByAnotherTabMessage)
	browser.receive(winner, refused)
	browser.requireSignedIn(t)
}

// A device another one really ended has no newer session to fall back on: its
// cookie, left in place by the refusal, opens nothing from the first moment, and
// the browser comes to rest on the sign-in page.
func TestSignOutOfADeviceEndedElsewhereComesToRestOnTheSignInPage(t *testing.T) {
	hooks := &revokingWriteHooks{}
	ctx := newSettingsSecurityTestContextWithOptions(t, "sign-out-ended@example.com", onboardingTestAppOptions{enableCSRF: true, auditLogEnabled: true, revokingWrites: hooks})
	other := ctx
	other.authCookie = loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	other.csrfCookie, other.csrfToken = loadSettingsCSRFContext(t, ctx.app, other.authCookie)
	browser := newTwoTabsBrowser(ctx)
	var ended *http.Response
	hooks.beforeWrite = func() {
		hooks.beforeWrite = nil
		own := services.AuthSessionIDHash(mustExtractAuthSessionIDFromCookieHeader(t, ctx.authCookie))
		ended = signOutFromTab(t, other, "/"+own, twoTabsBrowserAccept)
	}
	refused, logged := captureAuditedRequest(t, ctx.app, pageSignOut(browser))
	if ended == nil || ended.StatusCode != http.StatusSeeOther {
		t.Fatalf("anchor: the other device's request did not go through: %+v", ended)
	}
	requireNothingSignedOut(t, refused, logged, refusedByAnotherTabMessage)
	browser.receive(refused)

	requireRestsOnSignInPage(t, browser, "/settings")
	requireRestsOnSignInPage(t, browser, "/dashboard")
	after := newTwoTabsBrowser(other)
	after.receive(ended)
	after.requireSignedIn(t)
}

func requireRestsOnSignInPage(t *testing.T, browser *twoTabsBrowser, path string) {
	t.Helper()
	page, _ := browser.open(t, path)
	if location := page.Header.Get("Location"); page.StatusCode != http.StatusSeeOther || location != "/login" {
		t.Fatalf("%s with an ended session = %d %q, want 303 /login", path, page.StatusCode, location)
	}
	if login, _ := browser.open(t, "/login"); login.StatusCode != http.StatusOK {
		t.Fatalf("/login with an ended session = %d %q, want 200", login.StatusCode, login.Header.Get("Location"))
	}
}

// A sign-out past the idle limit, refused because another request of the same
// session reached the limit first: it ended nothing either, and its line still
// says the session was idle.
func TestSignOutPastTheIdleLimitSaysSoWhenItsSessionIsOver(t *testing.T) {
	hooks := &revokingWriteHooks{}
	ctx := newSettingsSecurityTestContextWithOptions(t, "sign-out-idle@example.com", onboardingTestAppOptions{enableCSRF: true, auditLogEnabled: true, revokingWrites: hooks})
	browser := newTwoTabsBrowser(ctx)
	ageAuthSessions(t, ctx.database, ctx.user.ID, 31*time.Minute)
	bystander := seedNamedDevice(t, ctx, "idle-bystander")
	hooks.beforeWrite = func() {
		hooks.beforeWrite = nil
		assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "anchor: the idle session")
	}
	refused, logged := captureAuditedRequest(t, ctx.app, pageSignOut(browser))
	requireNothingSignedOut(t, refused, logged, refusedByAnotherTabMessage)
	if !strings.Contains(logged, `idle="true"`) {
		t.Errorf("the refused line does not say the session was idle:\n%s", logged)
	}
	if !deviceIsLive(t, ctx, bystander) {
		t.Fatal("the refused sign-out ended another device")
	}
	browser.receive(refused)
	requireRestsOnSignInPage(t, browser, "/dashboard")
}

// The account's sign-out budget is neither spent by a refused sign-out nor able
// to replace its answer: a budget of one still covers the press that works, and
// once spent it does not turn "nothing was ended" into "too many".
func TestSignOutOfAReplacedSessionLeavesTheBudgetAlone(t *testing.T) {
	hooks := &revokingWriteHooks{}
	ctx := newSettingsSecurityTestContextWithOptions(t, "sign-out-budget@example.com", onboardingTestAppOptions{
		enableCSRF: true, auditLogEnabled: true, revokingWrites: hooks,
		onHandler: func(handler *Handler) { handler.authService.ConfigureLogoutAttemptLimits(1, time.Hour) },
	})
	for _, tc := range []struct {
		name        string
		wantLimited bool
	}{
		{name: "unspent"},
		{name: "spent", wantLimited: true},
	} {
		ctx.user.AuthSessionVersion = storedSessionVersion(t, ctx.database, ctx.user.ID)
		ctx.authCookie = loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
		ctx.csrfCookie, ctx.csrfToken = loadSettingsCSRFContext(t, ctx.app, ctx.authCookie)
		target := seedNamedDevice(t, ctx, "budget-"+tc.name)
		browser := newTwoTabsBrowser(ctx)
		var winner *http.Response
		hooks.beforeWrite = func() {
			hooks.beforeWrite = nil
			winner = signOutFromTab(t, ctx, "/"+target, twoTabsBrowserAccept)
		}
		refused, logged := captureAuditedRequest(t, ctx.app, pageSignOut(browser))
		requireNothingSignedOut(t, refused, logged, refusedByAnotherTabMessage)
		browser.receive(winner, refused)

		_, logged = captureAuditedRequest(t, ctx.app, pageSignOut(browser))
		if limited := strings.Contains(logged, "too many logout attempts"); limited != tc.wantLimited {
			t.Fatalf("%s budget: limited = %v on the second press:\n%s", tc.name, limited, logged)
		}
		if live := liveSessions(t, ctx); live != 0 {
			t.Fatalf("%s budget: %d sessions outlived the second press", tc.name, live)
		}
	}
}

// The sign-out can also reach the server after the other tab's request
// committed, and is refused at the gate. It must not pass for a sign-out there
// either: the browser, still signed in, is told that nothing was ended.
func TestALateSignOutWithAReplacedCookieIsNotPassedOverInSilence(t *testing.T) {
	for name, replace := range map[string]func(*testing.T, settingsSecurityTestContext) *http.Response{
		"a device ended": func(t *testing.T, ctx settingsSecurityTestContext) *http.Response {
			return signOutFromTab(t, ctx, "/"+seedNamedDevice(t, ctx, "late-target"), twoTabsBrowserAccept)
		},
		"recovery code replaced": func(t *testing.T, ctx settingsSecurityTestContext) *http.Response {
			winner := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/recovery-code",
				url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": twoTabsBrowserAccept, "Accept-Language": "en"})
			if responseCookie(winner.Cookies(), recoveryCodeCookieName) == nil {
				t.Fatal("anchor: the new recovery code is not handed over in a cookie")
			}
			return winner
		},
		"all other devices ended": func(t *testing.T, ctx settingsSecurityTestContext) *http.Response {
			return signOutFromTab(t, ctx, "", twoTabsBrowserAccept)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := newSettingsSecurityTestContext(t, "sign-out-late@example.com")
			browser := newTwoTabsBrowser(ctx)
			late := pageSignOut(browser)
			scripts := []*http.Request{
				signOutRequestFromTab(browser, http.MethodDelete, "/api/v1/sessions/current", map[string]string{"Accept": "application/json"}),
				signOutRequestFromTab(browser, http.MethodPost, "/logout", map[string]string{"Accept": "*/*"}),
			}
			winner := replace(t, ctx)
			if winner.StatusCode != http.StatusSeeOther || responseCookie(winner.Cookies(), authCookieName) == nil {
				t.Fatalf("anchor: the other tab's request replaced no session: %+v", winner)
			}

			refused := mustAppResponse(t, ctx.app, late)
			if location := refused.Header.Get("Location"); refused.StatusCode != http.StatusSeeOther || location != "/login" {
				t.Fatalf("a late sign-out = %d %q, want 303 /login", refused.StatusCode, location)
			}
			answers := []*http.Response{refused}
			for _, script := range scripts {
				answer := mustAppResponse(t, ctx.app, script)
				if answer.StatusCode != http.StatusUnauthorized {
					t.Fatalf("a late %s %s by a script = %d, want 401", script.Method, script.URL.Path, answer.StatusCode)
				}
				answers = append(answers, answer)
			}
			for _, response := range answers {
				for _, name := range []string{authCookieName, recoveryCodeCookieName, totpSetupCookieName, calendarFeedRevealCookieName, oidcLinkPendingCookieName} {
					if cookie := responseCookie(response.Cookies(), name); cookie != nil {
						t.Fatalf("a late sign-out touched %s: %+v", name, cookie)
					}
				}
			}

			// With no newer session the browser rests on the sign-in page, which
			// says why; the page's own check retracts a cookie of a moved version.
			alone := newTwoTabsBrowser(ctx)
			alone.receive(refused)
			if login, body := alone.open(t, "/login"); login.StatusCode != http.StatusOK || !strings.Contains(body, "You are not signed in") {
				t.Fatalf("/login after a late sign-out = %d, want 200 with the notice", login.StatusCode)
			}

			browser.receive(winner)
			browser.receive(answers...)
			requireRefusalShownAfterLogin(t, browser)
		})
	}
}
