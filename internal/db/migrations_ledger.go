package db

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// migrationAdvisoryLockKey is the Postgres advisory lock every migration
// transaction takes first ("ovumcy" in ASCII). SQLite needs no key: its write
// transactions open with BEGIN IMMEDIATE (`_txlock=immediate`), which already
// holds the database-wide write lock from the first statement.
const migrationAdvisoryLockKey int64 = 0x6f76756d6379

// Checksum is the SHA-256 of the migration file as shipped, with CRLF read as
// LF so a checkout that converted line endings hashes the same as the release.
func (migration embeddedMigration) Checksum() string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(migration.SQL, "\r\n", "\n")))
	return hex.EncodeToString(sum[:])
}

// migrationLockWait bounds how long migration work waits for a lock another
// process holds; on Postgres each lock a step asks for gets the whole wait. It
// bounds the waiting only: a step that has its locks runs as long as it needs,
// and no request, restore or export runs under it.
//
// The peers worth waiting for hold their locks for far less. Another boot holds
// them for one migration at a time, an application request for one transaction.
// A backup can hold table locks for longer; the refusal then costs a restart,
// never data. On SQLite busy_timeout alone (5 s) is not enough: its busy handler
// is not fair, so a boot can lose every race to a peer working through a long
// migration chain.
const migrationLockWait = 2 * time.Minute

// postgresLockNotAvailable is the SQLSTATE of a wait that lock_timeout ended.
const postgresLockNotAvailable = "55P03"

// inMigrationLock runs fn in one transaction that holds the migration lock,
// serializing migration work across processes: two instances booting against
// one database apply each migration once, the second finding it recorded once
// the first commits. The lock is released at commit or rollback. fn may run
// more than once on SQLite and must be idempotent against its own rollback.
func inMigrationLock(database *gorm.DB, fn func(tx *gorm.DB) error) error {
	return inMigrationLockWithin(database, migrationLockWait, fn)
}

func inMigrationLockWithin(database *gorm.DB, wait time.Duration, fn func(tx *gorm.DB) error) error {
	started := time.Now()
	for {
		err := database.Transaction(func(tx *gorm.DB) error {
			if tx.Name() == string(DriverPostgres) {
				if err := limitPostgresLockWait(tx, wait); err != nil {
					return err
				}
				if err := tx.Exec(`SELECT pg_advisory_xact_lock(?)`, migrationAdvisoryLockKey).Error; err != nil {
					return fmt.Errorf("take migration lock: %w", err)
				}
			}
			return fn(tx)
		})
		switch {
		case isPostgresLockTimeout(err), isSQLiteBusy(err) && time.Since(started) > wait:
			return fmt.Errorf(
				"gave up waiting for a database lock that another process holds: another Ovumcy start or command, a backup job, or a database session left open. This step was rolled back and wrote nothing; migrations recorded before it stay applied. Let that process finish or end it, then try again: %w",
				err,
			)
		case !isSQLiteBusy(err):
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// limitPostgresLockWait bounds every lock wait of this transaction, the table
// locks of a migration's own statements included. A stricter lock_timeout the
// operator set for the role or the connection stays in force.
func limitPostgresLockWait(tx *gorm.DB, wait time.Duration) error {
	milliseconds := wait.Milliseconds()
	if err := tx.Exec(
		`SELECT set_config('lock_timeout', CAST(? AS text), true) FROM pg_settings WHERE name = 'lock_timeout' AND CAST(setting AS bigint) NOT BETWEEN 1 AND ?`,
		strconv.FormatInt(milliseconds, 10), milliseconds,
	).Error; err != nil {
		return fmt.Errorf("limit the wait for a migration lock: %w", err)
	}
	return nil
}

func isPostgresLockTimeout(err error) bool {
	var postgresError *pgconn.PgError
	return errors.As(err, &postgresError) && postgresError.Code == postgresLockNotAvailable
}

// ensureSchemaMigrationsTable creates the ledger, adds the checksum column to
// a ledger written before it existed, and records the shipped checksum on every
// row that has none — the rows an older binary wrote. Those rows are trusted on
// first sight: no earlier content was ever recorded to compare them with.
func ensureSchemaMigrationsTable(database *gorm.DB, migrations []embeddedMigration) error {
	return inMigrationLock(database, func(tx *gorm.DB) error {
		const createTableSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
  version TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  checksum TEXT
);`
		if err := tx.Exec(createTableSQL).Error; err != nil {
			return fmt.Errorf("create schema_migrations table: %w", err)
		}
		if !tx.Migrator().HasColumn("schema_migrations", "checksum") {
			if err := tx.Exec(`ALTER TABLE schema_migrations ADD COLUMN checksum TEXT`).Error; err != nil {
				return fmt.Errorf("add schema_migrations checksum column: %w", err)
			}
		}
		var unrecorded []string
		if err := tx.Raw(`SELECT version FROM schema_migrations WHERE checksum IS NULL OR checksum = ''`).Scan(&unrecorded).Error; err != nil {
			return fmt.Errorf("load schema_migrations rows without a checksum: %w", err)
		}
		if len(unrecorded) == 0 {
			return nil
		}
		byVersion := migrationsByVersion(migrations)
		for _, version := range unrecorded {
			migration, shipped := byVersion[version]
			if !shipped {
				continue
			}
			if err := tx.Exec(
				`UPDATE schema_migrations SET checksum = ? WHERE version = ? AND (checksum IS NULL OR checksum = '')`,
				migration.Checksum(), version,
			).Error; err != nil {
				return fmt.Errorf("record checksum of migration %s: %w", migration.Name, err)
			}
		}
		return nil
	})
}

func migrationsByVersion(migrations []embeddedMigration) map[string]embeddedMigration {
	byVersion := make(map[string]embeddedMigration, len(migrations))
	for _, migration := range migrations {
		byVersion[migration.Version] = migration
	}
	return byVersion
}

type recordedMigrationChecksum struct {
	Version  string  `gorm:"column:version"`
	Checksum *string `gorm:"column:checksum"`
}

// refuseAnAppliedMigrationWhoseContentChanged stops the boot when a migration
// this binary ships is recorded as applied with different content: the schema
// on disk came from another file under the same version, so the migrations
// after it would build on a schema none of them was written for.
func refuseAnAppliedMigrationWhoseContentChanged(database *gorm.DB, migrations []embeddedMigration) error {
	var rows []recordedMigrationChecksum
	if err := database.Raw(`SELECT version, checksum FROM schema_migrations`).Scan(&rows).Error; err != nil {
		return fmt.Errorf("load applied migration checksums: %w", err)
	}
	byVersion := migrationsByVersion(migrations)
	for _, row := range rows {
		migration, shipped := byVersion[row.Version]
		if !shipped || row.Checksum == nil {
			continue
		}
		if err := refuseChecksumMismatch(migration, *row.Checksum); err != nil {
			return err
		}
	}
	return nil
}

func refuseChecksumMismatch(migration embeddedMigration, recorded string) error {
	if recorded == "" || recorded == migration.Checksum() {
		return nil
	}
	return fmt.Errorf(
		"refusing to start: migration %s is recorded as applied with checksum %s, but the %s this binary ships has checksum %s, so the database schema was built from different migration content than this release expects. Nothing was executed and the database is unchanged; start the release that applied it, or restore from a backup taken with this release's own migrations",
		migration.Version, recorded, migration.Name, migration.Checksum(),
	)
}

// migrationRecordedMeanwhile reports whether another process recorded the
// migration between this boot's ledger read and its lock, refusing when that
// record names other content.
func migrationRecordedMeanwhile(tx *gorm.DB, migration embeddedMigration) (bool, error) {
	var rows []recordedMigrationChecksum
	if err := tx.Raw(`SELECT version, checksum FROM schema_migrations WHERE version = ?`, migration.Version).Scan(&rows).Error; err != nil {
		return false, fmt.Errorf("recheck migration %s: %w", migration.Name, err)
	}
	if len(rows) == 0 {
		return false, nil
	}
	if rows[0].Checksum != nil {
		if err := refuseChecksumMismatch(migration, *rows[0].Checksum); err != nil {
			return true, err
		}
	}
	return true, nil
}
