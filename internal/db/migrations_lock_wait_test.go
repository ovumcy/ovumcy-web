package db

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// TestMigrationWorkGivesUpWaitingForALockAnotherProcessKeeps: migration work
// that meets a lock nobody releases ends with a refusal that says so, leaves
// nothing of its step behind, and runs once the lock is free.
func TestMigrationWorkGivesUpWaitingForALockAnotherProcessKeeps(t *testing.T) {
	const wait = 300 * time.Millisecond
	cases := []struct {
		name   string
		driver Driver
		hold   string
	}{
		{name: "sqlite write lock", driver: DriverSQLite, hold: `UPDATE schema_migrations SET name = name`},
		{name: "postgres migration lock", driver: DriverPostgres, hold: fmt.Sprintf(`SELECT pg_advisory_xact_lock(%d)`, migrationAdvisoryLockKey)},
		// What a running pg_dump holds on every table it reads.
		{name: "postgres table lock", driver: DriverPostgres, hold: `LOCK TABLE users IN ACCESS SHARE MODE`},
	}
	forEachLedgerEngine(t, func(t *testing.T, config Config) {
		waiting := openLedgerDatabase(t, config)
		for _, tc := range cases {
			if tc.driver != config.Driver {
				continue
			}
			step := func(tx *gorm.DB) error {
				if err := tx.Exec(`CREATE TABLE lock_wait_probe (id INTEGER)`).Error; err != nil {
					return err
				}
				return tx.Exec(`ALTER TABLE users ADD COLUMN lock_wait_probe INTEGER`).Error
			}

			other := openLedgerDatabase(t, config).Begin()
			if err := other.Exec(tc.hold).Error; err != nil {
				t.Fatalf("%s: take the lock: %v", tc.name, err)
			}
			answer := make(chan error, 1)
			go func() { answer <- inMigrationLockWithin(waiting, wait, step) }()
			var err error
			select {
			case err = <-answer:
			case <-time.After(30 * time.Second):
				other.Rollback()
				t.Fatalf("%s: still waiting long after the limit, then answered %v", tc.name, <-answer)
			}
			other.Rollback()

			if err == nil || !strings.Contains(err.Error(), "waiting for a database lock that another process holds") {
				t.Fatalf("%s: expected a refusal naming the held lock, got %v", tc.name, err)
			}
			if waiting.Migrator().HasTable("lock_wait_probe") || waiting.Migrator().HasColumn("users", "lock_wait_probe") {
				t.Fatalf("%s: the refused step left part of itself behind", tc.name)
			}

			if err := inMigrationLockWithin(waiting, wait, step); err != nil {
				t.Fatalf("%s: the step must run once the lock is free: %v", tc.name, err)
			}
			for _, undo := range []string{`DROP TABLE lock_wait_probe`, `ALTER TABLE users DROP COLUMN lock_wait_probe`} {
				if err := waiting.Exec(undo).Error; err != nil {
					t.Fatalf("%s: %s: %v", tc.name, undo, err)
				}
			}
		}
	})
}

// TestMigrationsPendingGivesUpOnALockedLedger: the question a command asks
// before it opens the database has the same limit, and a held lock is not
// reported as a wrong database.
func TestMigrationsPendingGivesUpOnALockedLedger(t *testing.T) {
	config := startPostgresTestConfig(t)
	other := openLedgerDatabase(t, config).Begin()
	t.Cleanup(func() { other.Rollback() })
	if err := other.Exec(`LOCK TABLE schema_migrations IN ACCESS EXCLUSIVE MODE`).Error; err != nil {
		t.Fatalf("lock the ledger: %v", err)
	}
	answer := make(chan error, 1)
	go func() {
		_, err := migrationsPendingWithin(config, 300*time.Millisecond)
		answer <- err
	}()
	select {
	case err := <-answer:
		if err == nil || !strings.Contains(err.Error(), "waiting for a database lock that another process holds") || strings.Contains(err.Error(), "may not be the Ovumcy database") {
			t.Fatalf("expected a refusal naming the held lock, got %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("still waiting long after the limit")
	}
	other.Rollback()
	if pending, err := migrationsPendingWithin(config, 300*time.Millisecond); err != nil || pending {
		t.Fatalf("once the ledger is free: pending = %t, err = %v", pending, err)
	}
}

// TestMigrationLockWaitIsSetForTheStepOnly: the shipped limit reaches
// PostgreSQL, a stricter one of the operator's stays, and no other work of the
// connection inherits it.
func TestMigrationLockWaitIsSetForTheStepOnly(t *testing.T) {
	database := openLedgerDatabase(t, startPostgresTestConfig(t))
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	pool.SetMaxOpenConns(1)

	for _, tc := range []struct{ configured, inStep string }{
		{configured: "0", inStep: "2min"},
		{configured: "1h", inStep: "2min"},
		{configured: "5s", inStep: "5s"},
	} {
		if err := database.Exec(`SET lock_timeout = '` + tc.configured + `'`).Error; err != nil {
			t.Fatalf("configure %s: %v", tc.configured, err)
		}
		var inStep, after string
		if err := inMigrationLock(database, func(tx *gorm.DB) error {
			return tx.Raw(`SHOW lock_timeout`).Scan(&inStep).Error
		}); err != nil {
			t.Fatalf("configured %s: %v", tc.configured, err)
		}
		if err := database.Raw(`SHOW lock_timeout`).Scan(&after).Error; err != nil {
			t.Fatalf("configured %s: read it back: %v", tc.configured, err)
		}
		if inStep != tc.inStep || after != tc.configured {
			t.Errorf("configured %s: in the step %q, want %q; after it %q, want it unchanged", tc.configured, inStep, tc.inStep, after)
		}
	}
}
