package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const setupCodeTestKey = "setup-code-command-test-key-0123456789"

func TestSetupCodeCommandPrintsTheCodeOnlyWhileNoAccountExists(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
	recordServerStart(t, databasePath, setupCodeTestKey)
	run := func(mode services.RegistrationMode, key string, args ...string) (string, error) {
		var output bytes.Buffer
		err := runSetupCodeCommand(config, "", mode, key, args, &output)
		return output.String(), err
	}
	want, err := security.SetupCode([]byte(setupCodeTestKey))
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}

	if got, err := run(services.RegistrationModeFirstOwner, setupCodeTestKey); err != nil || got != want+"\n" {
		t.Fatalf("the command must print the code the sign-up page takes, and nothing else; err %v", err)
	}

	refused := func(name, wantError string, mode services.RegistrationMode, key string, args ...string) {
		t.Helper()
		got, err := run(mode, key, args...)
		if err == nil || !strings.Contains(err.Error(), wantError) {
			t.Errorf("%s: want an error with %q, got %v", name, wantError, err)
			return
		}
		if got != "" || strings.Contains(err.Error(), want) {
			t.Errorf("%s: a refusal printed something", name)
		}
	}
	refused("an argument", setupCodeUsage, services.RegistrationModeFirstOwner, setupCodeTestKey, "extra")
	refused("open sign-up", "REGISTRATION_MODE=open", services.RegistrationModeOpen, setupCodeTestKey)
	refused("closed sign-up", "REGISTRATION_MODE=closed", services.RegistrationModeClosed, setupCodeTestKey)
	refused("another key than the server's", "has not started with this SECRET_KEY", services.RegistrationModeFirstOwner, "another-key-than-the-server-runs-with")
	refused("no key", "", services.RegistrationModeFirstOwner, "")

	createCLIUsersUser(t, databasePath, "owner@example.com", "", models.RoleOwner, true, time.Now().UTC())
	refused("a server with an account", "already has an account", services.RegistrationModeFirstOwner, setupCodeTestKey)
}

// A database of an older release waits for the server to migrate it: the command
// prints no code and leaves the schema alone.
func TestSetupCodeCommandRefusesADatabaseWithPendingMigrations(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
	recordServerStart(t, databasePath, setupCodeTestKey)
	database, err := db.OpenDatabaseWithoutMigrations(config)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := database.Exec("DELETE FROM schema_migrations WHERE version = '055'").Error; err != nil {
		t.Fatalf("forget a migration: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	var output bytes.Buffer
	err = runSetupCodeCommand(config, "", services.RegistrationModeFirstOwner, setupCodeTestKey, nil, &output)
	if err == nil || !strings.Contains(err.Error(), "has not started on this database yet") || output.Len() != 0 {
		t.Fatalf("want a refusal that says to start the server, got %v", err)
	}
	if pending, err := db.MigrationsPending(config); err != nil || !pending {
		t.Fatalf("the refused command migrated the database: pending=%v err=%v", pending, err)
	}
}

func TestSetupCodeCommandReadsItsArgumentsBeforeTheDatabase(t *testing.T) {
	t.Parallel()

	config := db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "absent", "never-opened.db")}
	err := RunSetupCodeCommand(config, services.RegistrationModeFirstOwner, setupCodeTestKey, []string{"extra"})
	if err == nil || err.Error() != setupCodeUsage {
		t.Fatalf("want the usage line, got %v", err)
	}
}

func TestSetupCodeCommandRefusesADatabaseTheServerWouldNotStartOn(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
	recordServerStart(t, databasePath, setupCodeTestKey)
	dropCLINormalizedEmailIndex(t, config)

	var output bytes.Buffer
	err := runSetupCodeCommand(config, "", services.RegistrationModeFirstOwner, setupCodeTestKey, nil, &output)
	if err == nil || !strings.HasPrefix(err.Error(), "schema check failed: ") || output.Len() != 0 {
		t.Fatalf("want the schema refusal and no code, got %v", err)
	}
}

// Without the server's recorded key the command cannot tell whether its own is
// the same one, so it prints no code.
func TestSetupCodeCommandRefusesWhenTheServersKeyCannotBeRead(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
	recordServerStart(t, databasePath, setupCodeTestKey)
	database, err := db.OpenDatabaseWithoutMigrations(config)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := database.Exec("ALTER TABLE app_state RENAME TO app_state_gone").Error; err != nil {
		t.Fatalf("rename the table: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	var output bytes.Buffer
	err = runSetupCodeCommand(config, "", services.RegistrationModeFirstOwner, setupCodeTestKey, nil, &output)
	if err == nil || !strings.Contains(err.Error(), "read the server's key epoch") || output.Len() != 0 {
		t.Fatalf("want a refusal and no code, got %v", err)
	}
}

func TestSetupCodeCommandRefusesADatabaseNoServerHasStartedOn(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "never-started.db")}
	if err := os.WriteFile(config.SQLitePath, nil, 0o600); err != nil {
		t.Fatalf("create the empty database file: %v", err)
	}
	err := runSetupCodeCommand(config, "", services.RegistrationModeFirstOwner, setupCodeTestKey, nil, &output)
	if err == nil || !strings.Contains(err.Error(), "start the server once") || output.Len() != 0 {
		t.Fatalf("want a refusal that says to start the server, got %v", err)
	}
	if pending, err := db.MigrationsPending(config); err == nil && !pending {
		t.Fatal("the refused command migrated the database")
	}
}
