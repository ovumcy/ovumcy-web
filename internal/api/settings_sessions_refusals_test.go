package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// signOutBeforeVersionBump commits a sign-out of userID right before the next
// version bump, inside its transaction, so that bump's compare-and-set fails
// once and the rollback takes the simulated sign-out with it.
func signOutBeforeVersionBump(t *testing.T, database *gorm.DB, userID uint) *atomic.Bool {
	t.Helper()
	const name = "test:sign-out-before-version-bump"
	var fired atomic.Bool
	if err := database.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]any)
		if !ok {
			return
		}
		if _, bumps := updates["auth_session_version"]; !bumps || !fired.CompareAndSwap(false, true) {
			return
		}
		if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET auth_session_version = auth_session_version + 1 WHERE id = ?", userID).Error; err != nil {
			t.Errorf("simulate the sign-out: %v", err)
		}
	}); err != nil {
		t.Fatalf("register the sign-out callback: %v", err)
	}
	t.Cleanup(func() { _ = database.Callback().Update().Remove(name) })
	return &fired
}

// ASVS V7.5.2 (WEB-647): a device signed out after its password was verified
// does not get to sign the others out, and its cookie is left for a later
// refusal to retract.
func TestSignOutOfTheOthersRefusesADeviceSignedOutAfterItsPasswordCheck(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-midway@example.com")
	before := storedAuthSessionVersion(t, ctx.database, ctx.user.ID)
	fired := signOutBeforeVersionBump(t, ctx.database, ctx.user.ID)

	response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	if !fired.Load() {
		t.Fatal("anchor: the request never reached the version bump")
	}
	spec := settingsSessionChangedErrorSpec()
	if body := mustReadBodyString(t, response.Body); response.StatusCode != spec.Status || !strings.Contains(body, spec.Key) {
		t.Fatalf("sign-out from a signed-out device = %d %q, want %d %s", response.StatusCode, body, spec.Status, spec.Key)
	}
	if cookie := responseCookie(response.Cookies(), authCookieName); cookie != nil {
		t.Fatalf("the refused sign-out touched the auth cookie: %v", cookie)
	}
	if after := storedAuthSessionVersion(t, ctx.database, ctx.user.ID); after != before {
		t.Fatalf("the refused sign-out moved the version from %d to %d", before, after)
	}
}

// An HTMX sign-out is sent to the settings page by header: a 303 would be
// followed inside the fragment.
func TestSignOutOfADeviceAnswersHTMXWithARedirectHeader(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-htmx@example.com")
	target := seedOtherDevice(t, ctx.database, ctx.user)
	response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+target, url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "text/html", "HX-Request": "true"})
	if got := response.Header.Get("HX-Redirect"); response.StatusCode != http.StatusOK || got != "/settings" {
		t.Fatalf("htmx sign-out = %d HX-Redirect %q, want 200 /settings", response.StatusCode, got)
	}
}

// A settings page that cannot read the device list refuses: rendered without it,
// it would say that no other device is signed in.
func TestSettingsPageRefusesWhenListingDevicesFails(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-list-fault@example.com")
	const name = "test:fail-device-list"
	var fired atomic.Bool
	if err := ctx.database.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if _, list := tx.Statement.Dest.(*[]models.AuthSession); list {
			fired.Store(true)
			_ = tx.AddError(gorm.ErrInvalidDB)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctx.database.Callback().Query().Remove(name) })

	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", ctx.authCookie)
	response := mustAppResponse(t, ctx.app, request)
	if !fired.Load() {
		t.Fatal("anchor: the page never read the device list")
	}
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("settings page with an unreadable device list = %d, want 500", response.StatusCode)
	}
}

func signInFromABrowserHolding(t *testing.T, ctx settingsSecurityTestContext, cookieHeader string) *http.Response {
	t.Helper()
	page := mustAppResponse(t, ctx.app, httptest.NewRequest(http.MethodGet, "/login", nil))
	body, _ := io.ReadAll(page.Body)
	csrfCookie := responseCookie(page.Cookies(), "ovumcy_csrf")
	if csrfCookie == nil {
		t.Fatal("login page set no csrf cookie")
	}
	form := url.Values{"email": {ctx.user.Email}, "password": {"StrongPass1"}, "csrf_token": {extractCSRFTokenFromAuthPage(t, string(body))}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", joinCookieHeader(cookieHeader, cookiePair(csrfCookie)))
	return mustAppResponse(t, ctx.app, request)
}

// ASVS V7.5.2 (WEB-647): a session the registry cannot record is not issued, or
// the owner would hold one that no device list shows.
func TestSignInIssuesNoSessionTheRegistryCannotRecord(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-unrecorded@example.com")
	if err := ctx.database.Exec(`CREATE TRIGGER fail_register BEFORE INSERT ON auth_sessions BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	response := signInFromABrowserHolding(t, ctx, "")
	spec := authSessionCreateErrorSpec()
	if body := mustReadBodyString(t, response.Body); response.StatusCode != spec.Status || !strings.Contains(body, spec.Key) {
		t.Fatalf("sign-in with an unwritable registry = %d %q, want %d %s", response.StatusCode, body, spec.Status, spec.Key)
	}
	if cookie := responseCookie(response.Cookies(), authCookieName); cookie != nil && cookie.Value != "" {
		t.Fatal("sign-in handed out a session the registry did not record")
	}
}

// A prior auth cookie that does not open is ignored: it must not refuse the
// sign-in that replaces it.
func TestSignInReplacesAPriorCookieThatDoesNotOpen(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-broken-prior@example.com")
	response := signInFromABrowserHolding(t, ctx, authCookieName+"="+secureCookieVersion+".bm90LWEtc2VhbGVkLXZhbHVl")
	if response.StatusCode >= http.StatusBadRequest {
		t.Fatalf("sign-in over a broken prior cookie = %d, want it to succeed", response.StatusCode)
	}
	assertAuthCookieOpensDashboard(t, ctx, reissuedAuthCookie(t, response, authCookieName), "the session the sign-in issued")
}

func TestMintSessionTokenRefusesAMissingUser(t *testing.T) {
	if token, sessionID, _, err := (&Handler{}).mintSessionToken(nil, 0); err == nil || token != "" || sessionID != "" {
		t.Fatalf("mintSessionToken(nil) = %q, %q, %v; want an error and no session", token, sessionID, err)
	}
}

// Only the session-revoke payload may name a session: another purpose carrying
// a target is refused whole rather than read as either.
func TestStepupPayloadOfAnotherPurposeCannotCarryASessionTarget(t *testing.T) {
	for name, state := range stepupSeamPurposes(t, 7) {
		if !state.payloadCompleteForPurpose() {
			t.Fatalf("control: the %s payload as built is refused", name)
		}
		if state.Purpose == oidcStepupPurposeSessionRevoke {
			continue
		}
		state.SessionTarget = oidcStepupSessionTargetOthers
		if state.payloadCompleteForPurpose() {
			t.Errorf("a %s payload naming a session target is accepted", name)
		}
	}
}

// ASVS V7.5.2 (WEB-647): a device step-up that cannot start arms no cookie.
func TestSessionRevokeStepupStartRefusesWithoutAProvider(t *testing.T) {
	for name, breakProvider := range map[string]func(*stubOIDCWorkflowService){
		"sso switched off":     func(stub *stubOIDCWorkflowService) { stub.enabled = false },
		"provider unreachable": func(stub *stubOIDCWorkflowService) { stub.reauthStartErr = services.ErrOIDCUnavailable },
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newOIDCStepupFixture(t, "sessions-stepup-start-refused@example.com")
			breakProvider(fixture.oidcStub)
			response := startSessionRevokeStepup(t, fixture, oidcStepupSessionTargetOthers)
			spec := settingsOIDCUnavailableErrorSpec()
			if body := mustReadBodyString(t, response.Body); response.StatusCode != spec.Status || !strings.Contains(body, spec.Key) {
				t.Fatalf("step-up start = %d %q, want %d %s", response.StatusCode, body, spec.Status, spec.Key)
			}
			if cookie := responseCookie(response.Cookies(), secureWireName(t, oidcStepupCookieName)); cookie != nil && cookie.Value != "" {
				t.Fatal("a start that was refused left the step-up cookie armed")
			}
		})
	}
}

// ASVS V7.5.2 (WEB-647): a device step-up that comes back without a fresh proof,
// or names a device that is not live, ends nothing and says why on the settings
// page. One whose own device was signed out meanwhile goes to sign-in instead.
func TestSessionRevokeStepupCallbackRefusalsEndNothing(t *testing.T) {
	cases := map[string]struct {
		target       string
		reauthErr    error
		form         url.Values
		signedOut    bool
		wantLocation string
		wantKey      string
	}{
		"provider error": {
			target: oidcStepupSessionTargetOthers, form: url.Values{"error": {"access_denied"}},
			wantLocation: "/settings", wantKey: settingsOIDCUnavailableErrorSpec().Key,
		},
		"stale re-authentication": {
			target: oidcStepupSessionTargetOthers, reauthErr: services.ErrOIDCReauthStale, form: url.Values{"code": {"callback-code"}},
			wantLocation: "/settings", wantKey: settingsOIDCReauthStaleErrorSpec().Key,
		},
		"unknown device": {
			target: strings.Repeat("0", 64), form: url.Values{"code": {"callback-code"}},
			wantLocation: "/settings", wantKey: notFoundErrorSpec().Key,
		},
		"signed out meanwhile": {
			target: oidcStepupSessionTargetOthers, form: url.Values{"code": {"callback-code"}}, signedOut: true,
			wantLocation: "/login", wantKey: settingsSessionChangedErrorSpec().Key,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := newOIDCStepupFixture(t, "sessions-stepup-refusals@example.com")
			fixture.oidcStub.reauthErr = c.reauthErr
			other := issueAuthCookieForUserNamed(t, fixture.user, secureWireName(t, authCookieName))
			start := startSessionRevokeStepup(t, fixture, c.target)
			stepupCookie := readStepupCookie(t, start)
			c.form.Set("state", extractStepupCallbackState(t, fixture))
			versionBefore := storedAuthSessionVersion(t, fixture.database, fixture.user.ID)
			fired := &atomic.Bool{}
			if c.signedOut {
				fired = signOutBeforeVersionBump(t, fixture.database, fixture.user.ID)
			}

			request := httptest.NewRequest(http.MethodPost, "/auth/oidc/callback", strings.NewReader(c.form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, stepupCookie))
			response := mustAppResponse(t, fixture.app, request)

			if fired.Load() != c.signedOut {
				t.Fatalf("anchor: simulated sign-out fired = %t, want %t", fired.Load(), c.signedOut)
			}
			if location := response.Header.Get("Location"); response.StatusCode != http.StatusSeeOther || location != c.wantLocation {
				t.Fatalf("callback = %d to %q, want 303 to %s", response.StatusCode, location, c.wantLocation)
			}
			flash := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
			if flash == nil || flash.Value == "" {
				t.Fatal("the refusal carries no flash notice")
			}
			payload := decodeFlashCookieForTest(t, flash.Value)
			if got := payload.SettingsError + payload.AuthError; got != c.wantKey || payload.SettingsSuccess != "" {
				t.Fatalf("flash = %+v, want only %q", payload, c.wantKey)
			}
			if after := storedAuthSessionVersion(t, fixture.database, fixture.user.ID); after != versionBefore {
				t.Fatalf("a refused step-up moved the version from %d to %d", versionBefore, after)
			}
			if got := stepupFixtureDashboardStatus(t, fixture, other); got != http.StatusOK {
				t.Fatalf("other device after a refused step-up = %d, want 200", got)
			}
		})
	}
}

// A storage fault while a device is ended through the step-up is the server's.
func TestSessionRevokeStepupCallbackFlashesAStorageFaultOnTheWrite(t *testing.T) {
	fixture := newOIDCStepupFixture(t, "sessions-stepup-write-fault@example.com")
	fixture.oidcStub.reauthErr = nil
	start := startSessionRevokeStepup(t, fixture, oidcStepupSessionTargetOthers)
	stepupCookie := readStepupCookie(t, start)
	state := extractStepupCallbackState(t, fixture)
	injected := errors.New("injected version bump failure")
	const name = "test:fail-version-bump"
	if err := fixture.database.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if updates, ok := tx.Statement.Dest.(map[string]any); ok && updates["auth_session_version"] != nil {
			_ = tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fixture.database.Callback().Update().Remove(name) })

	assertStepupCallbackFaultFlash(t, postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code"))
}
