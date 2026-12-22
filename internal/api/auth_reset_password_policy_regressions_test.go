package api

import (
	"net/http"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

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
