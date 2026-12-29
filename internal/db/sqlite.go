package db

import (
	"fmt"
	"log"
	"os"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"gorm.io/gorm"
)

func openSQLiteConnection(dbPath string) (*gorm.DB, error) {
	file, hasOptions := sqliteFileOf(dbPath)
	if err := prepareSQLiteFiles(file, log.Printf); err != nil {
		return nil, err
	}
	// The driver splits at the first '?' only, so options already in DB_PATH are
	// continued with '&': a second '?' would lose the pragma behind it.
	separator := "?"
	if hasOptions {
		separator = "&"
		log.Printf("WARNING: DB_PATH contains a '?'. The database in use is %s: everything from the '?' on is read as options of the SQLite driver, not as a part of the file name. Set DB_PATH to that path, and include that file in your backups.", logsafe.EscapeControl(file))
	}

	// glebarez/modernc honors only the `_pragma=NAME(VALUE)` DSN form; the
	// mattn-style `_foreign_keys=on&_busy_timeout=5000` is silently ignored,
	// leaving foreign_keys OFF (ON DELETE CASCADE never fires for pooled CRUD
	// connections) and the journal in rollback mode. Use the `_pragma` form so
	// every connection in the pool enforces FKs, waits on a busy lock, and runs
	// in WAL. Regression: sqlite_pragma_test.go.
	//
	// `_txlock=immediate` makes every write transaction open with BEGIN
	// IMMEDIATE. Without it, GORM's deferred write transactions take a read
	// snapshot (the day upsert's SELECT) then upgrade to a write lock; under WAL
	// a concurrent writer turns that upgrade into SQLITE_BUSY_SNAPSHOT (extended
	// code 517), which SQLite fails IMMEDIATELY without invoking the busy handler
	// — so busy_timeout never engages and concurrent day writes surface as 500s.
	// BEGIN IMMEDIATE acquires the write lock up front, so contending writers
	// queue on busy_timeout instead. Regression: sqlite_concurrency_test.go.
	// That queue has no order, so writers of this process take turns before
	// they reach it (sqliteWriteTurn).
	//
	// `secure_delete(1)` overwrites deleted content with zeros. Without it a
	// clear-data or account deletion leaves the erased health records readable
	// in free pages and cell slack of the database file until something happens
	// to reuse them. Regression: TestSQLiteErasureLeavesNoRemnantInTheFile.
	dsn := dbPath + separator + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=secure_delete(1)&_txlock=immediate"
	database, err := gorm.Open(sqlite.Open(dsn), newGORMConfig(os.Stdout))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Cap the connection pool for SQLite. WAL mode supports concurrent reads
	// but has a single writer; an unbounded pool causes unnecessary writer
	// contention and goroutine churn. 4 conns cover the typical single-user
	// workload with headroom for background tasks.
	sqlDB, err := database.DB()
	if err != nil {
		return nil, fmt.Errorf("get sqlite sql.DB: %w", err) // codecov:ignore -- database.DB() does not fail after a successful gorm.Open
	}
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(4)
	sqlDB.SetConnMaxLifetime(time.Hour)
	takeSQLiteTurns(database, sqlDB)

	return database, nil
}
