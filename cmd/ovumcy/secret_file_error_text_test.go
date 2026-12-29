package main

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each `*_FILE` secret setting is given a value that opens no file. The refusal
// names the setting and the reason, and repeats no part of the value.
func TestAStartRefusedOverASecretFileSettingDoesNotRepeatItsValue(t *testing.T) {
	values := map[string]struct{ value, part string }{
		"a hex key":           {leftBehind, leftBehind[:8]},
		"a key with slashes":  {"first-part/second-part/third-part", "second-part"},
		"a connection string": {"postgres://ovumcy:hunter-two@db.internal:5432/ovumcy", "hunter-two"},
		"a missing path":      {filepath.Join(t.TempDir(), "absent-secret"), "absent-secret"},
	}
	settings := map[string]func(t *testing.T, value string){
		"SECRET_KEY_FILE": func(t *testing.T, value string) {
			t.Setenv("SECRET_KEY", "")
			t.Setenv("SECRET_KEY_FILE", value)
		},
		previousSecretKeyFileEnv: func(t *testing.T, value string) {
			setPreviousKeyEnv(t, "", value)
		},
		"DATABASE_URL_FILE": func(t *testing.T, value string) {
			t.Setenv("DB_DRIVER", "postgres")
			t.Setenv("DATABASE_URL_FILE", value)
		},
		"OIDC_CLIENT_SECRET_FILE": func(t *testing.T, value string) {
			setValidOIDCTestEnv(t)
			t.Setenv("COOKIE_SECURE", "true")
			t.Setenv("OIDC_CLIENT_SECRET", "")
			t.Setenv("OIDC_CLIENT_SECRET_FILE", value)
		},
	}
	for setting, set := range settings {
		for name, testCase := range values {
			t.Run(setting+" holding "+name, func(t *testing.T) {
				setValidBootEnv(t)
				set(t, testCase.value)
				logged := captureBootLog(t)

				_, err := loadRuntimeConfig(time.UTC)
				if err == nil {
					t.Fatal("the start was accepted")
				}
				if !strings.Contains(err.Error(), setting) {
					t.Fatalf("the refusal does not name the setting: %v", err)
				}
				// Windows answers "invalid name" for a connection string, so the
				// reason is judged where every platform gives the same one.
				if name != "a connection string" && !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("the refusal does not say the file is missing: %v", err)
				}
				if strings.Contains(err.Error(), testCase.part) || strings.Contains(logged.String(), testCase.part) {
					t.Fatal("the refusal repeats a part of the value")
				}
			})
		}
	}
}
