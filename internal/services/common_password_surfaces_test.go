package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Every password-setting path refuses a listed password with its own
// too-common sentinel, padded or not (OVW-012).
func TestEveryPasswordSettingPathRefusesACommonPassword(t *testing.T) {
	const listed = " Password1 "

	currentHash, err := bcrypt.GenerateFromPassword([]byte("CurrentPass9x"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	settings := NewSettingsService(nil)
	authService := NewAuthService(&stubAuthUserRepo{})
	authService.ConfigureSessionEpoch(testSessionEpoch)
	reset := NewPasswordResetService(authService, NewAttemptLimiter())

	cases := []struct {
		name string
		run  func() error
		want error
	}{
		{"forced reset (CLI reset-password)", func() error {
			_, err := NormalizeForcedResetPassword(listed, "")
			return err
		}, ErrAuthPasswordTooCommon},
		{"recovery reset", func() error {
			_, _, err := reset.CompleteReset(context.Background(), []byte("secret"), "token", listed, listed, time.Now(), true, nil)
			return err
		}, ErrAuthPasswordTooCommon},
		{"password change", func() error {
			user := &models.User{LocalAuthEnabled: true, PasswordHash: string(currentHash)}
			return settings.ValidatePasswordChange(user, "CurrentPass9x", listed, listed)
		}, ErrSettingsPasswordTooCommon},
		{"local password enrollment", func() error {
			_, err := settings.PrepareLocalPasswordHash(&models.User{}, listed, listed)
			return err
		}, ErrSettingsPasswordTooCommon},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := testCase.run(); !errors.Is(err, testCase.want) {
				t.Fatalf("got %v, want %v", err, testCase.want)
			}
		})
	}
}

// ASVS V6.2.11: every password-setting path that knows the account's address
// hands it to the policy, so a password holding the email's local part is
// refused there. The password is acceptable without an address, which makes the
// address the only cause of each refusal.
func TestASVS_V6_2_11_EveryPasswordSettingPathRefusesTheAccountsOwnEmail(t *testing.T) {
	const email = "marigold@example.org"
	const holdsLocalPart, holdsNoPart = "xx-marigold-99", "xx-lantern-99"
	if err := ValidatePasswordStrength(holdsLocalPart, ""); err != nil {
		t.Fatalf("test setup: %q must pass without an address, got %v", holdsLocalPart, err)
	}

	currentHash, err := bcrypt.GenerateFromPassword([]byte("CurrentPass9x"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	settings := NewSettingsService(nil)
	authService := NewAuthService(&stubAuthUserRepo{
		findByIDOptionalFound: true,
		findByIDOptionalUser:  models.User{ID: 7, Email: email},
	})
	authService.ConfigureSessionEpoch(testSessionEpoch)

	cases := []struct {
		name string
		run  func(password string) error
		want error
	}{
		{"sign-up", func(password string) error {
			return authService.ValidateRegistrationCredentials(email, password, password)
		}, ErrAuthPasswordTooCommon},
		{"forced reset ahead of the fence", func(password string) error {
			_, err := NormalizeForcedResetPassword(password, email)
			return err
		}, ErrAuthPasswordTooCommon},
		{"forced reset by id", func(password string) error {
			return authService.ForceResetPasswordByID(context.Background(), 7, password, false)
		}, ErrAuthPasswordTooCommon},
		{"password change", func(password string) error {
			user := &models.User{Email: email, LocalAuthEnabled: true, PasswordHash: string(currentHash)}
			return settings.ValidatePasswordChange(user, "CurrentPass9x", password, password)
		}, ErrSettingsPasswordTooCommon},
		{"local password enrollment", func(password string) error {
			_, err := settings.PrepareLocalPasswordHash(&models.User{Email: email}, password, password)
			return err
		}, ErrSettingsPasswordTooCommon},
		{"operator owner creation", func(password string) error {
			_, _, err := NewOperatorUserService(&stubOperatorUserRepo{}, &stubOwnerBuilder{}).CreateOwner(context.Background(), email, password, true, time.Now(), nil)
			return err
		}, ErrOperatorUserPasswordTooCommon},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := testCase.run(holdsLocalPart); !errors.Is(err, testCase.want) {
				t.Fatalf("got %v, want %v", err, testCase.want)
			}
			if err := testCase.run(holdsNoPart); err != nil {
				t.Fatalf("control: a password without the local part is refused: %v", err)
			}
		})
	}
}
