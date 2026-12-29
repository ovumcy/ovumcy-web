package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

// Every path that sets a password refuses one with a NUL character, which the
// length rule cannot count on.
func TestEveryPasswordSettingPathRefusesANULCharacter(t *testing.T) {
	const email = "owner@example.com"
	const current = "CurrentPass9x"
	const withNUL = "zebra-orbit\x00lantern"
	currentHash := mintBcryptHashAtCost(t, current, bcrypt.MinCost)
	settings := NewSettingsService(nil)
	authService := NewAuthService(&stubAuthUserRepo{
		findByIDOptionalFound: true,
		findByIDOptionalUser:  models.User{ID: 7, Email: email},
	})
	authService.ConfigureSessionEpoch(testSessionEpoch)

	for _, tc := range []struct {
		name string
		run  func() error
		want error
	}{
		{"sign-up", func() error {
			return authService.ValidateRegistrationCredentials(email, withNUL, withNUL)
		}, ErrAuthWeakPassword},
		{"reset", func() error {
			_, _, err := NewPasswordResetService(authService, nil).CompleteReset(context.Background(), []byte("secret"), "token", withNUL, withNUL, time.Now(), true, nil)
			return err
		}, ErrAuthWeakPassword},
		{"operator reset ahead of the fence", func() error {
			_, err := NormalizeForcedResetPassword(withNUL, email)
			return err
		}, ErrAuthWeakPassword},
		{"operator reset", func() error {
			return authService.ForceResetPasswordByID(context.Background(), 7, withNUL, false)
		}, ErrAuthWeakPassword},
		{"password change", func() error {
			user := &models.User{Email: email, LocalAuthEnabled: true, PasswordHash: currentHash}
			return settings.ValidatePasswordChange(user, current, withNUL, withNUL)
		}, ErrSettingsWeakPassword},
		{"local password enrollment", func() error {
			_, err := settings.PrepareLocalPasswordHash(&models.User{Email: email}, withNUL, withNUL)
			return err
		}, ErrSettingsWeakPassword},
		{"operator owner creation", func() error {
			_, _, err := NewOperatorUserService(&stubOperatorUserRepo{}, &stubOwnerBuilder{}).CreateOwner(context.Background(), email, withNUL, true, time.Now(), nil)
			return err
		}, ErrOperatorUserPasswordWeak},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

// The rule is about setting a password. An account that already has one with a
// NUL character signs in with it as before.
func TestAStoredPasswordWithANULCharacterStillSignsIn(t *testing.T) {
	const email = "owner@example.com"
	const stored = "zebra-orbit\x00lantern"
	service := NewAuthService(&stubAuthUserRepo{emailMatches: []models.User{{
		ID: 7, Email: email, PasswordHash: mintBcryptHashAtCost(t, stored, passwordHashCost), LocalAuthEnabled: true, Role: models.RoleOwner,
	}}})
	if _, err := service.AuthenticateCredentials(context.Background(), email, stored); err != nil {
		t.Fatalf("the stored password no longer signs in: %v", err)
	}
}

// An operator's reset asks the owner for a new password, so the redeem refuses
// the one the operator set, with edge spaces or without, whichever token brings
// it. The refusal writes nothing, and the same token then takes another password.
// An ordinary recovery reset may keep the password.
func TestCompleteResetRefusesTheOperatorsPasswordAsTheNewOne(t *testing.T) {
	secret := []byte("test-secret-operator-password")
	now := time.Date(2026, time.June, 11, 10, 0, 0, 0, time.UTC)
	const operatorSet = "StrongPass1"

	for _, tc := range []struct {
		name         string
		purpose      string
		secondFactor string
		mustChange   bool
		password     string
		wantRefused  bool
	}{
		{name: "local", purpose: PasswordResetTokenPurposeForcedLocal, mustChange: true, password: operatorSet, wantRefused: true},
		{name: "local with edge spaces", purpose: PasswordResetTokenPurposeForcedLocal, mustChange: true, password: " " + operatorSet + " ", wantRefused: true},
		{name: "after a second factor", purpose: PasswordResetTokenPurposeForcedLocal, secondFactor: PasswordResetSecondFactorAuthenticator, mustChange: true, password: operatorSet, wantRefused: true},
		{name: "after a recovery code", purpose: PasswordResetTokenPurposeForcedLocal, secondFactor: PasswordResetSecondFactorRecoveryCode, mustChange: true, password: operatorSet, wantRefused: true},
		{name: "provider", purpose: PasswordResetTokenPurposeForcedOIDC, mustChange: true, password: operatorSet, wantRefused: true},
		{name: "forced token of an account no longer flagged", purpose: PasswordResetTokenPurposeForcedLocal, password: operatorSet, wantRefused: true},
		{name: "recovery while the operator's reset waits", purpose: PasswordResetTokenPurposeRecovery, mustChange: true, password: operatorSet, wantRefused: true},
		{name: "ordinary recovery", purpose: PasswordResetTokenPurposeRecovery, password: operatorSet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storedHash := mintBcryptHashAtCost(t, operatorSet, bcrypt.MinCost)
			repo := &stubAuthUserRepo{user: models.User{
				ID: 42, PasswordHash: storedHash, RecoveryCodeHash: "stored-recovery-hash", TOTPEnabled: tc.secondFactor != "",
				MustChangePassword: tc.mustChange, LocalAuthEnabled: true, AuthSessionVersion: 1, Role: models.RoleOwner,
			}}
			authSvc := NewAuthService(repo)
			authSvc.ConfigureSessionEpoch(testSessionEpoch)
			resetSvc := NewPasswordResetService(authSvc, nil)
			token, err := authSvc.BuildPasswordResetTokenAfterSecondFactor(secret, 42, storedHash, 1, tc.purpose, tc.secondFactor, 10*time.Minute, now)
			if err != nil {
				t.Fatalf("mint the token: %v", err)
			}

			_, _, err = resetSvc.CompleteReset(context.Background(), secret, token, tc.password, tc.password, now.Add(time.Minute), true, noopRecoveryCodeDelivery)
			if !tc.wantRefused {
				if err != nil {
					t.Fatalf("an ordinary recovery reset refused the present password: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrAuthPasswordUnchanged) {
				t.Fatalf("err = %v, want ErrAuthPasswordUnchanged", err)
			}
			if repo.user.PasswordHash != storedHash || repo.user.RecoveryCodeHash != "stored-recovery-hash" || repo.user.AuthSessionVersion != 1 || repo.user.MustChangePassword != tc.mustChange {
				t.Fatal("a refused reset must write nothing")
			}
			if _, _, err := resetSvc.CompleteReset(context.Background(), secret, token, "EvenStronger2", "EvenStronger2", now.Add(2*time.Minute), true, noopRecoveryCodeDelivery); err != nil {
				t.Fatalf("the same token with another password: %v", err)
			}
		})
	}
}
