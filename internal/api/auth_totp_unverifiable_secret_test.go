package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

// TestLoginRefusesUnverifiableTOTPWithoutMustChangePassword pins WEB-621 at
// the API: an account enrolled in TOTP whose stored secret does not decrypt
// under the active SECRET_KEY (a rotation), with no operator-set
// must_change_password, is refused after a correct password. It gets no
// session, no 2FA-pending cookie for a challenge no code could satisfy, and no
// reset cookie: a forced reset on the password alone would issue a session on
// one factor. The refusal names the cause so the owner knows the way back.
func TestLoginRefusesUnverifiableTOTPWithoutMustChangePassword(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "totp-unverifiable-login@example.com", "StrongPass1", true)
	setupTOTPForUser(t, database, user.ID, []byte(testAppSecretKey))
	corruptTOTPSecretForTest(t, database, user.ID)

	var beforeLogin models.User
	if err := database.First(&beforeLogin, user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if !beforeLogin.TOTPEnabled || beforeLogin.MustChangePassword {
		t.Fatalf("fixture invariant broken: TOTPEnabled=%v MustChangePassword=%v", beforeLogin.TOTPEnabled, beforeLogin.MustChangePassword)
	}

	form := url.Values{
		"email":    {user.Email},
		"password": {"StrongPass1"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := app.Test(req, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("POST /api/v1/sessions: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if got := readAPIError(t, resp.Body); got != authSecondFactorUnavailableErrorSpec().Key {
		t.Fatalf("error = %q, want %q", got, authSecondFactorUnavailableErrorSpec().Key)
	}
	for _, name := range []string{authCookieName, totpPendingCookieName, resetPasswordCookieName} {
		if c := responseCookie(resp.Cookies(), name); c != nil && strings.TrimSpace(c.Value) != "" {
			t.Fatalf("did not expect a %s cookie when the second factor cannot be checked", name)
		}
	}
}

// corruptTOTPSecretForTest simulates a SECRET_KEY rotation: the stored
// ciphertext is replaced by one sealed under a key this instance does not
// hold, and totp_enabled is left on.
func corruptTOTPSecretForTest(t *testing.T, database *gorm.DB, userID uint) {
	t.Helper()
	rotated, err := security.EncryptField("does-not-matter", []byte("a-completely-different-secret-k"), []byte("irrelevant-aad"))
	if err != nil {
		t.Fatalf("EncryptField: %v", err)
	}
	if err := database.Model(&models.User{}).Where("id = ?", userID).Update("totp_secret", rotated).Error; err != nil {
		t.Fatalf("corrupt totp_secret: %v", err)
	}
}

// TestOIDCCallbackRefusesAnUnverifiableSecondFactor pins the handler half of
// WEB-621 on the OIDC path: the service's refusal reaches /login with its own
// flash key and no cookie that would continue the sign-in.
func TestOIDCCallbackRefusesAnUnverifiableSecondFactor(t *testing.T) {
	t.Parallel()

	stub := newStubOIDCWorkflowService(true)
	stub.authURL = "https://id.example.com/authorize"
	stub.authErr = services.ErrAuthSecondFactorUnavailable
	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{cookieSecure: true, oidcService: stub})

	startResponse := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
	stateCookie := responseCookie(startResponse.Cookies(), secureWireName(t, oidcStateCookieName))
	if stateCookie == nil {
		t.Fatal("expected OIDC state cookie from start flow")
	}
	callbackRequest := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(url.Values{
		"state": {stub.lastStartState},
		"code":  {"provider-code"},
	}.Encode()))
	callbackRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	callbackRequest.Header.Set("Cookie", withOIDCBinder(t, startResponse, stateCookie.String()))

	callbackResponse := mustAppResponse(t, app, callbackRequest)
	assertStatusCode(t, callbackResponse, fiber.StatusSeeOther)
	if location := callbackResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected redirect to /login, got %q", location)
	}
	for _, name := range []string{secureWireName(t, resetPasswordCookieName), secureWireName(t, authCookieName), secureWireName(t, totpPendingCookieName)} {
		if c := responseCookie(callbackResponse.Cookies(), name); c != nil && strings.TrimSpace(c.Value) != "" {
			t.Fatalf("did not expect a %s cookie when the second factor cannot be checked", name)
		}
	}
	flash := responseCookie(callbackResponse.Cookies(), secureWireName(t, exemptFlashCookieName))
	if flash == nil {
		t.Fatal("expected a flash cookie carrying the refusal")
	}
	if got, want := decodeExemptFlashCookieForTest(t, flash.Value).AuthError, authSecondFactorUnavailableErrorSpec().Key; got != want {
		t.Fatalf("expected the /login flash %q, got %q", want, got)
	}
}

// TestOIDCCallbackRoutesRequiresPasswordResetToResetEvenWithoutMustChangePassword
// isolates the handler's own consumption of OIDCLoginResult from
// OIDCLoginService.Authenticate's computation of it. The stub result below
// carries RequiresPasswordReset=true with User.MustChangePassword=false, so
// this proves CompleteOIDCLogin branches on the derived field, not on the raw
// routing flag it used to read directly.
func TestOIDCCallbackRoutesRequiresPasswordResetToResetEvenWithoutMustChangePassword(t *testing.T) {
	t.Parallel()

	stub := newStubOIDCWorkflowService(true)
	stub.authURL = "https://id.example.com/authorize"
	stub.result = services.OIDCLoginResult{
		User: models.User{
			ID:                 51,
			Role:               models.RoleOwner,
			AuthSessionVersion: 1,
			PasswordHash:       "$2a$10$0123456789abcdef01234uVwxyzABCD0123456789abcdef01234",
			TOTPEnabled:        true,
			MustChangePassword: false,
		},
		RequiresPasswordReset: true,
	}
	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
		cookieSecure: true,
		oidcService:  stub,
	})

	startResponse := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
	stateCookie := responseCookie(startResponse.Cookies(), secureWireName(t, oidcStateCookieName))
	if stateCookie == nil {
		t.Fatal("expected OIDC state cookie from start flow")
	}

	callbackRequest := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(url.Values{
		"state": {stub.lastStartState},
		"code":  {"provider-code"},
	}.Encode()))
	callbackRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	callbackRequest.Header.Set("Cookie", withOIDCBinder(t, startResponse, stateCookie.String()))

	callbackResponse := mustAppResponse(t, app, callbackRequest)
	assertStatusCode(t, callbackResponse, fiber.StatusSeeOther)
	if location := callbackResponse.Header.Get("Location"); location != "/reset-password" {
		t.Fatalf("expected redirect to /reset-password, got %q", location)
	}
	if c := responseCookie(callbackResponse.Cookies(), secureWireName(t, totpPendingCookieName)); c != nil && strings.TrimSpace(c.Value) != "" {
		t.Fatal("did not expect a TOTP pending cookie when RequiresPasswordReset is set")
	}
	if authCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, authCookieName)); authCookie != nil && strings.TrimSpace(authCookie.Value) != "" {
		t.Fatal("did not expect an auth cookie — RequiresPasswordReset must route to reset, not straight through")
	}
	resetCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, resetPasswordCookieName))
	if resetCookie == nil || strings.TrimSpace(resetCookie.Value) == "" {
		t.Fatal("expected a reset-password cookie")
	}
}

// TestVerifyTOTPLoginRefusesAPendingCookieForAnAccountThatBecameUnverifiable
// covers the narrow race the challenge handler itself must not fall into:
// a pending-TOTP cookie minted while the account's secret was still
// verifiable, followed by the secret becoming unverifiable (a SECRET_KEY
// rotation) before the challenge is submitted. Sent with Accept:
// application/json so the response carries the mapped spec's own status and
// key rather than the uniform 303 the HTML form path answers every 2FA
// refusal with: VerifyTOTPLogin must answer with totpSessionExpiredErrorSpec
// (401, "totp session expired") — the same shape a stale/invalid pending
// cookie gets — rather than falling through to ValidateCode, which would
// answer with totpInternalErrorSpec (500, "totp internal error") regardless
// of the code submitted: an opaque internal error instead of a signal that
// points the owner toward the next login's forced-reset escape hatch.
func TestVerifyTOTPLoginRefusesAPendingCookieForAnAccountThatBecameUnverifiable(t *testing.T) {
	app, database := newOnboardingTestAppWithCSRF(t)
	user := createOnboardingTestUser(t, database, "totp-became-unverifiable@example.com", "StrongPass1", true)
	secretKey := []byte(testHandlerSecretKey)
	rawSecret := setupTOTPForUser(t, database, user.ID, secretKey)
	pendingCookie := sealTOTPPendingCookieForTest(t, secretKey, user.ID, false)

	code, err := totp.GenerateCode(rawSecret, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}

	// Simulate a SECRET_KEY rotation happening after the pending cookie was
	// minted but before the challenge is submitted.
	rotated, err := security.EncryptField("does-not-matter", []byte("a-completely-different-secret-k"), []byte("irrelevant-aad"))
	if err != nil {
		t.Fatalf("EncryptField: %v", err)
	}
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("totp_secret", rotated).Error; err != nil {
		t.Fatalf("corrupt totp_secret: %v", err)
	}

	csrfToken, csrfCookieHeader := extractCSRFCookieAndToken(t, app)
	form := url.Values{"code": {code}, "csrf_token": {csrfToken}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/2fa-challenge", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", joinCookieHeader(pendingCookie, csrfCookieHeader))
	resp, err := app.Test(req, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("POST /api/v1/sessions/2fa-challenge: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (totpSessionExpiredErrorSpec, not an internal error or a successful login)", resp.StatusCode)
	}
	var body struct {
		Error string `json:"error"`
	}
	decodeJSONBody(t, resp.Body, &body)
	if body.Error != "totp session expired" {
		t.Fatalf("error = %q, want %q", body.Error, "totp session expired")
	}
	if authCookie := responseCookie(resp.Cookies(), authCookieName); authCookie != nil && strings.TrimSpace(authCookie.Value) != "" {
		t.Fatal("did not expect an auth cookie")
	}
}
