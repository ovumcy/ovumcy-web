package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

// TestForcedResetOfATwoFactorAccountKeepsTheStoredRecoveryCode pins the redeem's
// choice between the rotating write and the keeping one, per token purpose and
// account posture. An operator-forced token is reached on the password alone, so
// for an account with two-factor on it must mint no code and leave the stored
// hash and its reveal mark as they are; a recovery token (the owner spent their
// own code) and an account without two-factor still rotate as before.
func TestForcedResetOfATwoFactorAccountKeepsTheStoredRecoveryCode(t *testing.T) {
	secret := []byte("test-secret-forced-keep")
	now := time.Date(2026, time.June, 11, 10, 0, 0, 0, time.UTC)
	revealedAt := now.Add(-24 * time.Hour)

	cases := []struct {
		name               string
		purpose            string
		totpEnabled        bool
		localSignIn        bool
		wantKeep           bool
		wantStoredHashKept bool
	}{
		{name: "forced local with two-factor on keeps the code", purpose: PasswordResetTokenPurposeForcedLocal, totpEnabled: true, localSignIn: true, wantKeep: true, wantStoredHashKept: true},
		{name: "forced OIDC with two-factor on keeps the code", purpose: PasswordResetTokenPurposeForcedOIDC, totpEnabled: true, localSignIn: true, wantKeep: true, wantStoredHashKept: true},
		{name: "forced local without two-factor rotates", purpose: PasswordResetTokenPurposeForcedLocal, totpEnabled: false, localSignIn: true},
		{name: "forced OIDC without two-factor rotates", purpose: PasswordResetTokenPurposeForcedOIDC, totpEnabled: false, localSignIn: true},
		{name: "recovery with two-factor on rotates", purpose: PasswordResetTokenPurposeRecovery, totpEnabled: true, localSignIn: true},
		{name: "recovery without two-factor rotates", purpose: PasswordResetTokenPurposeRecovery, totpEnabled: false, localSignIn: true},
		{name: "forced OIDC with two-factor on an OIDC-only instance mints none and clears the hash", purpose: PasswordResetTokenPurposeForcedOIDC, totpEnabled: true, localSignIn: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			originalHash, err := bcrypt.GenerateFromPassword([]byte("StrongPass1"), bcrypt.DefaultCost)
			if err != nil {
				t.Fatalf("hash original password: %v", err)
			}
			repo := &stubAuthUserRepo{user: models.User{
				ID:                     42,
				PasswordHash:           string(originalHash),
				RecoveryCodeHash:       "stored-recovery-hash",
				RecoveryCodeRevealedAt: &revealedAt,
				TOTPEnabled:            tc.totpEnabled,
				MustChangePassword:     true,
				LocalAuthEnabled:       true,
				AuthSessionVersion:     1,
				Role:                   models.RoleOwner,
			}}
			authSvc := NewAuthService(repo)
			authSvc.ConfigureSessionEpoch(testSessionEpoch)
			resetSvc := NewPasswordResetService(authSvc, nil)

			token, err := authSvc.BuildPasswordResetToken(secret, 42, string(originalHash), 1, tc.purpose, 10*time.Minute, now)
			if err != nil {
				t.Fatalf("BuildPasswordResetToken: %v", err)
			}

			delivered, deliveredCode := 0, "unset"
			deliver := func(_ *models.User, code string) error {
				delivered++
				deliveredCode = code
				return nil
			}
			user, recoveryCode, err := resetSvc.CompleteReset(context.Background(), secret, token, "EvenStronger2", "EvenStronger2", now.Add(time.Minute), tc.localSignIn, deliver)
			if err != nil {
				t.Fatalf("CompleteReset: %v", err)
			}
			if delivered != 1 || deliveredCode != recoveryCode {
				t.Fatalf("the delivery ran %d time(s) with code %q, want once with the returned code %q", delivered, deliveredCode, recoveryCode)
			}
			if user == nil || user.AuthSessionVersion != 2 || repo.user.AuthSessionVersion != 2 {
				t.Fatalf("the reset must bump the session version exactly once, got user %#v, stored %d", user, repo.user.AuthSessionVersion)
			}
			if user.MustChangePassword || repo.user.MustChangePassword {
				t.Fatal("the reset must clear must_change_password")
			}
			if bcrypt.CompareHashAndPassword([]byte(repo.user.PasswordHash), []byte("EvenStronger2")) != nil {
				t.Fatal("the new password was not stored")
			}

			if tc.wantKeep {
				if !repo.keepRecoveryCalled || repo.updateRecoveryCalled {
					t.Fatalf("keeping write called = %v, rotating write called = %v, want the keeping write only", repo.keepRecoveryCalled, repo.updateRecoveryCalled)
				}
				if recoveryCode != "" {
					t.Fatalf("a forced reset of a two-factor account returned a recovery code %q", recoveryCode)
				}
				if repo.user.RecoveryCodeHash != "stored-recovery-hash" || user.RecoveryCodeHash != "stored-recovery-hash" {
					t.Fatalf("stored recovery hash = %q (user %q), want it untouched", repo.user.RecoveryCodeHash, user.RecoveryCodeHash)
				}
				if repo.user.RecoveryCodeRevealedAt == nil || !repo.user.RecoveryCodeRevealedAt.Equal(revealedAt) {
					t.Fatalf("recovery_code_revealed_at = %v, want %v untouched", repo.user.RecoveryCodeRevealedAt, revealedAt)
				}
				return
			}

			if repo.keepRecoveryCalled || !repo.updateRecoveryCalled {
				t.Fatalf("keeping write called = %v, rotating write called = %v, want the rotating write only", repo.keepRecoveryCalled, repo.updateRecoveryCalled)
			}
			if tc.localSignIn && recoveryCode == "" {
				t.Fatal("a rotating reset must return its new recovery code")
			}
			if !tc.localSignIn && recoveryCode != "" {
				t.Fatalf("local sign-in is off, yet a code %q was minted", recoveryCode)
			}
			if repo.user.RecoveryCodeHash == "stored-recovery-hash" {
				t.Fatal("a rotating reset left the old recovery hash in place")
			}
		})
	}
}

// TestResetPasswordKeepRecoveryCodeCASRefusesAMissingDelivery pins the guard
// the rotating variant has: a keeping reset with no delivery writes nothing.
func TestResetPasswordKeepRecoveryCodeCASRefusesAMissingDelivery(t *testing.T) {
	repo := &stubAuthUserRepo{user: models.User{ID: 7, PasswordHash: "old", LocalAuthEnabled: true, AuthSessionVersion: 1, Role: models.RoleOwner}}
	service := NewAuthService(repo)
	user := repo.user

	if err := service.ResetPasswordKeepRecoveryCodeCAS(context.Background(), &user, "old", "EvenStronger2", nil); err != ErrRecoveryCodeDeliveryRequired {
		t.Fatalf("a nil delivery must be refused with ErrRecoveryCodeDeliveryRequired, got %v", err)
	}
	if repo.keepRecoveryCalled || repo.user.PasswordHash != "old" {
		t.Fatal("a refused keeping reset must write nothing")
	}
}
