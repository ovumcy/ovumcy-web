package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/net/html"
)

// The SSO local-password form asks for the code only when 2FA is on.
func TestLocalPasswordSetupFormAsksForTheSecondFactorOnlyWithTwoFactorOn(t *testing.T) {
	t.Parallel()
	fixture := newOIDCStepupFixture(t, "stepup-2fa-form@example.com")
	fieldCount := func() int {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/settings", nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", fixture.authCookie)
		response := mustAppResponse(t, fixture.app, request)
		defer func() { _ = response.Body.Close() }()
		root := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
		forms := htmlFindElements(root, func(node *html.Node) bool {
			return node.Type == html.ElementNode && htmlHasAttr(node, "data-settings-local-password-form")
		})
		if len(forms) != 1 {
			t.Fatalf("local-password forms = %d, want 1", len(forms))
		}
		return len(htmlFindElements(forms[0], func(node *html.Node) bool {
			return node.Type == html.ElementNode && htmlHasAttr(node, "data-settings-local-password-second-factor") && htmlAttr(node, "name") == "code"
		}))
	}
	if got := fieldCount(); got != 0 {
		t.Fatalf("2FA off: second-factor fields = %d, want 0", got)
	}
	if err := getTOTPServiceForTest(fixture.database).EnableTOTP(context.Background(), fixture.user.ID, fixture.user.AuthSessionVersion, stepupSecondFactorSecret, verifiedEnrollmentStepForTest(t, stepupSecondFactorSecret)); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	fixture.reissueSession(t)
	if got := fieldCount(); got != 1 {
		t.Fatalf("2FA on: second-factor fields = %d, want 1", got)
	}
}

// WEB-626: an account with 2FA on and no local password (the state a backup
// restore can leave) enrolling a local password through the SSO step-up must
// present the second factor too. The enrollment mints a recovery code, and a
// recovery code turns 2FA off, so the provider sign-in alone would strip it.

const stepupSecondFactorSecret = "JBSWY3DPEHPK3PXP"

// newTwoFactorStepupFixture is the SSO-only owner of newOIDCStepupFixture with
// a recovery code and 2FA on, signed in at the version enabling 2FA left.
func newTwoFactorStepupFixture(t *testing.T, email string) (*oidcStepupFixture, string) {
	t.Helper()
	fixture := newOIDCStepupFixture(t, email)
	recoveryCode := mustSetRecoveryCodeForUser(t, fixture.database, fixture.user.ID)
	if err := getTOTPServiceForTest(fixture.database).EnableTOTP(context.Background(), fixture.user.ID, fixture.user.AuthSessionVersion, stepupSecondFactorSecret, verifiedEnrollmentStepForTest(t, stepupSecondFactorSecret)); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	fixture.reissueSession(t)
	return fixture, recoveryCode
}

func (fixture *oidcStepupFixture) reload(t *testing.T) models.User {
	t.Helper()
	var user models.User
	if err := fixture.database.First(&user, fixture.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	return user
}

func (fixture *oidcStepupFixture) reissueSession(t *testing.T) {
	t.Helper()
	fixture.user = fixture.reload(t)
	fixture.authCookie = issueAuthCookieForUserNamed(t, fixture.user, secureWireName(t, authCookieName))
}

func (fixture *oidcStepupFixture) postStartWithCode(t *testing.T, code string) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{
		"new_password":     {"EvenStronger2"},
		"confirm_password": {"EvenStronger2"},
		"csrf_token":       {csrfToken},
	}
	if code != "" {
		form.Set("code", code)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/password/step-up", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	return mustAppResponse(t, fixture.app, request)
}

func assertStepupStartRefused(t *testing.T, fixture *oidcStepupFixture, response *http.Response, wantStatus int, wantKey, label string) {
	t.Helper()
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != wantStatus {
		t.Fatalf("%s: status = %d, want %d", label, response.StatusCode, wantStatus)
	}
	if got := readAPIError(t, response.Body); got != wantKey {
		t.Fatalf("%s: error key = %q, want %q", label, got, wantKey)
	}
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, oidcStepupCookieName) && c.Value != "" {
			t.Fatalf("%s: a refused start minted a step-up cookie", label)
		}
	}
	if fixture.oidcStub.lastReauthState != "" {
		t.Fatalf("%s: a refused start sent the owner to the provider", label)
	}
}

func assertNoLocalPasswordEnrolled(t *testing.T, fixture *oidcStepupFixture, label string) {
	t.Helper()
	persisted := fixture.reload(t)
	if persisted.LocalAuthEnabled || strings.TrimSpace(persisted.PasswordHash) != "" {
		t.Fatalf("%s: a local password was enrolled", label)
	}
	if !persisted.TOTPEnabled {
		t.Fatalf("%s: 2FA was turned off", label)
	}
}

// completeStepup starts with code and posts the provider callback.
func completeStepup(t *testing.T, fixture *oidcStepupFixture, code string) *http.Response {
	t.Helper()
	start := fixture.postStartWithCode(t, code)
	defer func() { _ = start.Body.Close() }()
	if start.StatusCode != http.StatusOK {
		t.Fatalf("start with a valid second factor: status = %d, want 200", start.StatusCode)
	}
	return postOIDCStepupCallback(t, fixture, readStepupCookie(t, start), extractStepupCallbackState(t, fixture), "callback-code")
}

func assertCallbackRefusedToSettings(t *testing.T, response *http.Response, label string) {
	t.Helper()
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/settings" {
		t.Fatalf("%s: got %d to %q, want a 303 refusal to /settings", label, response.StatusCode, response.Header.Get("Location"))
	}
}

func TestLocalPasswordSetupWithTwoFactorOnRequiresTheSecondFactor(t *testing.T) {
	t.Parallel()
	fixture, _ := newTwoFactorStepupFixture(t, "stepup-2fa-no-code@example.com")

	assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, ""), http.StatusUnauthorized, "totp invalid code", "no code")
	assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, "not-a-code"), http.StatusUnauthorized, "totp invalid code", "malformed code")
	wrong := invalidTOTPCodeForSkewWindow(t, stepupSecondFactorSecret)
	assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, wrong), http.StatusUnauthorized, "totp invalid code", "wrong authenticator code")
	assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, "AAAA-BBBB-CCCC"), http.StatusUnauthorized, "totp invalid code", "wrong recovery code")
	assertNoLocalPasswordEnrolled(t, fixture, "refused starts")

	// A JSON code that is not a string passes the password pair's binding and
	// fails the code's own: refused as a malformed code, uncounted.
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/password/step-up",
		strings.NewReader(`{"new_password":"EvenStronger2","confirm_password":"EvenStronger2","code":123456}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-CSRF-Token", csrfToken)
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	assertStepupStartRefused(t, fixture, mustAppResponse(t, fixture.app, request), http.StatusUnauthorized, "totp invalid code", "non-string JSON code")
}

// A current authenticator code admits the enrollment; 2FA stays on and the
// recovery code the restore left is replaced by the one the enrollment shows.
func TestLocalPasswordSetupWithTwoFactorOnAcceptsAnAuthenticatorCode(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-2fa-authenticator@example.com")

	callback := completeStepup(t, fixture, currentTOTPCode(t, stepupSecondFactorSecret))
	defer func() { _ = callback.Body.Close() }()
	if callback.StatusCode != http.StatusOK {
		t.Fatalf("callback: status = %d, want the 200 same-origin hand-off", callback.StatusCode)
	}
	persisted := fixture.reload(t)
	if !persisted.LocalAuthEnabled || !persisted.TOTPEnabled {
		t.Fatalf("expected the password enrolled with 2FA kept, local=%v totp=%v", persisted.LocalAuthEnabled, persisted.TOTPEnabled)
	}
	if bcrypt.CompareHashAndPassword([]byte(persisted.RecoveryCodeHash), []byte(services.NormalizeRecoveryCode(recoveryCode))) == nil {
		t.Fatal("the enrollment kept the old recovery code")
	}
}

// A recovery code admits the enrollment once: the enrollment's write replaces
// it, so it no longer verifies anywhere afterwards.
func TestLocalPasswordSetupWithTwoFactorOnSpendsTheRecoveryCode(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-2fa-recovery@example.com")

	callback := completeStepup(t, fixture, strings.ToLower(recoveryCode))
	defer func() { _ = callback.Body.Close() }()
	if callback.StatusCode != http.StatusOK {
		t.Fatalf("callback: status = %d, want the 200 same-origin hand-off", callback.StatusCode)
	}
	persisted := fixture.reload(t)
	if !persisted.LocalAuthEnabled {
		t.Fatal("a verified recovery code did not admit the enrollment")
	}
	if bcrypt.CompareHashAndPassword([]byte(persisted.RecoveryCodeHash), []byte(services.NormalizeRecoveryCode(recoveryCode))) == nil {
		t.Fatal("the recovery code that confirmed the enrollment still verifies")
	}
}

// A recovery code that was replaced since (spent, regenerated) is refused.
func TestLocalPasswordSetupWithTwoFactorOnRefusesAReusedRecoveryCode(t *testing.T) {
	t.Parallel()
	fixture, spent := newTwoFactorStepupFixture(t, "stepup-2fa-reused@example.com")
	mustSetRecoveryCodeForUser(t, fixture.database, fixture.user.ID)

	assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, spent), http.StatusUnauthorized, "totp invalid code", "replaced recovery code")
	assertNoLocalPasswordEnrolled(t, fixture, "replaced recovery code")
}

// A recovery code verified at the start is bound to the session version it was
// checked at: a rotation of the code between the start and the provider's
// return moves the version, and the callback writes nothing.
func TestLocalPasswordSetupRefusesACallbackAfterTheRecoveryCodeRotated(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-2fa-rotated@example.com")

	start := fixture.postStartWithCode(t, recoveryCode)
	defer func() { _ = start.Body.Close() }()
	if start.StatusCode != http.StatusOK {
		t.Fatalf("start: status = %d, want 200", start.StatusCode)
	}
	stepupCookie, state := readStepupCookie(t, start), extractStepupCallbackState(t, fixture)

	_, rotatedHash, err := services.GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("generate recovery code: %v", err)
	}
	if err := fixture.database.Model(&models.User{}).Where("id = ?", fixture.user.ID).Updates(map[string]any{
		"recovery_code_hash":   rotatedHash,
		"auth_session_version": fixture.user.AuthSessionVersion + 1,
	}).Error; err != nil {
		t.Fatalf("rotate recovery code: %v", err)
	}
	// The device that rotated it holds a session at the new version.
	fixture.reissueSession(t)

	assertCallbackRefusedToSettings(t, postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code"), "callback after a rotation")
	assertNoLocalPasswordEnrolled(t, fixture, "callback after a rotation")
	if fixture.reload(t).RecoveryCodeHash != rotatedHash {
		t.Fatal("a refused callback replaced the rotated recovery code")
	}
}

// The state a restore boot leaves: 2FA on, local password and recovery code
// cleared. No recovery code can stand in, so only the authenticator admits the
// enrollment, and nothing does without a code.
func TestLocalPasswordSetupInThePostRestoreStateTakesOnlyTheAuthenticator(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-2fa-post-restore@example.com")
	if err := fixture.database.Model(&models.User{}).Where("id = ?", fixture.user.ID).Updates(map[string]any{
		"recovery_code_hash": "", "recovery_code_revealed_at": nil,
	}).Error; err != nil {
		t.Fatalf("clear recovery code: %v", err)
	}

	assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, ""), http.StatusUnauthorized, "totp invalid code", "post-restore, no code")
	assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, recoveryCode), http.StatusUnauthorized, "totp invalid code", "post-restore, the cleared recovery code")
	assertNoLocalPasswordEnrolled(t, fixture, "post-restore refusals")

	callback := completeStepup(t, fixture, currentTOTPCode(t, stepupSecondFactorSecret))
	defer func() { _ = callback.Body.Close() }()
	if callback.StatusCode != http.StatusOK || !fixture.reload(t).LocalAuthEnabled {
		t.Fatalf("post-restore, authenticator code: status = %d, want the enrollment committed", callback.StatusCode)
	}
}

// A step-up started while the account had no 2FA,
// with the factor appearing before the callback without the version moving
// (a restored row), verified no second factor and is refused.
func TestLocalPasswordSetupRefusesACallbackWhenTwoFactorAppearedUnverified(t *testing.T) {
	t.Parallel()
	fixture := newOIDCStepupFixture(t, "stepup-2fa-restored@example.com")
	mustSetRecoveryCodeForUser(t, fixture.database, fixture.user.ID)
	version := fixture.user.AuthSessionVersion

	start := fixture.postStartWithCode(t, "")
	defer func() { _ = start.Body.Close() }()
	if start.StatusCode != http.StatusOK {
		t.Fatalf("start without 2FA: status = %d, want 200", start.StatusCode)
	}
	stepupCookie, state := readStepupCookie(t, start), extractStepupCallbackState(t, fixture)

	if err := getTOTPServiceForTest(fixture.database).EnableTOTP(context.Background(), fixture.user.ID, version, stepupSecondFactorSecret, verifiedEnrollmentStepForTest(t, stepupSecondFactorSecret)); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	if err := fixture.database.Model(&models.User{}).Where("id = ?", fixture.user.ID).Update("auth_session_version", version).Error; err != nil {
		t.Fatalf("restore session version: %v", err)
	}

	assertCallbackRefusedToSettings(t, postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code"), "2FA without a verified second factor")
	assertNoLocalPasswordEnrolled(t, fixture, "2FA without a verified second factor")
}

// The codes draw the sign-in "totp" budget: once it is spent, a correct
// authenticator code and a correct recovery code are both refused with 429.
func TestLocalPasswordSetupSecondFactorBudgetExhaustedRefusesTheCorrectCode(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-2fa-budget@example.com")

	wrong := invalidTOTPCodeForSkewWindow(t, stepupSecondFactorSecret)
	for attempt := range services.DefaultTOTPAttemptsLimit {
		assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, wrong), http.StatusUnauthorized, "totp invalid code", "wrong code, attempt "+strconv.Itoa(attempt+1))
	}
	for _, correct := range []struct{ label, code string }{
		{label: "correct authenticator code after the budget", code: currentTOTPCode(t, stepupSecondFactorSecret)},
		{label: "correct recovery code after the budget", code: recoveryCode},
	} {
		assertStepupStartRefused(t, fixture, fixture.postStartWithCode(t, correct.code), http.StatusTooManyRequests, "totp too many attempts", correct.label)
	}
	assertNoLocalPasswordEnrolled(t, fixture, "spent budget")
}
