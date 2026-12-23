package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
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
	assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "the session this device arrived with")
	ctx.authCookie = reissuedAuthCookie(t, ok, authCookieName)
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
	assertAuthCookieOpensDashboard(t, ctx, reissuedAuthCookie(t, ok, authCookieName), "this device, on the session it was re-issued")
	assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "the session this device arrived with")
}

// reissuedAuthCookie is the auth cookie pair a response set, which must be there.
func reissuedAuthCookie(t *testing.T, response *http.Response, name string) string {
	t.Helper()
	cookie := responseCookie(response.Cookies(), name)
	if cookie == nil || cookie.Value == "" {
		t.Fatal("the response re-issued no session for this device")
	}
	return cookie.Name + "=" + cookie.Value
}

// ASVS V7.5.2 (WEB-647): a cookie issued before the registry existed has no row
// until it is next used, so signing the others out must not rely on rows.
// Control: the same cookie still opens the page before the sign-out, once its
// row is gone, which is exactly the state such a cookie is in.
func TestSettingsSignOutAllOtherDevicesEndsASessionTheRegistryNeverSaw(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-unseen@example.com")
	forget := func(cookie string) {
		t.Helper()
		var rows []models.AuthSession
		if err := ctx.database.Where("user_id = ?", ctx.user.ID).Order("created_at DESC, last_seen_at DESC").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) < 2 {
			t.Fatalf("%d registry rows, want this device's and %s's", len(rows), cookie[:12])
		}
		_, others := settingsPageSessionHashes(t, ctx, ctx.authCookie)
		if err := ctx.database.Where("sid_hash IN ?", others).Delete(&models.AuthSession{}).Error; err != nil {
			t.Fatal(err)
		}
	}
	unseen := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	forget(unseen)
	assertAuthCookieOpensDashboard(t, ctx, unseen, "a pre-registry cookie before the sign-out")
	forget(unseen)

	response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("sign-out-others = %d, want 200", response.StatusCode)
	}
	assertAuthCookieIsRevoked(t, ctx, unseen, "a pre-registry cookie after the sign-out")
	assertAuthCookieOpensDashboard(t, ctx, reissuedAuthCookie(t, response, authCookieName), "this device")
}

// The devices block names every hook the page's forms are addressed by, for a
// password account and for one that confirms at its provider.
func TestSettingsSignedInDevicesFormsPerAccountKind(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-forms@example.com")
	_ = loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	body, _ := settingsPageSessionHashes(t, ctx, ctx.authCookie)

	fixture := newOIDCStepupFixture(t, "sessions-forms-oidc@example.com")
	second := issueAuthCookieForUserNamed(t, fixture.user, secureWireName(t, authCookieName))
	if got := stepupFixtureDashboardStatus(t, fixture, second); got != http.StatusOK {
		t.Fatalf("second device = %d, want 200", got)
	}
	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Cookie", fixture.authCookie)
	stepupBody := mustReadBodyString(t, mustAppResponse(t, fixture.app, request).Body)

	for _, want := range []struct {
		page, hook string
		count      int
	}{
		{body, "data-settings-sessions>", 1},
		{body, "data-settings-session>", 2},
		{body, "data-settings-session-current>", 1},
		{body, "data-settings-session-signout>", 1},
		{body, "data-settings-sessions-signout-others>", 1},
		{body, "data-settings-session-stepup>", 0},
		{stepupBody, "data-settings-session-stepup>", 1},
		{stepupBody, "data-settings-sessions-stepup-others>", 1},
		{stepupBody, "data-settings-session-signout>", 0},
	} {
		if got := strings.Count(want.page, want.hook); got != want.count {
			t.Errorf("%s rendered %d times, want %d", want.hook, got, want.count)
		}
	}
}

// A storage fault is the server's, not the owner's input: 500, and nothing is
// ended. The write is failed at the database so the request takes the real path.
func TestSettingsSignOutAnswersAStorageFaultAsAServerFailure(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-fault@example.com")
	other := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	_, hashes := settingsPageSessionHashes(t, ctx, ctx.authCookie)
	if len(hashes) != 1 {
		t.Fatalf("%d other devices, want 1", len(hashes))
	}
	for _, trigger := range []string{
		`CREATE TRIGGER fail_device_end BEFORE UPDATE OF revoked_at ON auth_sessions BEGIN SELECT RAISE(ABORT, 'injected'); END`,
		`CREATE TRIGGER fail_version_bump BEFORE UPDATE OF auth_session_version ON users BEGIN SELECT RAISE(ABORT, 'injected'); END`,
	} {
		if err := ctx.database.Exec(trigger).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/api/v1/users/current/sessions/" + hashes[0], "/api/v1/users/current/sessions"} {
		response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, path, url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
		if body := mustReadBodyString(t, response.Body); response.StatusCode != http.StatusInternalServerError || !strings.Contains(body, settingsSessionFaultErrorSpec().Key) {
			t.Errorf("DELETE %s under a storage fault = %d %q, want 500 %s", path, response.StatusCode, body, settingsSessionFaultErrorSpec().Key)
		}
	}
	assertAuthCookieOpensDashboard(t, ctx, other, "other device after the failed sign-outs")
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "this device after the failed sign-outs")
}

// A sign-out of the others that committed and could not re-issue this device's
// session says so: every device is signed out, this one included.
// A script's fetch (Accept */*) keeps the mapped envelope like a JSON client: a
// 303 to /login would be followed and read as success.
func TestSettingsSignOutAllOtherDevicesReissueFailureAnswersSignedOut(t *testing.T) {
	for name, accept := range map[string]string{"json": "application/json", "fetch": "*/*"} {
		t.Run(name, func(t *testing.T) {
			var armed atomic.Bool
			ctx := newSettingsSecurityTestContextWithOptions(t, "sessions-reissue-fault@example.com", onboardingTestAppOptions{enableCSRF: true, sessionIssuanceFault: func() error {
				if armed.Load() {
					return errors.New("injected session issuance fault")
				}
				return nil
			}})
			armed.Store(true)
			response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": accept})
			spec := settingsDevicesSignedOutSignInAgainErrorSpec()
			if body := mustReadBodyString(t, response.Body); response.StatusCode != spec.Status || !strings.Contains(body, spec.Key) {
				t.Fatalf("sign-out-others with a failed re-issue = %d %q, want %d %s", response.StatusCode, body, spec.Status, spec.Key)
			}
			assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "this device")
		})
	}
}

// seedOtherDevice registers a second live session of user and returns its
// registry hash.
func seedOtherDevice(t *testing.T, database *gorm.DB, user models.User) string {
	t.Helper()
	now := time.Now()
	row := services.IssuedAuthSession(user.ID, "seeded-other-device", user.AuthSessionVersion, now, time.Hour)
	if err := database.Create(&row).Error; err != nil {
		t.Fatalf("seed another device: %v", err)
	}
	return row.SIDHash
}

// The stale-tab hazard (WEB-400) on both password-confirmed sign-outs: a page
// rendered for another account, or a browser submit with no binding, ends
// nothing. Positive control: the account's own binding ends the device.
func TestDeviceSignOutRefusesAPageFromAnotherAccount(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-binding@example.com")
	other := createOnboardingTestUser(t, ctx.database, "sessions-binding-other@example.com", "StrongPass1", true)
	otherBinding := renderedDayFormAccount(t, ctx.app, loginAndExtractAuthCookieWithCSRF(t, ctx.app, other.Email, "StrongPass1"), "/settings")
	ownBinding := renderedDayFormAccount(t, ctx.app, ctx.authCookie, "/settings")
	second := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	_, hashes := settingsPageSessionHashes(t, ctx, ctx.authCookie)
	if len(hashes) != 1 {
		t.Fatalf("%d other devices, want 1", len(hashes))
	}
	submit := func(path, binding string) *http.Response {
		t.Helper()
		form := url.Values{"password": {"StrongPass1"}}
		// The helper binds the request to the fixture's account in the header;
		// this one stands for what the page itself sent.
		return settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, path, form, map[string]string{"Accept": "text/html", dayFormAccountHeader: binding})
	}

	one, others := "/api/v1/users/current/sessions/"+hashes[0], "/api/v1/users/current/sessions"
	for _, path := range []string{one, others} {
		for label, binding := range map[string]string{"another account's binding": otherBinding, "no binding": ""} {
			assertSettingsAccountChangedRefusal(t, path+" with "+label, submit(path, binding))
		}
	}
	assertAuthCookieOpensDashboard(t, ctx, second, "second device after the refused sign-outs")

	accepted := submit(one, ownBinding)
	if accepted.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-out with the account's own binding = %d, want 303", accepted.StatusCode)
	}
	assertAuthCookieIsRevoked(t, ctx, second, "second device")
	ctx.authCookie = reissuedAuthCookie(t, accepted, authCookieName)
	if response := submit(others, ownBinding); response.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-out of the others with the account's own binding = %d, want 303", response.StatusCode)
	}
	assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "the replaced session")
}

func TestSessionRevokeStepupStartRefusesAPageFromAnotherAccount(t *testing.T) {
	t.Parallel()
	fixture := newOIDCStepupFixture(t, "sessions-stepup-binding@example.com")
	other := createOnboardingTestUser(t, fixture.database, "sessions-stepup-binding-other@example.com", "StrongPass1", true)
	otherBinding := renderedDayFormAccount(t, fixture.app, issueAuthCookieForUserNamed(t, other, secureWireName(t, authCookieName)), "/settings")
	ownBinding := renderedDayFormAccount(t, fixture.app, fixture.authCookie, "/settings")

	start := func(binding string) (*http.Response, bool) {
		t.Helper()
		csrfCookie, csrfToken := fixture.settingsCSRF(t)
		form := url.Values{"csrf_token": {csrfToken}, "target": {oidcStepupSessionTargetOthers}}
		if binding != "" {
			form.Set(dayFormAccountField, binding)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/sessions/step-up", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Accept", "text/html")
		request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
		response := mustAppResponse(t, fixture.app, request)
		cookie := responseCookie(response.Cookies(), secureWireName(t, oidcStepupCookieName))
		return response, cookie != nil && cookie.Value != ""
	}
	for label, binding := range map[string]string{"another account's binding": otherBinding, "no binding": ""} {
		response, armed := start(binding)
		assertSettingsAccountChangedRefusal(t, "session step-up with "+label, response)
		if armed {
			t.Fatalf("a start refused for %s armed the step-up cookie", label)
		}
	}
	if response, armed := start(ownBinding); response.StatusCode != http.StatusOK || !armed {
		t.Fatalf("the account's own binding must arm the step-up, got %d armed=%t", response.StatusCode, armed)
	}
}

// ASVS V7.5.2 (WEB-647): the step-up that ends every other device re-issues this
// one's session, and one whose device was ended at the provider ends nothing.
func TestSettingsSignOutOfTheOtherDevicesByStepup(t *testing.T) {
	t.Parallel()
	for name, endedMeanwhile := range map[string]bool{"live device": false, "device ended while at the provider": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := newOIDCStepupFixture(t, "sessions-oidc-others-"+strconv.FormatBool(endedMeanwhile)+"@example.com")
			fixture.oidcStub.reauthErr = nil
			second := issueAuthCookieForUserNamed(t, fixture.user, secureWireName(t, authCookieName))
			start := startSessionRevokeStepup(t, fixture, oidcStepupSessionTargetOthers)
			if start.StatusCode != http.StatusOK {
				t.Fatalf("step-up start = %d, want 200", start.StatusCode)
			}
			stepupCookie := readStepupCookie(t, start)
			state := extractStepupCallbackState(t, fixture)
			if endedMeanwhile {
				if err := fixture.database.Model(&models.AuthSession{}).Where("user_id = ?", fixture.user.ID).Update("revoked_at", time.Now().UTC()).Error; err != nil {
					t.Fatal(err)
				}
			}
			versionBefore := storedAuthSessionVersion(t, fixture.database, fixture.user.ID)
			callback := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
			versionAfter := storedAuthSessionVersion(t, fixture.database, fixture.user.ID)

			if endedMeanwhile {
				if versionAfter != versionBefore {
					t.Fatalf("an ended device moved the session version from %d to %d", versionBefore, versionAfter)
				}
				return
			}
			if versionAfter != versionBefore+1 {
				t.Fatalf("session version %d after the step-up, want %d", versionAfter, versionBefore+1)
			}
			if got := stepupFixtureDashboardStatus(t, fixture, second); got != http.StatusSeeOther {
				t.Fatalf("second device = %d, want 303 to /login", got)
			}
			if got := stepupFixtureDashboardStatus(t, fixture, reissuedAuthCookie(t, callback, secureWireName(t, authCookieName))); got != http.StatusOK {
				t.Fatalf("this device on its re-issued session = %d, want 200", got)
			}
		})
	}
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
	// ASVS V7.2.4: the provider's proof replaces this device's session as the
	// password does.
	if got := stepupFixtureDashboardStatus(t, fixture, reissuedAuthCookie(t, callback, secureWireName(t, authCookieName))); got != http.StatusOK {
		t.Fatalf("this device after the step-up = %d, want 200", got)
	}
	if got := stepupFixtureDashboardStatus(t, fixture, fixture.authCookie); got != http.StatusSeeOther {
		t.Fatalf("the session this device arrived with = %d, want 303 to /login", got)
	}
}

// ASVS V7.5.2: a step-up one owner started ends nothing when it comes back under
// another owner's session, neither that owner's devices nor the starter's. The
// provider check behind the account check is told to pass, so only the account
// check can refuse.
func TestASVS_V7_5_2_ADeviceStepupRefusesAnotherOwnersSession(t *testing.T) {
	t.Parallel()
	for name, others := range map[string]bool{"one device": false, "every other device": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := newOIDCStepupFixture(t, "sessions-stepup-starter@example.com")
			fixture.oidcStub.reauthErr = nil
			second := models.User{
				Email: "sessions-stepup-second@example.com", Role: models.RoleOwner, OnboardingCompleted: true,
				AuthSessionVersion: 1, CycleLength: 28, PeriodLength: 5, CreatedAt: time.Now().UTC(),
			}
			if err := fixture.database.Create(&second).Error; err != nil {
				t.Fatalf("create the second owner: %v", err)
			}
			cookieName := secureWireName(t, authCookieName)
			foreign := *fixture
			foreign.authCookie = issueAuthCookieForUserNamed(t, second, cookieName)
			devices := map[string]string{
				"the starter's own":    fixture.authCookie,
				"the starter's second": issueAuthCookieForUserNamed(t, fixture.user, cookieName),
				"the other owner's":    foreign.authCookie,
				"the other's second":   issueAuthCookieForUserNamed(t, second, cookieName),
			}
			assertAllOpen := func(when string) {
				t.Helper()
				for device, cookie := range devices {
					if got := stepupFixtureDashboardStatus(t, fixture, cookie); got != http.StatusOK {
						t.Errorf("%s: %s device = %d, want 200", when, device, got)
					}
				}
			}
			assertAllOpen("before")

			target := oidcStepupSessionTargetOthers
			if !others {
				// The other owner's second device: the one its own session could end.
				hashes := settingsPageSessionHashesFor(t, &foreign, foreign.authCookie)
				if len(hashes) != 1 {
					t.Fatalf("settings lists %d other devices, want 1", len(hashes))
				}
				target = hashes[0]
			}
			start := startSessionRevokeStepup(t, fixture, target)
			callback := postOIDCStepupCallback(t, &foreign, readStepupCookie(t, start), extractStepupCallbackState(t, fixture), "callback-code")
			assertAllOpen("after")

			flash := responseCookie(callback.Cookies(), secureWireName(t, flashCookieName))
			if flash == nil {
				t.Fatalf("the callback answered %d with no flash cookie", callback.StatusCode)
			}
			if got, want := decodeFlashCookieForTest(t, flash.Value).SettingsError, settingsOIDCReauthMismatchErrorSpec().Key; got != want {
				t.Fatalf("refusal = %q, want %q", got, want)
			}
		})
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
// refused, while the cookie the sign-in issued works. The same holds for a prior
// cookie the registry has no row for yet: it is not registered live afterwards.
func TestSignInEndsTheSessionTheBrowserAlreadyHeld(t *testing.T) {
	t.Run("registered", func(t *testing.T) { assertSignInEndsThePriorSession(t, false) })
	t.Run("never seen by the registry", func(t *testing.T) { assertSignInEndsThePriorSession(t, true) })
}

func assertSignInEndsThePriorSession(t *testing.T, unseen bool) {
	t.Helper()
	ctx := newSettingsSecurityTestContext(t, "sessions-replay@example.com")
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "prior session before the new sign-in")
	if unseen {
		if err := ctx.database.Where("user_id = ?", ctx.user.ID).Delete(&models.AuthSession{}).Error; err != nil {
			t.Fatal(err)
		}
	}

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
