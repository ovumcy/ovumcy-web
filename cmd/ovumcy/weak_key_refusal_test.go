package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

const (
	weakTestKey   = "0123456789abcdef0123456789abcdef"
	strongTestKey = "9f2c4be07a1d83e65c0b9a47d2e1f830"
)

// ASVS V11.2.3: a new server does not start under a key it can tell is weak. A
// server that already ran always starts, whatever its key.
func TestASVS_V11_2_3_OnlyANewServerRefusesAWeakKey(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T) *db.Repositories {
		t.Helper()
		database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "weak-key.db")})
		if err != nil {
			t.Fatalf("OpenDatabase: %v", err)
		}
		t.Cleanup(func() { closeDatabase(database) })
		return db.NewRepositories(database)
	}

	t.Run("new server", func(t *testing.T) {
		repositories := open(t)
		shortUTF16 := utf16FileContents(strongTestKey[:20], false)
		for name, secret := range map[string]string{"repeated block": weakTestKey, "one character": strings.Repeat("a", 40), "short UTF-16 text": shortUTF16} {
			// Twice: the refusal itself must not turn the server into an existing one.
			for range 2 {
				err := refuseWeakKeyOnNewServer(ctx, repositories, secret, false)
				if err == nil {
					t.Fatalf("%s: a new server accepted the key", name)
				}
				for _, want := range []string{"SECRET_KEY", "openssl rand -hex 32", "SECRET_KEY_ALLOW_WEAK=true"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("%s: the refusal lacks %q: %v", name, want, err)
					}
				}
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("%s: the refusal leaks the key", name)
				}
			}
			if err := refuseWeakKeyOnNewServer(ctx, repositories, secret, true); err != nil {
				t.Fatalf("%s: SECRET_KEY_ALLOW_WEAK=true must start the server: %v", name, err)
			}
		}
		if err := refuseWeakKeyOnNewServer(ctx, repositories, strongTestKey, false); err != nil {
			t.Fatalf("a random key was refused: %v", err)
		}
	})

	t.Run("a database with an account", func(t *testing.T) {
		repositories := open(t)
		owner := models.User{Email: "weak-key@example.com", PasswordHash: "x", Role: models.RoleOwner, CreatedAt: time.Now().UTC()}
		if err := repositories.Users.Create(ctx, &owner); err != nil {
			t.Fatalf("create user: %v", err)
		}
		if err := refuseWeakKeyOnNewServer(ctx, repositories, weakTestKey, false); err != nil {
			t.Fatalf("an existing server was refused: %v", err)
		}
		// The call main makes: a refusal here would end the test binary.
		mustRefuseWeakKeyOnNewServer(repositories, runtimeConfig{SecretKey: weakTestKey})
	})

	t.Run("a server that ran and has no account", func(t *testing.T) {
		repositories := open(t)
		mustEnforceCalendarFeedKeyRotation(repositories, []byte(weakTestKey))
		if err := refuseWeakKeyOnNewServer(ctx, repositories, weakTestKey, false); err != nil {
			t.Fatalf("a server that already ran was refused: %v", err)
		}
	})

	t.Run("a database that cannot be read", func(t *testing.T) {
		database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "closed.db")})
		if err != nil {
			t.Fatalf("OpenDatabase: %v", err)
		}
		repositories := db.NewRepositories(database)
		closeDatabase(database)
		if err := refuseWeakKeyOnNewServer(ctx, repositories, weakTestKey, false); err == nil || !strings.Contains(err.Error(), "whether this server is new") {
			t.Fatalf("a failed check must stop the start, got %v", err)
		}
	})
}

// The built binary holds the order of the boot passes: the refusal has to come
// before the pass that records the key epoch, or the second start would succeed.
func TestASVS_V11_2_3_TheServerExitsAndStaysNew(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess boot test skipped under -short")
	}
	dbPath := filepath.Join(t.TempDir(), "weak-key-boot.db")
	env := map[string]string{
		"DB_DRIVER":                  "sqlite",
		"DB_PATH":                    dbPath,
		"SECRET_KEY":                 weakTestKey,
		"SECRET_KEY_FILE":            "",
		"SECRET_KEY_ALLOW_WEAK":      "",
		"PORT":                       strconv.Itoa(freeTCPPort(t)),
		"CALENDAR_FEED_FENCE_PATH":   "",
		"CALENDAR_FEED_FENCE_OPTOUT": "true",
	}
	runCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, buildOvumcyBinary(t))
	cmd.Env = filteredOSEnv(env)
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if runCtx.Err() != nil || !errors.As(err, &exitErr) {
		t.Fatalf("a new server must exit under a weak key, got err=%v\n%s", err, output)
	}
	if !strings.Contains(string(output), "SECRET_KEY_ALLOW_WEAK=true") {
		t.Fatalf("the server died elsewhere:\n%s", output)
	}

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: dbPath})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	if isNew, err := bootstrap.IsNewServer(context.Background(), db.NewRepositories(database)); err != nil || !isNew {
		t.Fatalf("a refused start must leave the server new (new=%v, err=%v)", isNew, err)
	}
}

func TestSecretKeyAllowWeakIsReadStrictly(t *testing.T) {
	setValidBootEnv(t)
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		t.Setenv("SECRET_KEY_ALLOW_WEAK", value)
		config, err := loadRuntimeConfig(time.UTC)
		if err != nil || config.SecretKeyAllowWeak != want {
			t.Fatalf("SECRET_KEY_ALLOW_WEAK=%q: got %v, %v", value, config.SecretKeyAllowWeak, err)
		}
		var output bytes.Buffer
		originalWriter := log.Writer()
		log.SetOutput(&output)
		logStartup(config)
		log.SetOutput(originalWriter)
		if got := strings.Contains(output.String(), "WARNING: SECRET_KEY_ALLOW_WEAK=true"); got != want {
			t.Fatalf("SECRET_KEY_ALLOW_WEAK=%q: the start names the setting: %v, want %v\n%s", value, got, want, output.String())
		}
	}
	t.Setenv("SECRET_KEY_ALLOW_WEAK", "ture")
	if _, err := loadRuntimeConfig(time.UTC); err == nil || !strings.Contains(err.Error(), "SECRET_KEY_ALLOW_WEAK") {
		t.Fatalf("a mistyped value must refuse the start by name, got %v", err)
	}
}

// `users create` judges the key it is given, from either source, and stays
// usable where it is given none.
func TestResolveNewServerKeyRefusalJudgesOnlyAKeyItIsGiven(t *testing.T) {
	for _, testCase := range []struct {
		name, key, file, allow string
		wantError              string
	}{
		{name: "weak key", key: weakTestKey, wantError: "SECRET_KEY_ALLOW_WEAK=true"},
		{name: "weak key file", file: writeSecretKeyFile(t, weakTestKey+"\n"), wantError: "SECRET_KEY_ALLOW_WEAK=true"},
		{name: "accepted weak key", key: weakTestKey, allow: "true"},
		{name: "random key", key: strongTestKey},
		{name: "no key"},
		{name: "unreadable file", file: filepath.Join(t.TempDir(), "absent")},
		{name: "mistyped setting", key: strongTestKey, allow: "ture", wantError: "SECRET_KEY_ALLOW_WEAK"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("SECRET_KEY", testCase.key)
			t.Setenv("SECRET_KEY_FILE", testCase.file)
			t.Setenv("SECRET_KEY_ALLOW_WEAK", testCase.allow)
			err := resolveNewServerKeyRefusal()
			if testCase.wantError == "" && err != nil {
				t.Fatalf("unexpected refusal: %v", err)
			}
			if testCase.wantError != "" && (err == nil || !strings.Contains(err.Error(), testCase.wantError)) {
				t.Fatalf("want an error naming %q, got %v", testCase.wantError, err)
			}
		})
	}
}
