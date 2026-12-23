package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ASVS V11.2.3: the first account turns a new server into an existing one, which
// a weak key no longer stops. `users create` therefore refuses where the server
// would, and only on the first account.
func TestASVS_V11_2_3_UsersCreateDoesNotPassAWeakKeyForANewServer(t *testing.T) {
	t.Parallel()

	refusal := errors.New("SECRET_KEY is weak")
	weakKey := func() error { return refusal }
	databasePath := createCLIUsersDatabase(t)
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
	fencePath := armOperatorFence(t, databasePath)
	create := func(email string, key func() error) error {
		return runUsersCommandIn(config, localSignInOn, key, []string{"create", email}, fencePath, strings.NewReader("StrongPass1\n"), &bytes.Buffer{})
	}
	accounts := func() int64 {
		t.Helper()
		database, err := db.OpenDatabase(config)
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		sqlDB, err := database.DB()
		if err != nil {
			t.Fatalf("sql db: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()
		var count int64
		if err := database.Model(&models.User{}).Count(&count).Error; err != nil {
			t.Fatalf("count users: %v", err)
		}
		return count
	}

	if err := create("first@example.com", weakKey); !errors.Is(err, refusal) {
		t.Fatalf("want the key refusal, got %v", err)
	}
	if got := accounts(); got != 0 {
		t.Fatalf("the refused command created %d account(s)", got)
	}
	if err := create("first@example.com", strongKey); err != nil {
		t.Fatalf("create with an accepted key: %v", err)
	}
	if err := create("second@example.com", weakKey); err != nil {
		t.Fatalf("an existing server must take a further owner whatever its key: %v", err)
	}
	if got := accounts(); got != 2 {
		t.Fatalf("got %d accounts, want 2", got)
	}
}

func TestUsersCreateStopsWhenItCannotTellWhetherTheServerIsNew(t *testing.T) {
	t.Parallel()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: createCLIUsersDatabase(t)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := refuseCreateOnNewServer(db.NewRepositories(database), strongKey); err == nil || !strings.Contains(err.Error(), "whether this server is new") {
		t.Fatalf("a failed check must stop the command, got %v", err)
	}
}
