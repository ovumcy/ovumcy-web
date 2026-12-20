package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSecretKeyWarningsFlagLowDiversityKeys(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		secret string
		warn   bool
	}{
		{"one repeated character", strings.Repeat("a", 32), true},
		{"repeated word", strings.Repeat("ovumcy-", 5), true},
		{"ten-symbol unit repeated", strings.Repeat("0123456789", 4), true},
		{"16-char unit repeated 4 times", strings.Repeat("9f2c4be07a1d83e6", 4), true},
		{"32-char unit repeated twice", strings.Repeat("9f2c4be07a1d83e65c0b9a47d2e1f830", 2), true},
		{"8-char unit repeated 8 times", strings.Repeat("9f2c4be0", 8), true},
		{"16-char unit repeated 3 times", strings.Repeat("9f2c4be07a1d83e6", 3), true},
		{"24-char unit repeated twice", strings.Repeat("9f2c4be07a1d83e65c0b9a47", 2), true},
		{"16-char unit repeated twice", strings.Repeat("0123456789abcdef", 2), true},
		{"17-char unit repeated twice", strings.Repeat("9f2c4be07a1d83e6b", 2), true},
		{"20-char unit repeated twice", strings.Repeat("9f2c4be07a1d83e65c0b", 2), true},
		{"16-char unit three times plus a partial tail", strings.Repeat("9f2c4be07a1d83e6", 3) + "9", true},
		{"32-char unit plus its first 31 characters", strings.Repeat("9f2c4be07a1d83e65c0b9a47d2e1f830", 2)[:63], true},
		{"harness hex key", "9f2c4be07a1d83e65c0b9a47d2e1f830", false},
		{"random 48-character key", "k3Vq8ZpXw1LmT7yBn5CdR2sHf9GjA6uEo4WiQ0xYtPcMvN1z", false},
		{"openssl rand -hex 32", "9f2c4be07a1d83e65c0b9a47d2e1f8306b5ac9d74e21f0b38c6d5a7e91f04b2c", false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			warnings := secretKeyWarnings(testCase.secret, "")
			if got := len(warnings) == 1; got != testCase.warn {
				t.Fatalf("warnings = %q, want a diversity warning: %v", warnings, testCase.warn)
			}
			for _, warning := range warnings {
				if strings.Contains(warning, testCase.secret) {
					t.Fatalf("warning leaks the key: %q", warning)
				}
			}
		})
	}
}

func TestIsPeriodicNeedsTwoBytesToRepeat(t *testing.T) {
	for _, secret := range []string{"", "a"} {
		if isPeriodic(secret) {
			t.Fatalf("isPeriodic(%q) = true, want false", secret)
		}
	}
	if !isPeriodic("aa") {
		t.Fatal(`isPeriodic("aa") = false, want true`)
	}
}

func TestSecretKeyWarningsFlagAKeyFileOpenBeyondItsOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	secret := "9f2c4be07a1d83e65c0b9a47d2e1f830"
	path := filepath.Join(t.TempDir(), "secret_key")
	if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	if warnings := secretKeyWarnings(secret, path); len(warnings) != 0 {
		t.Fatalf("0600 key file warned: %q", warnings)
	}
	for _, mode := range []os.FileMode{0o640, 0o644, 0o666} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		warnings := secretKeyWarnings(secret, path)
		if len(warnings) != 1 || !strings.Contains(warnings[0], "SECRET_KEY_FILE") {
			t.Fatalf("mode %04o: warnings = %q, want one SECRET_KEY_FILE warning", mode, warnings)
		}
	}
}

func TestSecretKeyFileInUseFollowsThePrecedence(t *testing.T) {
	t.Setenv("SECRET_KEY_FILE", "/run/secrets/key")
	t.Setenv("SECRET_KEY", "")
	if got := secretKeyFileInUse(); got != "/run/secrets/key" {
		t.Fatalf("file-only: got %q", got)
	}
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	if got := secretKeyFileInUse(); got != "" {
		t.Fatalf("SECRET_KEY wins, but the file was reported: %q", got)
	}
}

func TestResolveSecretKeyLogsTheQualityWarning(t *testing.T) {
	t.Setenv("SECRET_KEY_FILE", "")
	t.Setenv("SECRET_KEY", strings.Repeat("ab", 16))
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	if _, err := resolveSecretKey(); err != nil {
		t.Fatalf("resolveSecretKey: %v", err)
	}
	if !strings.Contains(output.String(), "WARNING: SECRET_KEY has only 2 distinct characters") {
		t.Fatalf("startup log lacks the low-diversity warning: %q", output.String())
	}
}
