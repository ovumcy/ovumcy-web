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
