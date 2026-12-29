package api

import (
	"net/http"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// The redeem of an operator's reset refuses the password the operator set, on
// the local and the provider route and past a second factor. The answer names
// the reason, no session is issued, the recovery code is kept, and the same
// cookie then takes another password.
func TestForcedResetRedeemRefusesTheOperatorsPasswordAndKeepsTheToken(t *testing.T) {
	for _, tc := range []struct {
		name         string
		purpose      string
		secondFactor string
	}{
		{"local", services.PasswordResetTokenPurposeForcedLocal, ""},
		{"provider", services.PasswordResetTokenPurposeForcedOIDC, ""},
		{"local-second-factor", services.PasswordResetTokenPurposeForcedLocal, services.PasswordResetSecondFactorAuthenticator},
		{"provider-second-factor", services.PasswordResetTokenPurposeForcedOIDC, services.PasswordResetSecondFactorAuthenticator},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := forcedResetTwoFactorContext(t, "forced-same-password-"+tc.name+"@example.com", tc.secondFactor != "")
			priorHash := loadUserRecoveryCodeHash(t, ctx)
			resetCookie := sealForcedResetCookie(t, ctx, tc.purpose, tc.secondFactor)

			refused := redeemForcedResetWithCSRF(t, ctx, resetCookie, "StrongPass1", false)
			assertStatusCode(t, refused, http.StatusBadRequest)
			key := readAPIError(t, refused.Body)
			if key != "new password must differ" || services.AuthErrorTranslationKey(key) != "settings.error.password_unchanged" {
				t.Fatalf("error = %q, want the one that names the unchanged password", key)
			}
			if cookie := responseCookie(refused.Cookies(), resetPasswordCookieName); cookie != nil {
				t.Fatalf("the refusal touched the reset cookie (MaxAge=%d)", cookie.MaxAge)
			}
			if cookie := responseCookie(refused.Cookies(), authCookieName); cookie != nil && cookie.Value != "" {
				t.Fatal("a refused redeem must not issue a session")
			}
			assertRecoveryCodeHashUnchanged(t, ctx, priorHash)

			accepted := redeemForcedResetWithCSRF(t, ctx, resetCookie, "EvenStronger2", false)
			assertStatusCode(t, accepted, http.StatusOK)
		})
	}
}

// ASVS V6.2.11: only the redeem knows whose account the token names, so it is
// the redeem that refuses a password holding that account's address. The
// refusal is about the password, not the token: nothing is written, and the
// owner retries with the same cookie.
func TestASVS_V6_2_11_RedeemRefusesTheAccountsOwnEmailAndKeepsTheToken(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "marigold@example.com", "StrongPass1", true)
	recoveryCode := mustSetRecoveryCodeForUser(t, database, user.ID)
	resetCookieValue := requestResetCookieByRecoveryCode(t, app, resetPasswordCookieName, user.Email, recoveryCode, "StrongPass1")

	var before models.User
	if err := database.First(&before, user.ID).Error; err != nil {
		t.Fatalf("load user before the redeem: %v", err)
	}

	refused := redeemResetCookie(t, app, resetPasswordCookieName, resetCookieValue, "xx-Marigold-99")
	assertStatusCode(t, refused, http.StatusBadRequest)
	if got := readAPIError(t, refused.Body); got != "password too common" {
		t.Fatalf("expected password too common, got %q", got)
	}
	if cookie := responseCookie(refused.Cookies(), resetPasswordCookieName); cookie != nil {
		t.Fatalf("a refused password must leave the reset cookie alone, got Set-Cookie with MaxAge=%d", cookie.MaxAge)
	}
	if cookie := responseCookie(refused.Cookies(), authCookieName); cookie != nil && cookie.Value != "" {
		t.Fatal("a refused redeem must not issue a session")
	}

	var after models.User
	if err := database.First(&after, user.ID).Error; err != nil {
		t.Fatalf("load user after the refusal: %v", err)
	}
	if after.PasswordHash != before.PasswordHash || after.RecoveryCodeHash != before.RecoveryCodeHash || after.AuthSessionVersion != before.AuthSessionVersion {
		t.Fatal("a refused redeem must leave the credentials and the session version untouched")
	}

	accepted := redeemResetCookie(t, app, resetPasswordCookieName, resetCookieValue, "EvenStronger2")
	assertStatusCode(t, accepted, http.StatusOK)
	if cookie := responseCookie(accepted.Cookies(), authCookieName); cookie == nil || cookie.Value == "" {
		t.Fatal("the same token must still redeem for an acceptable password")
	}
}
