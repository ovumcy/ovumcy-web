package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

// TestForcedResetKeepsTheRecoveryCodeUnlessItsChallengeSpentIt pins the redeem's
// choice between the rotating write and the keeping one, per token purpose, the
// factor the token names and the account posture. A forced token for an account
// with two-factor on mints no code and leaves the stored hash and its reveal
// mark as they are, unless it names the recovery code as the factor its
// challenge passed with: that challenge spent the code, and only then is a new
// one minted (an authenticator-answered reset of an account that held no code
// mints none). A recovery token and an account without two-factor rotate.
func TestForcedResetKeepsTheRecoveryCodeUnlessItsChallengeSpentIt(t *testing.T) {
	secret := []byte("test-secret-forced-keep")
	now := time.Date(2026, time.June, 11, 10, 0, 0, 0, time.UTC)
	revealedAt := now.Add(-24 * time.Hour)

	cases := []struct {
		name               string
		purpose            string
		secondFactor       string
		totpEnabled        bool
		localSignIn        bool
		wantKeep           bool
		wantStoredHashKept bool
		// noStoredCode starts the account with no recovery code, as an SSO
		// challenge answered with the code leaves it.
		noStoredCode bool
	}{
		{name: "forced local with two-factor on keeps the code", purpose: PasswordResetTokenPurposeForcedLocal, secondFactor: PasswordResetSecondFactorAuthenticator, totpEnabled: true, localSignIn: true, wantKeep: true, wantStoredHashKept: true},
		{name: "forced OIDC with two-factor on keeps the code", purpose: PasswordResetTokenPurposeForcedOIDC, secondFactor: PasswordResetSecondFactorAuthenticator, totpEnabled: true, localSignIn: true, wantKeep: true, wantStoredHashKept: true},
		{name: "forced local without two-factor rotates", purpose: PasswordResetTokenPurposeForcedLocal, totpEnabled: false, localSignIn: true},
		{name: "forced OIDC without two-factor rotates", purpose: PasswordResetTokenPurposeForcedOIDC, totpEnabled: false, localSignIn: true},
		{name: "recovery with two-factor on rotates", purpose: PasswordResetTokenPurposeRecovery, totpEnabled: true, localSignIn: true},
		{name: "recovery without two-factor rotates", purpose: PasswordResetTokenPurposeRecovery, totpEnabled: false, localSignIn: true},
		{name: "forced OIDC with two-factor on an OIDC-only instance mints none and clears the hash", purpose: PasswordResetTokenPurposeForcedOIDC, secondFactor: PasswordResetSecondFactorAuthenticator, totpEnabled: true, localSignIn: false},
		{name: "forced OIDC with the code spent at the challenge mints a new one", purpose: PasswordResetTokenPurposeForcedOIDC, secondFactor: PasswordResetSecondFactorRecoveryCode, totpEnabled: true, localSignIn: true, noStoredCode: true},
		{name: "forced local with the code spent at the challenge mints a new one", purpose: PasswordResetTokenPurposeForcedLocal, secondFactor: PasswordResetSecondFactorRecoveryCode, totpEnabled: true, localSignIn: true, noStoredCode: true},
		{name: "forced OIDC answered by the authenticator with no stored code mints none", purpose: PasswordResetTokenPurposeForcedOIDC, secondFactor: PasswordResetSecondFactorAuthenticator, totpEnabled: true, localSignIn: true, noStoredCode: true, wantKeep: true, wantStoredHashKept: true},
		{name: "forced local answered by the authenticator with no stored code mints none", purpose: PasswordResetTokenPurposeForcedLocal, secondFactor: PasswordResetSecondFactorAuthenticator, totpEnabled: true, localSignIn: true, noStoredCode: true, wantKeep: true, wantStoredHashKept: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			originalHash, err := bcrypt.GenerateFromPassword([]byte("StrongPass1"), bcrypt.DefaultCost)
			if err != nil {
				t.Fatalf("hash original password: %v", err)
			}
			storedHash := "stored-recovery-hash"
			if tc.noStoredCode {
				storedHash = ""
			}
			repo := &stubAuthUserRepo{user: models.User{
				ID:                     42,
				PasswordHash:           string(originalHash),
				RecoveryCodeHash:       storedHash,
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

			token, err := authSvc.BuildPasswordResetTokenAfterSecondFactor(secret, 42, string(originalHash), 1, tc.purpose, tc.secondFactor, 10*time.Minute, now)
			if err != nil {
				t.Fatalf("BuildPasswordResetTokenAfterSecondFactor: %v", err)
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
				if repo.user.RecoveryCodeHash != storedHash || user.RecoveryCodeHash != storedHash {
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
			if tc.localSignIn && (repo.user.RecoveryCodeHash == "" || repo.user.RecoveryCodeHash == storedHash) {
				t.Fatalf("a rotating reset stored hash %q, want a new code's hash", repo.user.RecoveryCodeHash)
			}
			if !tc.localSignIn && repo.user.RecoveryCodeHash == storedHash {
				t.Fatal("a rotating reset left the old recovery hash in place")
			}
		})
	}
}

// TestForcedResetOfATwoFactorAccountSurfacesAFailedWrite pins that a keeping
// write the repository refuses (a replayed or raced redeem) reaches the caller
// with nothing returned, like the rotating write.
func TestForcedResetOfATwoFactorAccountSurfacesAFailedWrite(t *testing.T) {
	secret := []byte("test-secret-forced-keep-fail")
	now := time.Date(2026, time.June, 11, 10, 0, 0, 0, time.UTC)
	originalHash, err := bcrypt.GenerateFromPassword([]byte("StrongPass1"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("hash original password: %v", err)
	}
	repo := &stubAuthUserRepo{user: models.User{
		ID: 42, PasswordHash: string(originalHash), RecoveryCodeHash: "stored-recovery-hash", TOTPEnabled: true,
		MustChangePassword: true, LocalAuthEnabled: true, AuthSessionVersion: 1, Role: models.RoleOwner,
	}, updateRecoveryPassErr: ErrResetTokenAlreadyConsumed}
	authSvc := NewAuthService(repo)
	authSvc.ConfigureSessionEpoch(testSessionEpoch)
	token, err := authSvc.BuildPasswordResetTokenAfterSecondFactor(secret, 42, string(originalHash), 1, PasswordResetTokenPurposeForcedLocal, PasswordResetSecondFactorAuthenticator, 10*time.Minute, now)
	if err != nil {
		t.Fatalf("BuildPasswordResetTokenAfterSecondFactor: %v", err)
	}

	user, code, err := NewPasswordResetService(authSvc, nil).CompleteReset(context.Background(), secret, token, "EvenStronger2", "EvenStronger2", now.Add(time.Minute), true, noopRecoveryCodeDelivery)
	if err != ErrResetTokenAlreadyConsumed || user != nil || code != "" {
		t.Fatalf("got user %v, code %q, err %v; want nothing and ErrResetTokenAlreadyConsumed", user, code, err)
	}
	if repo.keepRecoveryCalled || repo.user.PasswordHash != string(originalHash) {
		t.Fatal("a refused keeping write must leave the row as it was")
	}
}

// TestResolveUserByResetTokenRefusesWhatTheRedeemCannotHonour pins each refusal
// of the shared resolver the redeem reads its purpose through: an unparsable
// grant, a missing row, an account without a local password and an unsupported
// role all answer the one invalid-token error.
func TestResolveUserByResetTokenRefusesWhatTheRedeemCannotHonour(t *testing.T) {
	secret := []byte("test-secret-resolve-refusals")
	now := time.Date(2026, time.June, 11, 10, 0, 0, 0, time.UTC)
	owner := models.User{ID: 42, PasswordHash: "stored-hash", LocalAuthEnabled: true, AuthSessionVersion: 1, Role: models.RoleOwner}

	cases := []struct {
		name     string
		mutate   func(repo *stubAuthUserRepo)
		token    func(authSvc *AuthService) string
		wantUser bool
	}{
		{name: "garbage token", token: func(*AuthService) string { return "not-a-token" }},
		{name: "account lookup fails", mutate: func(repo *stubAuthUserRepo) { repo.findByIDErr = errors.New("gone") }},
		{name: "local sign-in off for the account", mutate: func(repo *stubAuthUserRepo) { repo.user.LocalAuthEnabled = false }},
		{name: "no stored password", mutate: func(repo *stubAuthUserRepo) { repo.user.PasswordHash = "" }},
		{name: "unsupported role", mutate: func(repo *stubAuthUserRepo) { repo.user.Role = "viewer" }},
		{name: "forced token naming no second factor for a two-factor account", mutate: func(repo *stubAuthUserRepo) { repo.user.TOTPEnabled = true }},
		{name: "control: the owner resolves", wantUser: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &stubAuthUserRepo{user: owner}
			authSvc := NewAuthService(repo)
			authSvc.ConfigureSessionEpoch(testSessionEpoch)
			token, err := authSvc.BuildPasswordResetToken(secret, 42, "stored-hash", 1, PasswordResetTokenPurposeForcedLocal, 10*time.Minute, now)
			if err != nil {
				t.Fatalf("BuildPasswordResetToken: %v", err)
			}
			if tc.token != nil {
				token = tc.token(authSvc)
			}
			if tc.mutate != nil {
				tc.mutate(repo)
			}
			user, err := authSvc.ResolveUserByResetToken(context.Background(), secret, token, now.Add(time.Minute))
			if tc.wantUser {
				if err != nil || user == nil || user.ID != 42 {
					t.Fatalf("expected the owner to resolve, got %v, %v", user, err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidResetToken) || user != nil {
				t.Fatalf("expected ErrInvalidResetToken and no user, got %v, %v", user, err)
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
