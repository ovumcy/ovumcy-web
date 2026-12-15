package db

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"
)

// forEachLedgerEngine runs fn against a fresh SQLite file and, where docker
// runs, a fresh Postgres database, handing it a Config both can open.
func forEachLedgerEngine(t *testing.T, fn func(t *testing.T, config Config)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		fn(t, Config{Driver: DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "ledger.db")})
	})
	t.Run("postgres", func(t *testing.T) {
		fn(t, startPostgresTestConfig(t))
	})
}

func openLedgerDatabase(t *testing.T, config Config) *gorm.DB {
	t.Helper()
	database, err := OpenDatabase(config)
	if err != nil {
		t.Fatalf("open %s: %v", config.Driver, err)
	}
	t.Cleanup(func() { closeForLedgerTest(database) })
	return database
}

func closeForLedgerTest(database *gorm.DB) {
	if sqlDB, err := database.DB(); err == nil {
		_ = sqlDB.Close()
	}
}

func recordedChecksums(t *testing.T, database *gorm.DB) map[string]*string {
	t.Helper()
	var rows []recordedMigrationChecksum
	if err := database.Raw(`SELECT version, checksum FROM schema_migrations`).Scan(&rows).Error; err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	checksums := make(map[string]*string, len(rows))
	for _, row := range rows {
		checksums[row.Version] = row.Checksum
	}
	return checksums
}

func requireLedgerMatchesShippedMigrations(t *testing.T, database *gorm.DB, driver Driver) {
	t.Helper()
	migrations, err := loadEmbeddedMigrations(driver)
	if err != nil {
		t.Fatalf("load embedded migrations: %v", err)
	}
	checksums := recordedChecksums(t, database)
	if len(checksums) != len(migrations) {
		t.Fatalf("expected %d ledger rows, got %d", len(migrations), len(checksums))
	}
	for _, migration := range migrations {
		recorded, ok := checksums[migration.Version]
		if !ok || recorded == nil || *recorded != migration.Checksum() {
			t.Fatalf("migration %s: expected checksum %s recorded, got %v", migration.Version, migration.Checksum(), recorded)
		}
	}
}

func TestMigrationLedgerRecordsTheShippedChecksumOfEveryMigration(t *testing.T) {
	forEachLedgerEngine(t, func(t *testing.T, config Config) {
		requireLedgerMatchesShippedMigrations(t, openLedgerDatabase(t, config), config.Driver)
	})
}

// TestMigrationLedgerWithoutAChecksumColumnUpgradesInPlace: an install migrated
// by a release before the checksum column boots on this one — the column is
// added, every shipped row gets the shipped checksum, and nothing re-applies.
func TestMigrationLedgerWithoutAChecksumColumnUpgradesInPlace(t *testing.T) {
	forEachLedgerEngine(t, func(t *testing.T, config Config) {
		legacy := openLedgerDatabase(t, config)
		if err := legacy.Exec(`ALTER TABLE schema_migrations DROP COLUMN checksum`).Error; err != nil {
			t.Fatalf("shape a pre-checksum ledger: %v", err)
		}
		if legacy.Migrator().HasColumn("schema_migrations", "checksum") {
			t.Fatal("precondition: the ledger still has its checksum column")
		}
		closeForLedgerTest(legacy)

		database, report, err := OpenDatabaseReporting(config)
		if err != nil {
			t.Fatalf("upgrade boot: %v", err)
		}
		t.Cleanup(func() { closeForLedgerTest(database) })
		if report.Applied != 0 {
			t.Fatalf("expected the upgrade to re-apply nothing, applied %d", report.Applied)
		}
		requireLedgerMatchesShippedMigrations(t, database, config.Driver)
	})
}

// TestMigrationLedgerRefusesAnAppliedMigrationWithOtherContent: a ledger row
// whose checksum names other content than the shipped file ends the boot and
// changes nothing.
func TestMigrationLedgerRefusesAnAppliedMigrationWithOtherContent(t *testing.T) {
	forEachLedgerEngine(t, func(t *testing.T, config Config) {
		database := openLedgerDatabase(t, config)
		const foreign = "0000000000000000000000000000000000000000000000000000000000000000"
		if err := database.Exec(`UPDATE schema_migrations SET checksum = ? WHERE version = ?`, foreign, "001").Error; err != nil {
			t.Fatalf("tamper ledger: %v", err)
		}
		closeForLedgerTest(database)

		reopened, err := OpenDatabase(config)
		if err == nil {
			closeForLedgerTest(reopened)
			t.Fatal("expected the boot to refuse a migration recorded with other content")
		}
		if !strings.Contains(err.Error(), "migration 001 is recorded as applied with checksum "+foreign) {
			t.Fatalf("expected the refusal to name the migration and its recorded checksum, got %v", err)
		}

		inspect, err := OpenDatabaseWithoutMigrations(config)
		if err != nil {
			t.Fatalf("open without migrations: %v", err)
		}
		t.Cleanup(func() { closeForLedgerTest(inspect) })
		if got := recordedChecksums(t, inspect)["001"]; got == nil || *got != foreign {
			t.Fatalf("expected the refused boot to leave the ledger as it was, got %v", got)
		}
	})
}

// TestMigrationLedgerConcurrentBootsApplyEachMigrationOnce: two processes
// starting against one empty database both boot, and the ledger holds each
// shipped migration exactly once.
func TestMigrationLedgerConcurrentBootsApplyEachMigrationOnce(t *testing.T) {
	forEachLedgerEngine(t, func(t *testing.T, config Config) {
		// The database exists before either instance starts, as in a deployment;
		// the concurrent first open of a missing SQLite file (its switch to WAL)
		// is not the runner's to serialize.
		existing, err := OpenDatabaseWithoutMigrations(config)
		if err != nil {
			t.Fatalf("create database: %v", err)
		}
		closeForLedgerTest(existing)

		const boots = 3
		var wg sync.WaitGroup
		errs := make([]error, boots)
		reports := make([]MigrationReport, boots)
		for i := range boots {
			wg.Go(func() {
				database, report, err := OpenDatabaseReporting(config)
				if err == nil {
					closeForLedgerTest(database)
				}
				errs[i], reports[i] = err, report
			})
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("expected every concurrent boot to succeed: %v", err)
		}
		total := 0
		for _, report := range reports {
			total += report.Applied
		}
		migrations, err := loadEmbeddedMigrations(config.Driver)
		if err != nil {
			t.Fatalf("load embedded migrations: %v", err)
		}
		if total != len(migrations) {
			t.Fatalf("expected the boots to apply %d migrations between them, applied %d", len(migrations), total)
		}
		requireLedgerMatchesShippedMigrations(t, openLedgerDatabase(t, config), config.Driver)
	})
}

func TestMigrationChecksumReadsCRLFAsLF(t *testing.T) {
	lf := embeddedMigration{SQL: "CREATE TABLE t (id INTEGER);\nSELECT 1;\n"}
	crlf := embeddedMigration{SQL: "CREATE TABLE t (id INTEGER);\r\nSELECT 1;\r\n"}
	if lf.Checksum() != crlf.Checksum() {
		t.Fatal("expected a CRLF checkout of a migration to hash like the LF release file")
	}
	if lf.Checksum() == (embeddedMigration{SQL: "CREATE TABLE t (id TEXT);\nSELECT 1;\n"}).Checksum() {
		t.Fatal("expected different content to hash differently")
	}
}
