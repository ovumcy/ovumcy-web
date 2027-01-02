package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// TestAnErasureAndAJournalRowNeverLeaveTheErasedID runs an erasure and the
// journal row of a command on the same account side by side, on a PostgreSQL
// server whose operator set REPEATABLE READ as the default. Whichever comes
// second waits for the first, both succeed, and the row names no account.
//
// SQLite admits one writer at a time, so the two cannot overlap there.
func TestAnErasureAndAJournalRowNeverLeaveTheErasedID(t *testing.T) {
	connect := startRepeatableReadPostgres(t)

	ctx := context.Background()
	record := func(database *gorm.DB, account models.User) error {
		return NewOperatorActionRepository(database).RecordUnlessErased(ctx, models.OperatorAction{
			OccurredAt: time.Now(), Command: "reset-password", TargetUserID: &account.ID, Outcome: models.OperatorActionOutcomeOK,
		})
	}
	eraseAsOperator := func(database *gorm.DB, account models.User) error {
		return NewUserRepository(database).DeleteAccountAndRelatedData(ctx, shownAccountOf(account))
	}
	eraseAsOwner := func(database *gorm.DB, account models.User) error {
		return NewUserRepository(database).DeleteAccountFromAuthSessionVersion(ctx, account.ID, account.AuthSessionVersion)
	}

	for _, testCase := range []struct {
		name          string
		first, second func(database *gorm.DB, account models.User) error
		// pause holds first right before its last write.
		pause func(database *gorm.DB, hold func(*gorm.DB)) error
	}{
		{"the operator's erasure waits for the row", record, eraseAsOperator, pauseBeforeJournalRow},
		{"the owner's erasure waits for the row", record, eraseAsOwner, pauseBeforeJournalRow},
		{"the row waits for the operator's erasure", eraseAsOperator, record, pauseBeforeAccountDelete},
		{"the row waits for the owner's erasure", eraseAsOwner, record, pauseBeforeAccountDelete},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			database := connect(t)
			requireNoErr(t, database.Exec(`DELETE FROM operator_actions`).Error, "empty the journal")
			account := models.User{Email: "erased@example.com", Role: models.RoleOwner, AuthSessionVersion: 1, CreatedAt: time.Now().UTC()}
			requireNoErr(t, database.Create(&account).Error, "create the account")
			requireNoErr(t, database.First(&account, account.ID).Error, "read the account as stored")

			firstErr, secondErr := secondWaitsForFirst(t, connect, testCase.pause,
				func(database *gorm.DB) error { return testCase.first(database, account) },
				func(database *gorm.DB) error { return testCase.second(database, account) })
			requireNoErr(t, firstErr, "first write")
			requireNoErr(t, secondErr, "second write")
			var rows []models.OperatorAction
			requireNoErr(t, database.Find(&rows).Error, "read the journal")
			if len(rows) != 1 || rows[0].TargetUserID != nil {
				t.Errorf("journal = %+v, want one row without an account", rows)
			}
			if left := countWhere(t, database, &models.User{}, "id = ?", account.ID); left != 0 {
				t.Errorf("the account is still stored")
			}
		})
	}
}

// startRepeatableReadPostgres starts a migrated PostgreSQL server whose operator
// set REPEATABLE READ as the default, and returns what opens a connection to it.
func startRepeatableReadPostgres(t *testing.T) func(t *testing.T) *gorm.DB {
	t.Helper()
	config := startPostgresTestConfig(t)
	migrated, err := OpenDatabase(config)
	requireNoErr(t, err, "migrate")
	requireNoErr(t, migrated.Exec(`ALTER DATABASE ovumcy_test SET default_transaction_isolation = 'repeatable read'`).Error, "set the operator's default")
	closeForMigrationReplay(t, migrated)

	return func(t *testing.T) *gorm.DB {
		t.Helper()
		database, err := openPostgresConnection(config.PostgresURL)
		requireNoErr(t, err, "connect")
		t.Cleanup(func() { closeForMigrationReplay(t, database) })
		var level string
		requireNoErr(t, database.Raw(`SHOW default_transaction_isolation`).Scan(&level).Error, "read the default level")
		if level != "repeatable read" {
			t.Fatalf("default level = %q, want the operator's repeatable read", level)
		}
		return database
	}
}

// secondWaitsForFirst runs two writes side by side, each on a connection of its
// own. pause holds first inside its transaction until second waits for a lock.
func secondWaitsForFirst(
	t *testing.T,
	connect func(*testing.T) *gorm.DB,
	pause func(database *gorm.DB, hold func(*gorm.DB)) error,
	first, second func(database *gorm.DB) error,
) (firstErr, secondErr error) {
	t.Helper()
	database, paused := connect(t), connect(t)
	reached, release := make(chan struct{}), make(chan struct{})
	requireNoErr(t, pause(paused, func(tx *gorm.DB) {
		close(reached)
		select {
		case <-release:
		case <-time.After(time.Minute):
			_ = tx.AddError(errors.New("never released"))
		}
	}), "arm the pause")

	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() { firstDone <- first(paused) }()
	select {
	case <-reached:
	case err := <-firstDone:
		t.Fatalf("the first write ended before its pause: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the first write never reached its pause")
	}
	go func() { secondDone <- second(database) }()
	waitForALockWaiter(t, database)
	close(release)
	return <-firstDone, <-secondDone
}

func pauseBeforeJournalRow(database *gorm.DB, hold func(*gorm.DB)) error {
	return database.Callback().Create().Before("gorm:create").Register("pause_journal_row", func(tx *gorm.DB) {
		if tx.Statement.Table == (models.OperatorAction{}).TableName() {
			hold(tx)
		}
	})
}

func pauseBeforeAccountDelete(database *gorm.DB, hold func(*gorm.DB)) error {
	return database.Callback().Delete().Before("gorm:delete").Register("pause_account_delete", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			hold(tx)
		}
	})
}

// waitForALockWaiter returns once a statement on the server waits for a lock.
func waitForALockWaiter(t *testing.T, database *gorm.DB) {
	t.Helper()
	var waiting int64
	for deadline := time.Now().Add(30 * time.Second); waiting == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the second write never waited for the first")
		}
		requireNoErr(t, database.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting).Error, "read pg_stat_activity")
	}
}
