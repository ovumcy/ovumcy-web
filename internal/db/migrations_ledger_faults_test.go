package db

import (
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"
)

// failStatementsContaining makes every statement on database whose SQL holds
// fragment fail with injected for its first times runs (every run when times
// is negative), before it reaches the driver.
func failStatementsContaining(t *testing.T, database *gorm.DB, fragment string, injected error, times int) {
	t.Helper()
	fail := func(tx *gorm.DB) {
		if times != 0 && strings.Contains(tx.Statement.SQL.String(), fragment) {
			times--
			_ = tx.AddError(injected)
		}
	}
	if err := database.Callback().Raw().Before("gorm:raw").Register("ledger_fault_raw", fail); err != nil {
		t.Fatalf("register raw fault: %v", err)
	}
	if err := database.Callback().Row().Before("gorm:row").Register("ledger_fault_row", fail); err != nil {
		t.Fatalf("register row fault: %v", err)
	}
}

// TestMigrationLedgerSurfacesEveryFailedStatement: a ledger statement that
// fails ends the step with an error naming what it was doing, and a busy
// SQLite answer is waited out rather than ending the boot.
func TestMigrationLedgerSurfacesEveryFailedStatement(t *testing.T) {
	forEachLedgerEngine(t, func(t *testing.T, config Config) {
		closeForLedgerTest(openLedgerDatabase(t, config))
		migrations, err := loadEmbeddedMigrations(config.Driver)
		if err != nil || len(migrations) == 0 || migrations[0].Version != "001" {
			t.Fatalf("load embedded migrations: %v", err)
		}
		first := migrations[0]
		injected := errors.New("injected failure")
		const foreign = "0000000000000000000000000000000000000000000000000000000000000000"

		cases := []struct {
			name     string
			postgres bool
			prepare  string
			fragment string
			fault    error
			times    int
			run      func(*gorm.DB) error
			want     string
		}{
			{
				name: "advisory lock", postgres: true, fragment: "pg_advisory_xact_lock", fault: injected, times: -1,
				run:  func(d *gorm.DB) error { return ensureSchemaMigrationsTable(d, migrations) },
				want: "take migration lock",
			},
			{
				name: "limit on the lock wait", postgres: true, fragment: "set_config('lock_timeout'", fault: injected, times: -1,
				run:  func(d *gorm.DB) error { return ensureSchemaMigrationsTable(d, migrations) },
				want: "limit the wait for a migration lock",
			},
			{
				// Matched whole: the search for rows without a checksum, which
				// runs before it, starts with the same words.
				name: "load applied versions",
				run: func(d *gorm.DB) error {
					if err := d.Callback().Row().Before("gorm:row").Register("ledger_fault_versions", func(tx *gorm.DB) {
						if tx.Statement.SQL.String() == `SELECT version FROM schema_migrations` {
							_ = tx.AddError(injected)
						}
					}); err != nil {
						return err
					}
					return applyEmbeddedMigrations(d, config.Driver, nil)
				},
				want: "load applied migration versions",
			},
			{
				name: "busy is waited out", fragment: "CREATE TABLE IF NOT EXISTS schema_migrations",
				fault: errors.New("database is locked"), times: 1,
				run: func(d *gorm.DB) error { return ensureSchemaMigrationsTable(d, migrations) },
			},
			{
				name: "create ledger", fragment: "CREATE TABLE IF NOT EXISTS schema_migrations", fault: injected, times: -1,
				run:  func(d *gorm.DB) error { return ensureSchemaMigrationsTable(d, migrations) },
				want: "create schema_migrations table",
			},
			{
				name:     "record a missing checksum",
				prepare:  `UPDATE schema_migrations SET checksum = NULL WHERE version = '001'`,
				fragment: "UPDATE schema_migrations SET checksum", fault: injected, times: -1,
				run:  func(d *gorm.DB) error { return ensureSchemaMigrationsTable(d, migrations) },
				want: "record checksum of migration " + first.Name,
			},
			{
				name: "load checksums", fragment: "SELECT version, checksum FROM schema_migrations", fault: injected, times: -1,
				run:  func(d *gorm.DB) error { return refuseAnAppliedMigrationWhoseContentChanged(d, migrations) },
				want: "load applied migration checksums",
			},
			{
				name: "recheck under the lock", fragment: "SELECT version, checksum FROM schema_migrations", fault: injected, times: -1,
				run: func(d *gorm.DB) error {
					_, err := migrationRecordedMeanwhile(d, first)
					return err
				},
				want: "recheck migration " + first.Name,
			},
			{
				name:     "load rows without a checksum",
				fragment: "WHERE checksum IS NULL", fault: injected, times: -1,
				run:  func(d *gorm.DB) error { return ensureSchemaMigrationsTable(d, migrations) },
				want: "load schema_migrations rows without a checksum",
			},
			{
				// A row a newer release recorded and this one does not ship keeps
				// its empty checksum: there is no content here to record or compare.
				name:    "a version this binary does not ship",
				prepare: `INSERT INTO schema_migrations (version, name) VALUES ('999', '999_future.sql')`,
				run: func(d *gorm.DB) error {
					if err := ensureSchemaMigrationsTable(d, migrations); err != nil {
						return err
					}
					if got := recordedChecksums(t, d)["999"]; got != nil {
						return errors.New("a checksum was recorded for a migration this binary does not ship")
					}
					return refuseAnAppliedMigrationWhoseContentChanged(d, migrations)
				},
			},
			{
				name:    "recorded meanwhile with other content",
				prepare: `UPDATE schema_migrations SET checksum = '` + foreign + `' WHERE version = '001'`,
				run: func(d *gorm.DB) error {
					recorded, err := migrationRecordedMeanwhile(d, first)
					if !recorded {
						return errors.New("the recorded row was not reported")
					}
					return err
				},
				want: "migration 001 is recorded as applied with checksum " + foreign,
			},
			{
				name:     "add the checksum column",
				prepare:  `ALTER TABLE schema_migrations DROP COLUMN checksum`,
				fragment: "ADD COLUMN checksum", fault: injected, times: -1,
				run:  func(d *gorm.DB) error { return ensureSchemaMigrationsTable(d, migrations) },
				want: "add schema_migrations checksum column",
			},
		}
		for _, tc := range cases {
			if tc.postgres && config.Driver != DriverPostgres {
				continue
			}
			database, err := OpenDatabaseWithoutMigrations(config)
			if err != nil {
				t.Fatalf("%s: open: %v", tc.name, err)
			}
			if tc.prepare != "" {
				if err := database.Exec(tc.prepare).Error; err != nil {
					t.Fatalf("%s: prepare: %v", tc.name, err)
				}
			}
			if tc.fragment != "" {
				failStatementsContaining(t, database, tc.fragment, tc.fault, tc.times)
			}
			err = tc.run(database)
			closeForLedgerTest(database)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("%s: expected success, got %v", tc.name, err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("%s: expected an error naming %q, got %v", tc.name, tc.want, err)
			}
		}
	})
}
