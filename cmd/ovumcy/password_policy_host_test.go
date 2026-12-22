package main

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// ASVS V6.2.11: the server's boot path hands PUBLIC_BASE_URL to the password
// policy, so the instance host is a context word for every web flow.
func TestNewHandlerFromConfigHandsTheInstanceHostToThePasswordPolicy(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "ovumcy.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if sqlDB, err := database.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	services.ConfigurePasswordPolicyInstanceHost("")
	t.Cleanup(func() { services.ConfigurePasswordPolicyInstanceHost("") })

	i18nManager := newRateLimitTestI18nManager(t)
	dependencies := bootstrap.BuildDependencies(db.NewRepositories(database), []byte(rateLimitTestSecretKey), i18nManager, bootstrap.Options{
		AuthSessionEpoch: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		RegistrationMode: services.RegistrationModeOpen,
		LoginAttempts:    bootstrap.AttemptLimit{Max: 8, Window: 15 * time.Minute},
		RecoveryAttempts: bootstrap.AttemptLimit{Max: 8, Window: time.Hour},
		LogoutAttempts:   &bootstrap.AttemptLimit{},
	})
	config := runtimeConfig{SecretKey: rateLimitTestHandlerSecretKey, Location: time.UTC, RememberMeTTLDays: 30, PublicBaseURL: "https://tracker.example.net"}
	if _, err := newHandlerFromConfig(config, i18nManager, dependencies); err != nil {
		t.Fatalf("build the handler: %v", err)
	}

	if err := services.ValidatePasswordStrength("my-tracker-lamp-7", ""); !errors.Is(err, services.ErrPasswordContextWord) {
		t.Fatalf("the instance host must be a context word after boot, got %v", err)
	}
}

// ASVS V6.2.11: both commands that set a password hand PUBLIC_BASE_URL to the
// policy before their runner is called.
func TestPasswordSettingCommandsHandTheInstanceHostToThePolicy(t *testing.T) {
	t.Setenv("PUBLIC_BASE_URL", "https://tracker.example.net")
	t.Cleanup(func() { services.ConfigurePasswordPolicyInstanceHost("") })

	var seen error
	judge := func() {
		seen = services.ValidatePasswordStrength("my-tracker-lamp-7", "")
	}
	handlers := cliCommandHandlers{
		runResetPassword: func(db.Config, []string) error {
			judge()
			return nil
		},
		runUsers: func(db.Config, func() (bool, error), func() error, []string) error {
			judge()
			return nil
		},
	}
	for _, args := range [][]string{{"reset-password", "owner@example.com"}, {"users", "list"}} {
		services.ConfigurePasswordPolicyInstanceHost("")
		seen = nil
		if handled, err := tryRunCLICommandWithHandlers(args, handlers); !handled || err != nil {
			t.Fatalf("%s: handled=%v err=%v", args[0], handled, err)
		}
		if !errors.Is(seen, services.ErrPasswordContextWord) {
			t.Fatalf("%s: the instance host must be a context word, got %v", args[0], seen)
		}
	}
}

// ASVS V6.2.11: a CLI invocation never reaches the server boot, so the
// commands that set a password hand PUBLIC_BASE_URL to the policy themselves.
// A set value makes its host a context word; unset or malformed leaves the
// host out of the rule rather than failing the command.
func TestConfigurePasswordPolicyHostFromEnv(t *testing.T) {
	const hostWordPassword = "my-tracker-lamp-7"
	t.Cleanup(func() { services.ConfigurePasswordPolicyInstanceHost("") })

	t.Setenv("PUBLIC_BASE_URL", "https://tracker.example.net")
	configurePasswordPolicyHostFromEnv()
	if err := services.ValidatePasswordStrength(hostWordPassword, ""); !errors.Is(err, services.ErrPasswordContextWord) {
		t.Fatalf("with PUBLIC_BASE_URL set the host label must be a context word, got %v", err)
	}

	for name, value := range map[string]string{
		"unset":     "",
		"malformed": "ftp://tracker.example.net",
	} {
		t.Setenv("PUBLIC_BASE_URL", "https://tracker.example.net")
		configurePasswordPolicyHostFromEnv()
		t.Setenv("PUBLIC_BASE_URL", value)
		configurePasswordPolicyHostFromEnv()
		if err := services.ValidatePasswordStrength(hostWordPassword, ""); err != nil {
			t.Fatalf("%s PUBLIC_BASE_URL must clear the host word, got %v", name, err)
		}
	}
}
