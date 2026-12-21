package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var settingsSessionSignOutAction = regexp.MustCompile(`/api/v1/users/current/sessions/([0-9a-f]{64})`)

func settingsPageSessionHashes(t *testing.T, ctx settingsSecurityTestContext, cookieHeader string) (string, []string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", cookieHeader)
	response, err := ctx.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("settings page: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	var hashes []string
	for _, match := range settingsSessionSignOutAction.FindAllStringSubmatch(string(body), -1) {
		hashes = append(hashes, match[1])
	}
	return string(body), hashes
}

// ASVS V7.5.2, V7.2.4, V7.1.2 (WEB-647): the settings page lists the account's
// signed-in devices, a password-confirmed sign-out ends exactly that device, a
// wrong password ends nothing, and another owner's id is a 404.
func TestSettingsSignedInDevicesListAndSignOutOneDevice(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-one@example.com")
	otherDevice := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	assertAuthCookieOpensDashboard(t, ctx, otherDevice, "other device before sign-out")

	body, hashes := settingsPageSessionHashes(t, ctx, ctx.authCookie)
	if len(hashes) != 1 {
		t.Fatalf("settings page offers %d sign-out forms, want exactly one (the other device; this device has none)", len(hashes))
	}
	if !regexp.MustCompile(`data-settings-session-current`).MatchString(body) {
		t.Fatal("the page does not mark this device")
	}

	wrong := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+hashes[0], url.Values{"password": {"not-the-password"}}, map[string]string{"Accept": "application/json"})
	_ = wrong.Body.Close()
	if wrong.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sign-out with a wrong password = %d, want 401", wrong.StatusCode)
	}
	assertAuthCookieOpensDashboard(t, ctx, otherDevice, "other device after a refused sign-out")

	foreign := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/0000000000000000000000000000000000000000000000000000000000000000", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = foreign.Body.Close()
	if foreign.StatusCode != http.StatusNotFound {
		t.Fatalf("sign-out of an unknown id = %d, want 404", foreign.StatusCode)
	}

	ok := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+hashes[0], url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = ok.Body.Close()
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("sign-out with the password = %d, want 200", ok.StatusCode)
	}
	assertAuthCookieIsRevoked(t, ctx, otherDevice, "other device after sign-out")
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "this device after signing the other out")

	again := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+hashes[0], url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = again.Body.Close()
	if again.StatusCode != http.StatusNotFound {
		t.Fatalf("second sign-out of the same device = %d, want 404", again.StatusCode)
	}
}

// ASVS V7.5.2: sign out all other devices keeps this one.
func TestSettingsSignOutAllOtherDevicesKeepsThisOne(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-others@example.com")
	second := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	third := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")

	wrong := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions", url.Values{"password": {"nope"}}, map[string]string{"Accept": "application/json"})
	_ = wrong.Body.Close()
	if wrong.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sign-out-others with a wrong password = %d, want 401", wrong.StatusCode)
	}
	assertAuthCookieOpensDashboard(t, ctx, second, "second device after a refused sign-out-others")

	ok := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = ok.Body.Close()
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("sign-out-others = %d, want 200", ok.StatusCode)
	}
	assertAuthCookieIsRevoked(t, ctx, second, "second device")
	assertAuthCookieIsRevoked(t, ctx, third, "third device")
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "this device")
}

// ASVS V7.5.2: a hash that belongs to another owner revokes nothing of theirs.
func TestSettingsSignOutRefusesAnotherOwnersSessionHash(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-mine@example.com")
	victim := createOnboardingTestUser(t, ctx.database, "sessions-victim@example.com", "StrongPass1", true)
	victimCookie := loginAndExtractAuthCookieWithCSRF(t, ctx.app, victim.Email, "StrongPass1")
	assertAuthCookieOpensDashboard(t, ctx, victimCookie, "victim before")

	var rows []models.AuthSession
	if err := ctx.database.Where("user_id = ?", victim.ID).Find(&rows).Error; err != nil || len(rows) == 0 {
		t.Fatalf("victim has no registry row (err %v): sign-in must register the session", err)
	}
	response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+rows[0].SIDHash, url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("sign-out of another owner's session = %d, want 404", response.StatusCode)
	}
	assertAuthCookieOpensDashboard(t, ctx, victimCookie, "victim after")
}

var settingsSessionStepupTarget = regexp.MustCompile(`name="target" value="([0-9a-f]{64})"`)

func stepupFixtureDashboardStatus(t *testing.T, fixture *oidcStepupFixture, cookieHeader string) int {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", cookieHeader)
	return mustAppResponse(t, fixture.app, request).StatusCode
}

func startSessionRevokeStepup(t *testing.T, fixture *oidcStepupFixture, target string) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{"csrf_token": {csrfToken}, "target": {target}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/sessions/step-up", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	return mustAppResponse(t, fixture.app, request)
}

func settingsPageSessionHashesFor(t *testing.T, fixture *oidcStepupFixture, cookieHeader string) []string {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", cookieHeader)
	response := mustAppResponse(t, fixture.app, request)
	body, _ := io.ReadAll(response.Body)
	var hashes []string
	for _, match := range settingsSessionStepupTarget.FindAllStringSubmatch(string(body), -1) {
		hashes = append(hashes, match[1])
	}
	return hashes
}

// ASVS V7.5.2 (WEB-647): an account with no local password ends a device only
// after a fresh provider step-up. The start ends nothing; the callback does.
func TestSettingsSignOutOfADeviceOnAnOIDCAccountNeedsAFreshStepup(t *testing.T) {
	t.Parallel()
	fixture := newOIDCStepupFixture(t, "sessions-oidc-one@example.com")
	fixture.oidcStub.reauthErr = nil
	secondDevice := issueAuthCookieForUserNamed(t, fixture.user, secureWireName(t, authCookieName))
	// Each cookie is seen once, which registers it (a session issued before the
	// registry existed is registered on first sight).
	if got := stepupFixtureDashboardStatus(t, fixture, fixture.authCookie); got != http.StatusOK {
		t.Fatalf("this device before = %d, want 200", got)
	}
	if got := stepupFixtureDashboardStatus(t, fixture, secondDevice); got != http.StatusOK {
		t.Fatalf("second device before = %d, want 200", got)
	}
	hashes := settingsPageSessionHashesFor(t, fixture, fixture.authCookie)
	if len(hashes) != 1 {
		t.Fatalf("settings lists %d other devices, want 1", len(hashes))
	}

	start := startSessionRevokeStepup(t, fixture, hashes[0])
	if start.StatusCode != http.StatusOK {
		t.Fatalf("step-up start = %d, want 200", start.StatusCode)
	}
	stepupCookie := readStepupCookie(t, start)
	if got := stepupFixtureDashboardStatus(t, fixture, secondDevice); got != http.StatusOK {
		t.Fatalf("starting the step-up ended the device already: %d", got)
	}

	callback := postOIDCStepupCallback(t, fixture, stepupCookie, extractStepupCallbackState(t, fixture), "callback-code")
	if callback.StatusCode != http.StatusOK && callback.StatusCode != http.StatusSeeOther {
		t.Fatalf("step-up callback = %d, want 200/303", callback.StatusCode)
	}
	if got := stepupFixtureDashboardStatus(t, fixture, secondDevice); got != http.StatusSeeOther {
		t.Fatalf("second device after the step-up = %d, want 303 to /login", got)
	}
	if got := stepupFixtureDashboardStatus(t, fixture, fixture.authCookie); got != http.StatusOK {
		t.Fatalf("this device after the step-up = %d, want 200", got)
	}
}

// ASVS V7.5.2: the step-up refuses an account that holds a local password (its
// gate stays the password) and a request that names no target.
func TestSettingsSessionRevokeStepupRefusesAPasswordAccountAndAnEmptyTarget(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-stepup-refuse@example.com")
	response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/sessions/step-up", url.Values{"target": {"others"}}, map[string]string{"Accept": "application/json"})
	if response.StatusCode < 400 || response.StatusCode >= 500 {
		t.Fatalf("step-up for a password account = %d, want a 4xx refusal", response.StatusCode)
	}

	fixture := newOIDCStepupFixture(t, "sessions-stepup-empty@example.com")
	if got := startSessionRevokeStepup(t, fixture, "  ").StatusCode; got < 400 || got >= 500 {
		t.Fatalf("step-up with no target = %d, want a 4xx refusal", got)
	}
}

// ASVS V7.2.4 (WEB-647): signing in again from a browser that still holds a
// valid session ends that session, so the old cookie replayed afterwards is
// refused, while the cookie the sign-in issued works.
func TestSignInEndsTheSessionTheBrowserAlreadyHeld(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-replay@example.com")
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "prior session before the new sign-in")

	pageResponse := mustAppResponse(t, ctx.app, httptest.NewRequest(http.MethodGet, "/login", nil))
	pageBody, _ := io.ReadAll(pageResponse.Body)
	csrfCookie := responseCookie(pageResponse.Cookies(), "ovumcy_csrf")
	if csrfCookie == nil {
		t.Fatal("login page set no csrf cookie")
	}
	form := url.Values{"email": {ctx.user.Email}, "password": {"StrongPass1"}, "csrf_token": {extractCSRFTokenFromAuthPage(t, string(pageBody))}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", joinCookieHeader(ctx.authCookie, cookiePair(csrfCookie)))
	response := mustAppResponse(t, ctx.app, request)
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in with a prior cookie = %d, want 303", response.StatusCode)
	}
	var fresh string
	for _, cookie := range response.Cookies() {
		if cookie.Name == authCookieName && cookie.Value != "" {
			fresh = cookie.Name + "=" + cookie.Value
		}
	}
	if fresh == "" {
		t.Fatal("sign-in issued no auth cookie")
	}
	assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "replayed prior cookie")
	assertAuthCookieOpensDashboard(t, ctx, fresh, "the session the sign-in issued")
}
