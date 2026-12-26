package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

func openFailedCommitDatabase(t *testing.T) (*gorm.DB, *sql.DB) {
	t.Helper()
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "failed-commit.db")))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return database, pool
}

// SQLite keeps the transaction open when its COMMIT fails. An ordinary
// repository write must not hand its connection on like that.
func TestAFailedCommitOutsideADayWriteLeavesNoOpenTransaction(t *testing.T) {
	database, pool := openFailedCommitDatabase(t)
	// One connection, so every later statement gets the one that failed.
	pool.SetMaxOpenConns(1)

	ctx := context.Background()
	userID := createDailyLogTestUser(t, database, "failed-commit@example.com")
	users := NewRepositories(database).Users
	if err := users.UpdateReminderLeadDays(ctx, userID, 3); err != nil {
		t.Fatalf("store: %v", err)
	}
	// A deferred foreign key is checked by COMMIT alone.
	for _, statement := range []string{
		"CREATE TABLE commit_parent (id INTEGER PRIMARY KEY)",
		"CREATE TABLE commit_child (parent_id INTEGER REFERENCES commit_parent(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER fail_commit AFTER UPDATE OF reminder_lead_days ON users WHEN NEW.reminder_lead_days = 9 BEGIN INSERT INTO commit_child VALUES (1); END",
	} {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("prepare: %v", err)
		}
	}

	if err := users.UpdateReminderLeadDays(ctx, userID, 9); err == nil {
		t.Fatal("the commit was expected to fail")
	}
	stored, err := users.LoadSettingsByID(ctx, userID)
	if err != nil || stored.ReminderLeadDays != 3 {
		t.Fatalf("read after the failed commit: %d, %v; want 3", stored.ReminderLeadDays, err)
	}
	if err := users.UpdateReminderLeadDays(ctx, userID, 5); err != nil {
		t.Fatalf("write after the failed commit: %v", err)
	}
	if held := pool.Stats().InUse; held != 0 {
		t.Fatalf("%d connections still held", held)
	}
}

// A connection that will not roll back is closed, not handed on.
func TestAConnectionThatRefusesTheRollbackIsClosed(t *testing.T) {
	_, pool := openFailedCommitDatabase(t)
	connection, err := pool.Conn(context.Background())
	if err != nil {
		t.Fatalf("connection: %v", err)
	}
	before := pool.Stats().OpenConnections
	endFailedCommit(connection) // nothing is open here, so ROLLBACK fails
	if after := pool.Stats().OpenConnections; after != before-1 {
		t.Fatalf("%d connections open after, want %d", after, before-1)
	}
}

// A write that cannot begin gives back its connection and its turn.
func TestAWriteThatCannotBeginHoldsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cannot-begin.db")
	config := migratedSQLiteConfig(t, path)
	open := func() (*gorm.DB, *sql.DB) {
		database, err := OpenDatabase(config)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		pool, err := database.DB()
		if err != nil {
			t.Fatalf("pool: %v", err)
		}
		t.Cleanup(func() { _ = pool.Close() })
		pool.SetMaxOpenConns(1)
		if err := database.Exec("PRAGMA busy_timeout = 0").Error; err != nil {
			t.Fatalf("no waiting: %v", err)
		}
		return database, pool
	}
	database, pool := open()
	other, _ := open()

	held := other.Begin()
	if held.Error != nil {
		t.Fatalf("another process writes: %v", held.Error)
	}
	if err := database.Begin().Error; err == nil {
		t.Fatal("began beside another write")
	}
	if inUse := pool.Stats().InUse; inUse != 0 {
		t.Fatalf("%d connections still held", inUse)
	}
	if err := held.Rollback().Error; err != nil {
		t.Fatalf("end the other write: %v", err)
	}
	next := database.Begin()
	if next.Error != nil {
		t.Fatalf("the next write: %v", next.Error)
	}
	if err := next.Rollback().Error; err != nil {
		t.Fatalf("end the next write: %v", err)
	}
}
