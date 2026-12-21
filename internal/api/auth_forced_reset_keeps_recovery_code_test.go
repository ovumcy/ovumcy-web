package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// forcedResetTwoFactorContext is a settings context whose account has two-factor
// on, a stored recovery code and the operator's must_change_password flag.
func forcedResetTwoFactorContext(t *testing.T, email string, withTwoFactor bool) (settingsSecurityTestContext, string) {
	t.Helper()

	ctx := newTOTPSettingsContext(t, email)
	recoveryCode := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	if withTwoFactor {
		enableTOTPForSettingsTest(t, &ctx)
	}
	if err := ctx.database.Model(&models.User{}).Where("id = ?", ctx.user.ID).Update("must_change_password", true).Error; err != nil {
		t.Fatalf("mark user must_change_password: %v", err)
	}
	ctx.refreshAuthCookie(t)
	return ctx, recoveryCode
}

// sealForcedResetCookie mints the reset cookie the operator-forced flow hands
// out for the context's account, carrying the given token purpose and the
// factor its second-factor challenge passed with ("" for none).
func sealForcedResetCookie(t *testing.T, ctx settingsSecurityTestContext, purpose string, secondFactor string) string {
	t.Helper()

	token, err := services.BuildPasswordResetTokenAfterSecondFactor([]byte(testHandlerSecretKey), ctx.user.ID, ctx.user.PasswordHash, ctx.user.AuthSessionVersion, testAuthSessionEpoch, purpose, secondFactor, 10*time.Minute, time.Now())
	if err != nil {
		t.Fatalf("BuildPasswordResetTokenAfterSecondFactor: %v", err)
	}
	return mustSealResetCookieValueForTest(t, []byte(testHandlerSecretKey), token)
}

// redeemForcedResetWithCSRF posts the reset form on an app that enforces CSRF,
// as JSON or as a plain browser form.
func redeemForcedResetWithCSRF(t *testing.T, ctx settingsSecurityTestContext, resetCookieValue string, password string, asBrowser bool) *http.Response {
	t.Helper()

	form := url.Values{"password": {password}, "confirm_password": {password}, "csrf_token": {ctx.csrfToken}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets/redeem", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if !asBrowser {
		request.Header.Set("Accept", "application/json")
	}
	request.Header.Set("Cookie", joinCookieHeader(resetPasswordCookieName+"="+resetCookieValue, cookiePair(ctx.csrfCookie)))
	return mustAppResponse(t, ctx.app, request)
}

// TestForcedResetOfATwoFactorAccountIssuesNoRecoveryCode pins the operator-forced
// reset of an account with two-factor on, for both forced token purposes: the
// reset sets the new password and signs the owner in, but the response carries
// no recovery-code reveal and the stored code is untouched, so the password
// alone still cannot turn two-factor off, while the owner's own recovery code
// still can. The same reset of an account without two-factor keeps issuing a
// fresh code (the positive control: the reveal the assertions look for is there
// when it should be).
func TestForcedResetOfATwoFactorAccountIssuesNoRecoveryCode(t *testing.T) {
	const newPassword = "EvenStronger2"

	for _, purpose := range []string{services.PasswordResetTokenPurposeForcedLocal, services.PasswordResetTokenPurposeForcedOIDC} {
		t.Run(purpose, func(t *testing.T) {
			ctx, recoveryCode := forcedResetTwoFactorContext(t, "forced-reset-keeps-code-"+purpose+"@example.com", true)
			priorHash := loadUserRecoveryCodeHash(t, ctx)
			var before models.User
			if err := ctx.database.First(&before, ctx.user.ID).Error; err != nil {
				t.Fatalf("reload user: %v", err)
			}

			response := redeemForcedResetWithCSRF(t, ctx, sealForcedResetCookie(t, ctx, purpose, services.PasswordResetSecondFactorAuthenticator), newPassword, false)
			defer func() { _ = response.Body.Close() }()
			assertStatusCode(t, response, http.StatusOK)

			if reveal := responseCookie(response.Cookies(), recoveryCodeCookieName); reveal != nil && strings.TrimSpace(reveal.Value) != "" {
				t.Fatalf("the forced reset of a two-factor account staged a %s reveal cookie", recoveryCodeCookieName)
			}
			body := mustReadBodyString(t, response.Body)
			if strings.Contains(body, "recovery_code") || strings.Contains(body, "next_step") || strings.Contains(body, "/recovery-code") {
				t.Fatalf("the answer names a recovery-code step: %q", body)
			}
			newAuth := responseCookie(response.Cookies(), authCookieName)
			if newAuth == nil || strings.TrimSpace(newAuth.Value) == "" {
				t.Fatal("expected the reset to sign the owner in")
			}

			var after models.User
			if err := ctx.database.First(&after, ctx.user.ID).Error; err != nil {
				t.Fatalf("reload user: %v", err)
			}
			if after.PasswordHash == before.PasswordHash || after.MustChangePassword {
				t.Fatal("expected the reset to replace the password and clear must_change_password")
			}
			if after.AuthSessionVersion <= before.AuthSessionVersion {
				t.Fatalf("expected the reset to bump auth_session_version: before=%d after=%d", before.AuthSessionVersion, after.AuthSessionVersion)
			}
			if !after.TOTPEnabled {
				t.Fatal("the reset turned two-factor off")
			}
			assertRecoveryCodeHashUnchanged(t, ctx, priorHash)
			if (before.RecoveryCodeRevealedAt == nil) != (after.RecoveryCodeRevealedAt == nil) ||
				(before.RecoveryCodeRevealedAt != nil && !before.RecoveryCodeRevealedAt.Equal(*after.RecoveryCodeRevealedAt)) {
				t.Fatalf("recovery_code_revealed_at moved: before=%v after=%v", before.RecoveryCodeRevealedAt, after.RecoveryCodeRevealedAt)
			}

			// The session the reset issued carries the new password but not the
			// second factor: it must not be able to turn two-factor off alone.
			ctx.authCookie = cookiePair(newAuth)
			ctx.csrfCookie, ctx.csrfToken = loadSettingsCSRFContext(t, ctx.app, ctx.authCookie)
			refused := sendDisableTOTPWithCode(t, ctx, newPassword, "")
			assertDisableTOTPRefused(t, refused, http.StatusUnauthorized, "totp invalid code", "the new password without a code")
			if !totpEnabledInDatabase(t, ctx) {
				t.Fatal("the new password alone turned two-factor off")
			}

			// Positive anchor: the owner's existing code, untouched by the
			// reset, still confirms the disable on that same session.
			accepted := sendDisableTOTPWithCode(t, ctx, newPassword, recoveryCode)
			assertDisableTOTPSucceeded(t, ctx, accepted, "the new password and the existing recovery code")
		})
	}

	t.Run("an account without two-factor still gets a fresh code", func(t *testing.T) {
		ctx, _ := forcedResetTwoFactorContext(t, "forced-reset-no-2fa-rotates@example.com", false)
		priorHash := loadUserRecoveryCodeHash(t, ctx)

		response := redeemForcedResetWithCSRF(t, ctx, sealForcedResetCookie(t, ctx, services.PasswordResetTokenPurposeForcedLocal, ""), newPassword, false)
		defer func() { _ = response.Body.Close() }()
		assertStatusCode(t, response, http.StatusOK)

		reveal := responseCookie(response.Cookies(), recoveryCodeCookieName)
		if reveal == nil || strings.TrimSpace(reveal.Value) == "" {
			t.Fatalf("expected a %s reveal cookie for an account without two-factor", recoveryCodeCookieName)
		}
		if body := mustReadBodyString(t, response.Body); !strings.Contains(body, "/recovery-code") {
			t.Fatalf("expected the answer to point at the reveal, got %q", body)
		}
		if loadUserRecoveryCodeHash(t, ctx) == priorHash {
			t.Fatal("expected the reset to rotate the stored recovery code")
		}
	})

	t.Run("a browser form post lands on the dashboard with no reveal", func(t *testing.T) {
		ctx, _ := forcedResetTwoFactorContext(t, "forced-reset-keeps-code-browser@example.com", true)

		response := redeemForcedResetWithCSRF(t, ctx, sealForcedResetCookie(t, ctx, services.PasswordResetTokenPurposeForcedLocal, services.PasswordResetSecondFactorAuthenticator), newPassword, true)
		defer func() { _ = response.Body.Close() }()
		assertStatusCode(t, response, http.StatusSeeOther)
		if location := response.Header.Get("Location"); location == "/recovery-code" || location == "" {
			t.Fatalf("expected a redirect past the reveal, got %q", location)
		}
		if reveal := responseCookie(response.Cookies(), recoveryCodeCookieName); reveal != nil && strings.TrimSpace(reveal.Value) != "" {
			t.Fatalf("expected no %s cookie", recoveryCodeCookieName)
		}
		if authCookie := responseCookie(response.Cookies(), authCookieName); authCookie == nil || strings.TrimSpace(authCookie.Value) == "" {
			t.Fatal("expected the reset to issue a session")
		}
	})
}
