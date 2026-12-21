package main

import (
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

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
