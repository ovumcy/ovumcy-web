package api

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/pquerna/otp/totp"
)

const requiredNoticeEN = "This server requires two-factor sign-in. Set it up to continue."

func newHeldStepupFixture(t *testing.T, email string) (*oidcStepupFixture, *Handler) {
	t.Helper()
	var handler *Handler
	fixture := newOIDCStepupFixtureWithOptions(t, email, onboardingTestAppOptions{
		onHandler: func(built *Handler) { handler = built },
	}, nil)
	fixture.oidcStub.reauthErr = nil
	return fixture, handler
}

// A step-up can be started before the requirement is switched on and come back
// after it; the completion resolves the session itself, so it refuses there.
func TestASVS_V6_3_3_StepupCompletionsChangeNothingForAHeldAccount(t *testing.T) {
	for _, operation := range []string{"data-wipe", "deletion"} {
		t.Run(operation, func(t *testing.T) {
			fixture, handler := newHeldStepupFixture(t, "totp-held-"+operation+"@example.com")
			seedStepupDayEntry(t, fixture)
			start := postErasureStepupStart(t, fixture, "/api/v1/users/current/"+operation+"/step-up")
			stepupCookie := readStepupCookie(t, start)
			handler.SetRequireTOTP(true)

			response := postOIDCStepupCallback(t, fixture, stepupCookie, extractStepupCallbackState(t, fixture), "callback-code")

			assertSettingsRefusalRedirect(t, response, totpSetupRequiredErrorSpec())
			if days, accounts := countStepupDayEntries(t, fixture), countStepupAccounts(t, fixture); days != 1 || accounts != 1 {
				t.Fatalf("a held account was erased: day entries %d, accounts %d", days, accounts)
			}
		})
	}

	t.Run("identity link", func(t *testing.T) {
		fixture, handler := newHeldStepupFixture(t, "totp-held-link@example.com")
		start := postOIDCIdentityLinkStepupStart(t, fixture)
		stepupCookie := readStepupCookie(t, start)
		rows := oidcIdentityRowCount(t, fixture)
		handler.SetRequireTOTP(true)

		response := postOIDCStepupCallback(t, fixture, stepupCookie, extractStepupCallbackState(t, fixture), "callback-code")

		assertSettingsRefusalRedirect(t, response, totpSetupRequiredErrorSpec())
		assertNoPendingLinkParked(t, response)
		if got := oidcIdentityRowCount(t, fixture); got != rows || fixture.oidcStub.lastIdentityLinkCode != "" {
			t.Fatalf("a held account reached the link verification: rows %d -> %d", rows, got)
		}
	})

	t.Run("session revoke", func(t *testing.T) {
		fixture, handler := newHeldStepupFixture(t, "totp-held-sessions@example.com")
		other := issueAuthCookieForUserNamed(t, fixture.user, secureWireName(t, authCookieName))
		start := startSessionRevokeStepup(t, fixture, oidcStepupSessionTargetOthers)
		stepupCookie := readStepupCookie(t, start)
		version := storedAuthSessionVersion(t, fixture.database, fixture.user.ID)
		handler.SetRequireTOTP(true)

		response := postOIDCStepupCallback(t, fixture, stepupCookie, extractStepupCallbackState(t, fixture), "callback-code")

		assertSettingsRefusalRedirect(t, response, totpSetupRequiredErrorSpec())
		if after := storedAuthSessionVersion(t, fixture.database, fixture.user.ID); after != version {
			t.Fatalf("a held account revoked sessions: version %d -> %d", version, after)
		}
		handler.SetRequireTOTP(false)
		if got := stepupFixtureDashboardStatus(t, fixture, other); got != http.StatusOK {
			t.Fatalf("the other device = %d, want 200", got)
		}
	})
}

// Every closed page leads to the setup page, which mints a new secret on each
// visit, so a second tab strands the first one. Codes from the first must not
// spend the budget that would then shut the account out of setup altogether.
func TestASVS_V6_3_3_ASecondTabDoesNotLockTheAccountOutOfSetup(t *testing.T) {
	app, database, handler := newOnboardingTestAppWithHandler(t)
	user := createOnboardingTestUser(t, database, "totp-gate-tabs@example.com", "StrongPass1!", true)
	session := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")
	handler.SetRequireTOTP(true)

	// autocomplete="off" is part of the contract: without it a reload in Firefox
	// sends the replaced page's id again.
	setupIDField := regexp.MustCompile(`name="setup_id" value="([A-Z2-7]{26})" autocomplete="off"`)
	openSetup := func() (cookie, secret, setupID string) {
		t.Helper()
		page, body := totpGateRequest(t, app, http.MethodGet, totpSetupPagePath, session, nil)
		match := setupIDField.FindStringSubmatch(body)
		if match == nil {
			t.Fatal("the setup form names no setup")
		}
		return totpSetupCookieName + "=" + responseCookieValue(page.Cookies(), totpSetupCookieName), totpSecretFromSetupPage(t, body), match[1]
	}
	submit := func(cookie, secret, setupID, password string) (*http.Response, string) {
		t.Helper()
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("GenerateCode: %v", err)
		}
		return totpGateRequest(t, app, http.MethodPost, "/api/v1/users/current/2fa", session+"; "+cookie,
			url.Values{"_method": {"PUT"}, "code": {code}, "password": {password}, "setup_id": {setupID}})
	}

	_, firstSecret, firstID := openSetup()
	if closed, _ := totpGateRequest(t, app, http.MethodGet, "/dashboard", session, nil); closed.Header.Get("Location") != totpSetupPagePath {
		t.Fatalf("second tab: %d Location %q, want the setup page", closed.StatusCode, closed.Header.Get("Location"))
	}
	cookie, secondSecret, secondID := openSetup()

	// The password is judged first: without it the answer says nothing of setup.
	if refused, body := submit(cookie, firstSecret, firstID, "WrongPass1!"); refused.StatusCode == http.StatusConflict || strings.Contains(body, "totp setup replaced") {
		t.Fatalf("a wrong password reached the replaced-page answer: %d %q", refused.StatusCode, body)
	}

	// One more than the enrollment-code budget allows. The last carries a code
	// of the current secret, which the replaced page cannot enroll either.
	for attempt := range 6 {
		secret := firstSecret
		if attempt == 5 {
			secret = secondSecret
		}
		refused, body := submit(cookie, secret, firstID, "StrongPass1!")
		if refused.StatusCode != http.StatusConflict || !strings.Contains(body, `"key":"totp setup replaced"`) {
			t.Fatalf("attempt %d from the replaced page: %d %q, want 409 naming the newer page", attempt+1, refused.StatusCode, body)
		}
		if responseCookie(refused.Cookies(), totpSetupCookieName) != nil {
			t.Fatal("the refusal touched the newer page's setup cookie")
		}
	}

	if finished, body := submit(cookie, secondSecret, secondID, "StrongPass1!"); finished.StatusCode != http.StatusSeeOther || responseCookieValue(finished.Cookies(), authCookieName) == "" {
		t.Fatalf("setup from the newer page: %d %q, want it to finish", finished.StatusCode, body)
	}
}

// SameSite=Lax sends the session with a link followed from another site, so
// the setup page must not replace a key the owner may have scanned already.
func TestASVS_V6_3_3_ALinkFromAnotherSiteKeepsThePendingSetup(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	var handler *Handler
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
		auditLogEnabled: true,
		onHandler:       func(built *Handler) { handler = built },
	})
	user := createOnboardingTestUser(t, database, "totp-gate-link@example.com", "StrongPass1!", true)
	session := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")
	handler.SetRequireTOTP(true)

	visit := func(site, dest, purpose, cookie string) (string, string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, totpSetupPagePath, nil)
		request.Header.Set("Cookie", cookie)
		request.Header.Set("Sec-Fetch-Site", site)
		request.Header.Set("Sec-Fetch-Dest", dest)
		request.Header.Set("Sec-Purpose", purpose)
		response := mustAppResponse(t, app, request)
		body := mustReadBodyString(t, response.Body)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("setup page (%s): %d", site, response.StatusCode)
		}
		if setup := responseCookie(response.Cookies(), totpSetupCookieName); setup != nil {
			return totpSetupCookieName + "=" + setup.Value, body
		}
		return "", body
	}

	// Nothing is pending yet, so an inbound link opens setup as usual.
	pending, body := visit("cross-site", "document", "", session)
	if pending == "" {
		t.Fatal("a link from another site cannot start setup")
	}
	if typed, _ := visit("none", "document", "", session); typed == "" {
		t.Fatal("a typed address cannot start setup")
	}
	secret := totpSecretFromSetupPage(t, body)

	for _, refused := range []struct{ site, dest, purpose, reason string }{
		{"cross-site", "document", "", "off_origin_initiator"},
		{"same-site", "document", "", "off_origin_initiator"},
		{"same-origin", "iframe", "", "unsupported_destination"},
		{"same-origin", "document", "prefetch", "speculative_load"},
		{"none", "document", "", "no_initiator"},
	} {
		site := refused.site + " " + refused.dest + " " + refused.purpose
		output.Reset()
		replaced, notice := visit(refused.site, refused.dest, refused.purpose, session+"; "+pending)
		if replaced != "" || strings.Contains(notice, "data-totp-manual-secret") {
			t.Fatalf("a %s visit replaced the pending key", site)
		}
		if !strings.Contains(notice, "data-settings-2fa-setup-pending") || !strings.Contains(notice, `href="/settings/2fa"`) || !strings.Contains(notice, `action="/logout"`) {
			t.Fatalf("the %s visit offers no way on", site)
		}
		if line := securityEventLine(t, output.String(), "settings.2fa.setup", "denied"); !strings.Contains(line, `reason="`+refused.reason+`"`) {
			t.Fatalf("the refusal does not say why: %q", line)
		}
	}

	if restarted, fresh := visit("same-origin", "document", "", session+"; "+pending); restarted == "" || totpSecretFromSetupPage(t, fresh) == secret {
		t.Fatal("starting over from the page itself minted no new key")
	}

	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	finished, finishedBody := totpGateRequest(t, app, http.MethodPost, "/api/v1/users/current/2fa", session+"; "+pending,
		url.Values{"_method": {"PUT"}, "code": {code}, "password": {"StrongPass1!"}})
	if finished.StatusCode != http.StatusSeeOther || responseCookieValue(finished.Cookies(), authCookieName) == "" {
		t.Fatalf("the pending setup did not finish: %d %q", finished.StatusCode, finishedBody)
	}
}

// ASVS V16.3.2: a request the setup requirement refuses leaves one line, a
// redirected page as well as an API answer.
func TestASVS_V16_3_2_ARefusalForMissingTwoFactorIsASecurityEvent(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	var handler *Handler
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
		auditLogEnabled: true,
		onHandler:       func(built *Handler) { handler = built },
	})
	user := createOnboardingTestUser(t, database, "totp-gate-event@example.com", "StrongPass1!", true)
	session := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")
	handler.SetRequireTOTP(true)

	for _, path := range []string{"/dashboard", "/api/v1/users/current"} {
		output.Reset()
		totpGateRequest(t, app, http.MethodGet, path, session, nil)
		line := securityEventLine(t, output.String(), "access.two_factor_setup", "denied")
		if !strings.Contains(line, `reason="two-factor setup required"`) {
			t.Fatalf("%s: the event does not say why: %q", path, line)
		}
		assertSecurityEventNamesActor(t, output.String(), "access.two_factor_setup", "denied", user.ID)
	}

	output.Reset()
	totpGateRequest(t, app, http.MethodGet, totpSetupPagePath, session, nil)
	if strings.Contains(output.String(), "access.two_factor_setup") {
		t.Fatal("the setup page itself was recorded as a refusal")
	}
}

// waitForEarlyTOTPStep keeps a test that depends on which step a code belongs
// to away from the next step boundary.
func waitForEarlyTOTPStep() {
	if into := time.Now().Unix() % 30; into > 20 {
		time.Sleep(time.Duration(30-into) * time.Second)
	}
}

func TestASVS_V6_3_3_TurningTwoFactorOffHoldsTheAccountUntilItIsSetUpAgain(t *testing.T) {
	app, database, handler := newOnboardingTestAppWithHandler(t)
	user := createOnboardingTestUser(t, database, "totp-gate-replace@example.com", "StrongPass1!", true)
	session := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")
	handler.SetRequireTOTP(true)

	enable := func(cookie string, offset time.Duration) (string, string) {
		t.Helper()
		page, body := totpGateRequest(t, app, http.MethodGet, "/settings/2fa", cookie, nil)
		setup := responseCookieValue(page.Cookies(), totpSetupCookieName)
		secret := totpSecretFromSetupPage(t, body)
		code, err := totp.GenerateCode(secret, time.Now().Add(offset))
		if err != nil {
			t.Fatalf("GenerateCode: %v", err)
		}
		response, responseBody := totpGateRequest(t, app, http.MethodPost, "/api/v1/users/current/2fa",
			cookie+"; "+totpSetupCookieName+"="+setup,
			url.Values{"_method": {"PUT"}, "code": {code}, "password": {"StrongPass1!"}})
		renewed := responseCookieValue(response.Cookies(), authCookieName)
		if renewed == "" {
			t.Fatalf("enable: %d %q", response.StatusCode, responseBody)
		}
		return authCookieName + "=" + renewed, secret
	}

	// Enrolled with the previous step's code, so the current one still disables.
	waitForEarlyTOTPStep()
	session, secret := enable(session, -30*time.Second)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	disabled, disabledBody := totpGateRequest(t, app, http.MethodPost, "/api/v1/users/current/2fa", session,
		url.Values{"_method": {"DELETE"}, "code": {code}, "password": {"StrongPass1!"}})
	renewed := responseCookieValue(disabled.Cookies(), authCookieName)
	if renewed == "" {
		t.Fatalf("disable: %d %q", disabled.StatusCode, disabledBody)
	}
	session = authCookieName + "=" + renewed

	// /settings is closed again, so the setup page is where the confirmation
	// has to appear.
	if got := disabled.Header.Get("Location"); disabled.StatusCode != http.StatusSeeOther || got != totpSetupPagePath {
		t.Fatalf("disable: %d Location %q, want 303 to the setup page", disabled.StatusCode, got)
	}
	flash := responseCookieValue(disabled.Cookies(), flashCookieName)
	_, setupPage := totpGateRequest(t, app, http.MethodGet, totpSetupPagePath, session+"; "+flashCookieName+"="+flash, nil)
	if flash == "" || !strings.Contains(setupPage, `data-flash-key="settings.2fa.disabled_status" data-flash-status="success"`) {
		t.Fatal("the setup page does not confirm that two-factor sign-in was turned off")
	}

	if held, _ := totpGateRequest(t, app, http.MethodGet, "/dashboard", session, nil); held.Header.Get("Location") != totpSetupPagePath {
		t.Fatalf("after turning two-factor off: %d Location %q, want the setup page", held.StatusCode, held.Header.Get("Location"))
	}
	session, _ = enable(session, 0)
	if after, _ := totpGateRequest(t, app, http.MethodGet, "/dashboard", session, nil); after.StatusCode != http.StatusOK {
		t.Fatalf("after setting it up again: %d, want 200", after.StatusCode)
	}
}

// A page left open when the requirement is switched on saves through HTMX; the
// refusal it swaps in says what to do, in the page's language.
func TestASVS_V6_3_3_ADayFormSaveOfAnOpenPageIsAnsweredWithTheNotice(t *testing.T) {
	app, database, handler := newOnboardingTestAppWithHandler(t)
	user := createOnboardingTestUser(t, database, "totp-gate-dayform@example.com", "StrongPass1!", true)
	cookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")
	handler.SetRequireTOTP(true)

	request := httptest.NewRequest(http.MethodPut, "/api/v1/days/2026-01-02", strings.NewReader(url.Values{"is_period": {"true"}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", cookie)
	response := mustAppResponse(t, app, request)
	body := mustReadBodyString(t, response.Body)

	if response.StatusCode != http.StatusForbidden || !strings.Contains(body, requiredNoticeEN) {
		t.Fatalf("day save: %d %q, want 403 carrying the notice", response.StatusCode, body)
	}
	var days int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", user.ID).Count(&days).Error; err != nil || days != 0 {
		t.Fatalf("a held account saved a day: %d rows (err %v)", days, err)
	}
}

// An account that signs in only through SSO finishes setup: it sets a local
// password through the provider step-up, saves the recovery code where one is
// minted, turns two-factor on and reaches the application.
func TestASVS_V6_3_3_AnSSOOnlyAccountCanFinishSetup(t *testing.T) {
	for name, localSignIn := range map[string]bool{"local sign-in on": true, "local sign-in off": false} {
		t.Run(name, func(t *testing.T) {
			fixture, handler := newHeldStepupFixture(t, "totp-gate-sso-journey@example.com")
			fixture.oidcStub.localPublicAuthEnabled = localSignIn
			handler.SetRequireTOTP(true)
			csrfName := CSRFCookieWireName(true)
			totpName := secureWireName(t, totpSetupCookieName)
			authName := secureWireName(t, authCookieName)

			page, body := totpGateRequest(t, fixture.app, http.MethodGet, "/settings/2fa", fixture.authCookie, nil)
			csrfCookie := responseCookie(page.Cookies(), csrfName)
			if csrfCookie == nil {
				t.Fatalf("setup page: %d, no CSRF cookie", page.StatusCode)
			}
			csrfToken := extractCSRFTokenFromHTML(t, body)
			start, startBody := totpGateRequest(t, fixture.app, http.MethodPost, "/api/v1/users/current/password/step-up",
				settingsCookieHeader(fixture.authCookie, csrfCookie),
				url.Values{"csrf_token": {csrfToken}, "new_password": {"EvenStronger2"}, "confirm_password": {"EvenStronger2"}})
			if fixture.oidcStub.lastReauthState == "" {
				t.Fatalf("password step-up did not start: %d %q", start.StatusCode, startBody)
			}

			done := postOIDCStepupCallback(t, fixture, readStepupCookie(t, start), fixture.oidcStub.lastReauthState, "callback-code")
			renewed := responseCookie(done.Cookies(), authName)
			if renewed == nil || renewed.Value == "" {
				t.Fatalf("password was not set: %d %q", done.StatusCode, mustReadBodyString(t, done.Body))
			}
			session := cookiePair(renewed)

			reveal := responseCookie(done.Cookies(), secureWireName(t, recoveryCodeCookieName))
			if minted := reveal != nil && reveal.Value != ""; minted != localSignIn {
				t.Fatalf("recovery code minted = %t, want %t", minted, localSignIn)
			}
			if localSignIn {
				recovery, recoveryBody := totpGateRequest(t, fixture.app, http.MethodGet, "/recovery-code", session+"; "+cookiePair(reveal), nil)
				if recovery.StatusCode != http.StatusOK || !strings.Contains(recoveryBody, "OVUM-") {
					t.Fatalf("recovery-code page: %d", recovery.StatusCode)
				}
			}

			page, body = totpGateRequest(t, fixture.app, http.MethodGet, "/settings/2fa", session, nil)
			setup := responseCookie(page.Cookies(), totpName)
			csrfCookie = responseCookie(page.Cookies(), csrfName)
			if page.StatusCode != http.StatusOK || setup == nil || csrfCookie == nil {
				t.Fatalf("setup page after the password: %d", page.StatusCode)
			}
			code, err := totp.GenerateCode(totpSecretFromSetupPage(t, body), time.Now())
			if err != nil {
				t.Fatalf("GenerateCode: %v", err)
			}
			enabled, enabledBody := totpGateRequest(t, fixture.app, http.MethodPost, "/api/v1/users/current/2fa",
				settingsCookieHeader(session, csrfCookie)+"; "+cookiePair(setup),
				url.Values{"_method": {"PUT"}, "csrf_token": {extractCSRFTokenFromHTML(t, body)}, "code": {code}, "password": {"EvenStronger2"}})
			final := responseCookie(enabled.Cookies(), authName)
			if final == nil || final.Value == "" {
				t.Fatalf("enable: %d %q", enabled.StatusCode, enabledBody)
			}
			if got := stepupFixtureDashboardStatus(t, fixture, cookiePair(final)); got != http.StatusOK {
				t.Fatalf("dashboard after setup = %d, want 200", got)
			}
		})
	}
}
