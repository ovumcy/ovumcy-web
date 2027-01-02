package db

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"gorm.io/gorm"
)

// SQLiteJournal cuts the SQLite write-ahead log after an erasure a service
// commits on its own transaction (a day delete, a note clear), as the
// account-wide erasures do in UserRepository. It holds the pool, never a
// transaction handle: a checkpoint cannot run inside a transaction.
type SQLiteJournal struct {
	database *gorm.DB
}

func NewSQLiteJournal(database *gorm.DB) *SQLiteJournal {
	return &SQLiteJournal{database: database}
}

func (journal *SQLiteJournal) TruncateAfterErasure(ctx context.Context) {
	truncateSQLiteJournalBestEffort(ctx, journal.database)
}

// truncateSQLiteJournalBestEffort runs after an erasure commits. The erased
// rows' pre-erasure pages stay in the -wal file until a checkpoint writes the
// zeroed pages back and the log is cut; an automatic (PASSIVE) checkpoint never
// shortens or zeroes the log, so without it a copy of the volume still holds
// what the owner erased until later writes overwrite those frames or the last
// connection closes. TRUNCATE waits busy_timeout on readers and writers; one
// that outlasts it leaves the log to the next erasure or a clean stop. The
// committed erasure is not reported as failed for it, but the operator gets a
// warning line: until then a copy of the volume still holds the erased pages.
// The request's cancellation is dropped: a client that leaves after the commit
// must not leave the erased pages behind. sqliteJournalConnectionWait takes its
// place, so the owner's answer never waits without end on a busy pool.
func (repo *UserRepository) truncateSQLiteJournalBestEffort(ctx context.Context) {
	truncateSQLiteJournalBestEffort(ctx, repo.database)
}

func truncateSQLiteJournalBestEffort(ctx context.Context, database *gorm.DB) {
	warnIncompleteSQLiteJournalTruncate(truncateSQLiteJournal(ctx, database, sqliteJournalConnectionWait), log.Printf)
}

// sqliteJournalConnectionWait bounds the wait for a free pool connection, the
// only step with no end of its own. Once the checkpoint runs, busy_timeout
// bounds its wait for locks and nothing bounds the copying: the driver steps a
// PRAGMA that returns a row without looking at the context, so a deadline there
// would end nothing and only report a finished cut as stopped. Together with
// busy_timeout it stays under the 10 s a stopping server gives its requests.
const sqliteJournalConnectionWait = 4 * time.Second

// truncateSQLiteJournal reports a checkpoint that got no connection, failed, or
// lost to a reader or writer (the result row's busy flag; the statement itself
// succeeds).
func truncateSQLiteJournal(ctx context.Context, database *gorm.DB, connectionWait time.Duration) error {
	if database.Name() != string(DriverSQLite) {
		return nil
	}
	pool, err := database.DB()
	if err != nil {
		return fmt.Errorf("checkpoint failed: %w", err) // codecov:ignore -- defensive: DB() does not fail on a handle OpenDatabase returned
	}
	ctx = context.WithoutCancel(ctx)
	waiting, cancel := context.WithTimeout(ctx, connectionWait)
	defer cancel()
	connection, err := pool.Conn(waiting)
	if err != nil {
		if waiting.Err() != nil {
			return fmt.Errorf("checkpoint not started, no free connection within %s: %w", connectionWait, err)
		}
		return fmt.Errorf("checkpoint failed: %w", err)
	}
	defer func() { _ = connection.Close() }()
	var busy, logFrames, checkpointedFrames int
	if err := connection.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		return fmt.Errorf("checkpoint failed: %w", err)
	}
	// A TRUNCATE checkpoint that cannot copy every frame reports busy; it has
	// no partial-but-not-busy outcome.
	if busy != 0 {
		return fmt.Errorf("checkpoint blocked by another connection (%d of %d frames copied)", checkpointedFrames, logFrames)
	}
	return nil
}

func warnIncompleteSQLiteJournalTruncate(err error, logf func(format string, args ...any)) {
	if err == nil {
		return
	}
	logf("warning: sqlite wal truncate after erasure incomplete: %v; erased pages stay in the -wal file until the next erasure or a clean stop", logsafe.Error(err))
}
