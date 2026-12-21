package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

// TestLogin_TOTPEnabledUser_IssuesPendingCookieAndRedirectsTo2FAChallenge
// covers the RequiresTOTP branch of the login handler: when valid credentials
// are submitted by a user with TOTP enabled, the response must redirect to
// the 2FA challenge page, set the sealed pending cookie carrying the user's
// ID and the submitted rememberMe flag, and must NOT issue an auth session
// cookie before the second factor is verified.
func TestLogin_TOTPEnabledUser_IssuesPendingCookieAndRedirectsTo2FAChallenge(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "totp-login@example.com", "StrongPass1", true)
	secretKey := []byte("test-secret-key")
	setupTOTPForUser(t, database, user.ID, secretKey)

	form := url.Values{
		"email":       {user.Email},
		"password":    {"StrongPass1"},
		"remember_me": {"1"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("POST /api/v1/sessions: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/auth/2fa" {
		t.Errorf("Location = %q, want /auth/2fa", loc)
	}

	if c := responseCookie(resp.Cookies(), authCookieName); c != nil && c.Value != "" {
		t.Error("auth cookie must not be issued before TOTP verification succeeds")
	}

	pendingCookie := responseCookie(resp.Cookies(), totpPendingCookieName)
	if pendingCookie == nil || pendingCookie.Value == "" {
		t.Fatalf("expected Set-Cookie %q with non-empty value", totpPendingCookieName)
	}

	codec, err := newSecureCookieCodec(secretKey)
	if err != nil {
		t.Fatalf("newSecureCookieCodec: %v", err)
	}
	decoded, err := codec.open(totpPendingCookieName, pendingCookie.Value)
	if err != nil {
		t.Fatalf("open pending cookie: %v", err)
	}
	var payload totpPendingCookiePayload
	if err := json.Unmarshal(decoded, &payload); err != nil {
		t.Fatalf("unmarshal pending payload: %v", err)
	}
	if payload.UserID != user.ID {
		t.Errorf("pending cookie user_id = %d, want %d", payload.UserID, user.ID)
	}
	if !payload.RememberMe {
		t.Error("pending cookie remember_me = false, want true (submitted with form)")
	}
}

// TestLogin_ForcedResetOfATOTPAccountRaisesTheSecondFactorChallenge pins the
// decision at POST /api/v1/sessions: an account carrying BOTH
// must_change_password and totp_enabled is sent to the 2FA challenge, not to
// /reset-password, and receives neither a reset cookie nor an ovumcy_auth
// cookie on the password alone. The operator's flag does not stand in for the
// second factor; the challenge mints the reset token. Read a failure here as
// "the decision was reversed", not as a stale assertion.
func TestLogin_ForcedResetOfATOTPAccountRaisesTheSecondFactorChallenge(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "forced-reset-totp@example.com", "StrongPass1", true)
	setupTOTPForUser(t, database, user.ID, []byte(testHandlerSecretKey))
	flagMustChangePasswordForTest(t, database, user.ID)

	if pending := loginToForcedResetChallenge(t, app, user.Email, "StrongPass1"); pending == "" {
		t.Fatal("expected a TOTP pending cookie")
	}
}

// TestForcedResetTOTPAccountRequiresTheSecondFactorBeforeAnySession drives the
// local forced reset of a TOTP account end to end — login, challenge, redeem —
// and pins that no reset token and no session exist until the second factor
// (an authenticator code or the recovery code) has passed. It replaces the test
// that pinned the withdrawn exception, which redeemed this same account to a
// live session on the password alone. A recovery code spent at the challenge is
// re-issued by the reset; an authenticator answer keeps the stored code.
func TestForcedResetTOTPAccountRequiresTheSecondFactorBeforeAnySession(t *testing.T) {
	for _, useRecoveryCode := range []bool{false, true} {
		name := "authenticator code"
		if useRecoveryCode {
			name = "recovery code"
		}
		t.Run(name, func(t *testing.T) {
			app, database := newOnboardingTestApp(t)
			user := createOnboardingTestUser(t, database, "forced-reset-totp-e2e@example.com", "StrongPass1", true)
			rawSecret := setupTOTPForUser(t, database, user.ID, []byte(testHandlerSecretKey))
			recoveryCode := mustSetRecoveryCodeForUser(t, database, user.ID)
			flagMustChangePasswordForTest(t, database, user.ID)
			priorHash := reloadUserForTest(t, database, user.ID).RecoveryCodeHash

			pending := loginToForcedResetChallenge(t, app, user.Email, "StrongPass1")

			refused := submitTOTPChallengeForTest(t, app, pending, "000000")
			assertStatusCode(t, refused, http.StatusUnauthorized)
			assertNoResetOrAuthCookie(t, refused)
			_ = refused.Body.Close()

			code := recoveryCode
			if !useRecoveryCode {
				generated, err := totp.GenerateCode(rawSecret, time.Now())
				if err != nil {
					t.Fatalf("GenerateCode: %v", err)
				}
				code = generated
			}
			passed := submitTOTPChallengeForTest(t, app, pending, code)
			defer func() { _ = passed.Body.Close() }()
			assertStatusCode(t, passed, http.StatusForbidden)
			if c := responseCookie(passed.Cookies(), authCookieName); c != nil && strings.TrimSpace(c.Value) != "" {
				t.Fatal("the challenge must mint the reset token, never a session")
			}
			resetCookie := responseCookieValue(passed.Cookies(), resetPasswordCookieName)
			if resetCookie == "" {
				t.Fatal("expected the passed challenge to mint the reset cookie")
			}

			redeem := redeemResetCookie(t, app, resetPasswordCookieName, resetCookie, "EvenStronger2")
			defer func() { _ = redeem.Body.Close() }()
			assertStatusCode(t, redeem, http.StatusOK)
			authCookie := responseCookieValue(redeem.Cookies(), authCookieName)
			if authCookie == "" {
				t.Fatal("expected the redeem to mint an auth session cookie")
			}
			currentReq := httptest.NewRequest(http.MethodGet, "/api/v1/users/current", nil)
			currentReq.Header.Set("Cookie", authCookieName+"="+authCookie)
			current := mustAppResponse(t, app, currentReq)
			defer func() { _ = current.Body.Close() }()
			assertStatusCode(t, current, http.StatusOK)

			stored := reloadUserForTest(t, database, user.ID)
			if !stored.TOTPEnabled || stored.MustChangePassword {
				t.Fatalf("totp=%v must_change=%v, want two-factor kept and the flag cleared", stored.TOTPEnabled, stored.MustChangePassword)
			}
			reveal := responseCookie(redeem.Cookies(), recoveryCodeCookieName)
			revealed := reveal != nil && strings.TrimSpace(reveal.Value) != ""
			if useRecoveryCode {
				if !revealed || stored.RecoveryCodeHash == "" || stored.RecoveryCodeHash == priorHash {
					t.Fatal("a recovery code spent at the challenge must be re-issued by the reset")
				}
				return
			}
			if revealed || stored.RecoveryCodeHash != priorHash {
				t.Fatal("an authenticator-answered reset must keep the stored recovery code and reveal none")
			}
		})
	}
}

// TestForcedResetTokenWithoutASecondFactorIsRefusedForATOTPAccount pins the
// cross-version rule: a forced reset token that carries no proven second factor
// — what v2.5.0 minted on the password alone (local) or on the provider
// exchange alone (OIDC), still inside its 10-minute TTL after an upgrade that
// keeps the session epoch — redeems to nothing for an account with TOTP on, and
// writes nothing. The same token for an account without TOTP still redeems.
func TestForcedResetTokenWithoutASecondFactorIsRefusedForATOTPAccount(t *testing.T) {
	for _, purpose := range []string{services.PasswordResetTokenPurposeForcedLocal, services.PasswordResetTokenPurposeForcedOIDC} {
		t.Run(purpose, func(t *testing.T) {
			ctx, _ := forcedResetTwoFactorContext(t, "forced-reset-legacy-"+purpose+"@example.com", true)
			before := reloadUserForTest(t, ctx.database, ctx.user.ID)

			response := redeemForcedResetWithCSRF(t, ctx, sealForcedResetCookie(t, ctx, purpose, ""), "EvenStronger2", false)
			defer func() { _ = response.Body.Close() }()
			assertStatusCode(t, response, http.StatusBadRequest)
			assertNoResetOrAuthCookie(t, response)

			after := reloadUserForTest(t, ctx.database, ctx.user.ID)
			if after.PasswordHash != before.PasswordHash || after.AuthSessionVersion != before.AuthSessionVersion || !after.MustChangePassword {
				t.Fatal("a refused redeem must write nothing")
			}
		})
	}

	t.Run("an account without two-factor still redeems", func(t *testing.T) {
		ctx, _ := forcedResetTwoFactorContext(t, "forced-reset-legacy-no-2fa@example.com", false)
		response := redeemForcedResetWithCSRF(t, ctx, sealForcedResetCookie(t, ctx, services.PasswordResetTokenPurposeForcedLocal, ""), "EvenStronger2", false)
		defer func() { _ = response.Body.Close() }()
		assertStatusCode(t, response, http.StatusOK)
	})
}

func flagMustChangePasswordForTest(t *testing.T, database *gorm.DB, userID uint) {
	t.Helper()
	if err := database.Model(&models.User{}).Where("id = ?", userID).Update("must_change_password", true).Error; err != nil {
		t.Fatalf("mark user must_change_password: %v", err)
	}
}

func reloadUserForTest(t *testing.T, database *gorm.DB, userID uint) models.User {
	t.Helper()
	var stored models.User
	if err := database.First(&stored, userID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	return stored
}

// loginToForcedResetChallenge signs in with the password alone, asserts the
// forced reset of a TOTP account lands on the challenge carrying nothing but
// the pending cookie, and returns that cookie.
func loginToForcedResetChallenge(t *testing.T, app *fiber.App, email string, password string) string {
	t.Helper()
	form := url.Values{"email": {email}, "password": {password}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := mustAppResponse(t, app, req)
	defer func() { _ = resp.Body.Close() }()
	assertStatusCode(t, resp, http.StatusSeeOther)
	if loc := resp.Header.Get("Location"); loc != "/auth/2fa" {
		t.Fatalf("login Location = %q, want /auth/2fa (the second factor comes before the forced reset)", loc)
	}
	assertNoResetOrAuthCookie(t, resp)
	return responseCookieValue(resp.Cookies(), totpPendingCookieName)
}

func submitTOTPChallengeForTest(t *testing.T, app *fiber.App, pending string, code string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/2fa-challenge", strings.NewReader(url.Values{"code": {code}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", totpPendingCookieName+"="+pending)
	return mustAppResponse(t, app, req)
}

func assertNoResetOrAuthCookie(t *testing.T, resp *http.Response) {
	t.Helper()
	for _, name := range []string{resetPasswordCookieName, authCookieName} {
		if c := responseCookie(resp.Cookies(), name); c != nil && strings.TrimSpace(c.Value) != "" {
			t.Fatalf("did not expect a %s cookie", name)
		}
	}
}
