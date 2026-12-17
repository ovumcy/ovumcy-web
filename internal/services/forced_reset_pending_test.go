package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

const forcedResetTestHash = "$2a$10$0123456789abcdef01234uVwxyzABCD0123456789abcdef01234"

// forcedResetAccount is an owner carrying the operator flag; withPassword
// decides whether it still has the local password the flag asks to replace.
func forcedResetAccount(withPassword bool) models.User {
	user := models.User{
		ID:                 7,
		Role:               models.RoleOwner,
		AuthSessionVersion: 1,
		MustChangePassword: true,
	}
	if withPassword {
		user.LocalAuthEnabled = true
		user.PasswordHash = forcedResetTestHash
	}
	return user
}

func TestForcedResetPendingNeedsAUsableLocalPassword(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		flag      bool
		localAuth bool
		hash      string
		want      bool
	}{
		{"flag with a usable local password", true, true, forcedResetTestHash, true},
		{"flag after the password was revoked", true, false, "", false},
		{"flag with local sign-in off and a stale hash", true, false, forcedResetTestHash, false},
		{"flag with local sign-in on and no hash", true, true, "", false},
		{"no flag", false, true, forcedResetTestHash, false},
	}
	for _, tc := range cases {
		user := models.User{MustChangePassword: tc.flag, LocalAuthEnabled: tc.localAuth, PasswordHash: tc.hash}
		if got := forcedResetPending(user); got != tc.want {
			t.Errorf("%s: forcedResetPending() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func newForcedResetOIDCService(user models.User, mode security.OIDCLoginMode, unverifiable bool) *OIDCLoginService {
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		config:  security.OIDCConfig{Enabled: true, LoginMode: mode},
		exchange: security.OIDCExchangeResult{Claims: security.OIDCClaims{
			Issuer:        "https://id.example.com",
			Subject:       "owner-subject",
			Email:         "owner@example.com",
			EmailVerified: true,
		}},
	}, &stubOIDCIdentityStore{
		found:    true,
		identity: models.OIDCIdentity{ID: 9, UserID: user.ID, Issuer: "https://id.example.com", Subject: "owner-subject"},
	}, &stubOIDCUserStore{byID: user}, nil)
	service.SetTOTPVerifier(&stubTOTPFactorVerifier{unverifiable: map[uint]bool{user.ID: unverifiable}})
	return service
}

// TestOIDCSignInIgnoresAForcedResetFlagTheAccountHasNoPasswordFor pins WEB-626:
// a must_change_password flag left on an account whose local password was
// revoked (the restore revocation clears the hash and keeps the flag) used to
// stop SSO sign-in in SignInStop, with no reset anyone could redeem. It now
// signs in as an unflagged account — second factor included — while an account
// that still has its password keeps the #1567 order: second factor, then reset.
func TestOIDCSignInIgnoresAForcedResetFlagTheAccountHasNoPasswordFor(t *testing.T) {
	t.Parallel()

	for _, mode := range []security.OIDCLoginMode{security.OIDCLoginModeHybrid, security.OIDCLoginModeOIDCOnly} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			t.Run("no local password, no second factor", func(t *testing.T) {
				user := forcedResetAccount(false)
				service := newForcedResetOIDCService(user, mode, false)
				if err := service.SignInStop(user); err != nil {
					t.Fatalf("SignInStop() = %v, want nil: the flag has no password to replace", err)
				}
				result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
				if err != nil {
					t.Fatalf("Authenticate() unexpected error: %v", err)
				}
				if result.RequiresPasswordReset || result.ResetCause != "" {
					t.Fatalf("expected no forced reset, got RequiresPasswordReset=%v cause=%q", result.RequiresPasswordReset, result.ResetCause)
				}
				if result.RequiresTOTP {
					t.Fatal("did not expect a TOTP step for an account without TOTP")
				}
			})

			t.Run("no local password, TOTP still required", func(t *testing.T) {
				user := forcedResetAccount(false)
				user.TOTPEnabled = true
				service := newForcedResetOIDCService(user, mode, false)
				result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
				if err != nil {
					t.Fatalf("Authenticate() unexpected error: %v", err)
				}
				if !result.RequiresTOTP || result.RequiresPasswordReset {
					t.Fatalf("expected the plain TOTP step, got RequiresTOTP=%v RequiresPasswordReset=%v", result.RequiresTOTP, result.RequiresPasswordReset)
				}
			})

			t.Run("no local password, unverifiable TOTP is refused as unflagged", func(t *testing.T) {
				user := forcedResetAccount(false)
				user.TOTPEnabled = true
				service := newForcedResetOIDCService(user, mode, true)
				if err := service.SignInStop(user); !errors.Is(err, ErrAuthSecondFactorUnavailable) {
					t.Fatalf("SignInStop() = %v, want ErrAuthSecondFactorUnavailable", err)
				}
				if _, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{}); !errors.Is(err, ErrAuthSecondFactorUnavailable) {
					t.Fatalf("Authenticate() = %v, want ErrAuthSecondFactorUnavailable", err)
				}
			})

			t.Run("local password kept: second factor, then the reset", func(t *testing.T) {
				user := forcedResetAccount(true)
				user.TOTPEnabled = true
				service := newForcedResetOIDCService(user, mode, false)
				if err := service.SignInStop(user); err != nil {
					t.Fatalf("SignInStop() = %v, want nil", err)
				}
				result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
				if err != nil {
					t.Fatalf("Authenticate() unexpected error: %v", err)
				}
				if !result.RequiresPasswordReset || result.ResetCause != ResetCauseMustChangePassword {
					t.Fatalf("expected the forced reset, got RequiresPasswordReset=%v cause=%q", result.RequiresPasswordReset, result.ResetCause)
				}
				if !result.RequiresTOTP {
					t.Fatal("expected RequiresTOTP: the SSO arm clears the second factor before the reset (#1567)")
				}
			})
		})
	}
}

func TestSecondFactorGrantsReadTheFlagOnlyWhileAPasswordBacksIt(t *testing.T) {
	t.Parallel()

	withPassword := forcedResetAccount(true)
	withPassword.TOTPEnabled = true
	withoutPassword := forcedResetAccount(false)
	withoutPassword.TOTPEnabled = true

	if SecondFactorGrantCurrent(1, &withPassword) {
		t.Fatal("a pending forced reset must void an ordinary second-factor grant")
	}
	if !SecondFactorGrantCurrent(1, &withoutPassword) {
		t.Fatal("a flag with no password behind it must not void an ordinary second-factor grant")
	}
	if !ForcedResetGrantCurrent(1, &withPassword) {
		t.Fatal("a pending forced reset must keep its own challenge grant")
	}
	if ForcedResetGrantCurrent(1, &withoutPassword) {
		t.Fatal("a flag with no password behind it must not honour a forced-reset grant")
	}
}

func TestSessionValidationRevokesOnlyAForcedResetThatIsPending(t *testing.T) {
	t.Parallel()

	secret := []byte("test-secret")
	now := time.Date(2026, time.December, 17, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		user        models.User
		wantRevoked bool
	}{
		{"pending reset", forcedResetAccount(true), true},
		{"flag without a password", forcedResetAccount(false), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			service := NewAuthService(&stubAuthUserRepo{user: tc.user})
			service.ConfigureSessionEpoch(testSessionEpoch)
			token, _, err := service.BuildAuthSessionTokenWithSessionID(secret, tc.user.ID, models.RoleOwner, 1, 30*time.Minute, now)
			if err != nil {
				t.Fatalf("BuildAuthSessionTokenWithSessionID() unexpected error: %v", err)
			}
			_, err = service.ResolveUserByAuthSessionToken(context.Background(), secret, token, now.Add(time.Minute))
			if tc.wantRevoked && !errors.Is(err, ErrAuthSessionTokenRevoked) {
				t.Fatalf("expected ErrAuthSessionTokenRevoked, got %v", err)
			}
			if !tc.wantRevoked && err != nil {
				t.Fatalf("expected the session to hold, got %v", err)
			}
		})
	}
}
