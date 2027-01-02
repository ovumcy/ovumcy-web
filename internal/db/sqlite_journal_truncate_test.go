package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSQLiteJournalTruncateReportsACheckpointThatLostToAReader: the PRAGMA
// succeeds with busy=1 when a reader holds a WAL snapshot, so a check on the
// statement's error alone stays silent while the erased pages stay in -wal.
func TestSQLiteJournalTruncateReportsACheckpointThatLostToAReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.db")
	writer, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	writerDB, err := writer.DB()
	if err != nil {
		t.Fatalf("writer sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = writerDB.Close() })
	writerDB.SetMaxOpenConns(1)

	ctx := context.Background()
	for _, step := range []string{
		"PRAGMA busy_timeout = 0",
		"CREATE TABLE journal_probe (id INTEGER PRIMARY KEY, body TEXT NOT NULL)",
		"INSERT INTO journal_probe (body) VALUES ('before-reader')",
	} {
		if err := writer.Exec(step).Error; err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}
	if err := truncateSQLiteJournal(ctx, writer, sqliteJournalConnectionWait); err != nil {
		t.Fatalf("precondition: an uncontended truncate should complete, got %v", err)
	}
	if err := writer.Exec("INSERT INTO journal_probe (body) VALUES ('in-snapshot')").Error; err != nil {
		t.Fatalf("insert: %v", err)
	}

	reader, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
	if err != nil {
		t.Fatalf("open reader: %v", err)
	}
	readerDB, err := reader.DB()
	if err != nil {
		t.Fatalf("reader sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = readerDB.Close() })
	// A deferred BEGIN on a raw connection: the pool's own BeginTx is
	// IMMEDIATE and would take the write lock instead of a read snapshot.
	snapshot, err := readerDB.Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn: %v", err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	if _, err := snapshot.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		t.Fatalf("begin reader: %v", err)
	}
	var rows int
	if err := snapshot.QueryRowContext(ctx, "SELECT count(*) FROM journal_probe").Scan(&rows); err != nil {
		t.Fatalf("reader select: %v", err)
	}

	if err := writer.Exec("INSERT INTO journal_probe (body) VALUES ('after-snapshot')").Error; err != nil {
		t.Fatalf("insert after snapshot: %v", err)
	}
	err = truncateSQLiteJournal(ctx, writer, sqliteJournalConnectionWait)
	if err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("a truncate held back by a reader must be reported as blocked, got %v", err)
	}

	var logged []string
	warnIncompleteSQLiteJournalTruncate(err, func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	if len(logged) != 1 || !strings.HasPrefix(logged[0], "warning: sqlite wal truncate after erasure incomplete") {
		t.Fatalf("expected one warning line, got %q", logged)
	}

	if _, err := snapshot.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatalf("reader rollback: %v", err)
	}
	if err := truncateSQLiteJournal(ctx, writer, sqliteJournalConnectionWait); err != nil {
		t.Fatalf("once the reader is gone the truncate should complete, got %v", err)
	}
}

func TestSQLiteJournalTruncateReportsACheckpointThatFailed(t *testing.T) {
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "closed.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	err = truncateSQLiteJournal(context.Background(), database, sqliteJournalConnectionWait)
	if err == nil || !strings.Contains(err.Error(), "checkpoint failed") {
		t.Fatalf("a checkpoint on a closed pool must be reported as failed, got %v", err)
	}
}

// SQLite refuses a checkpoint inside a write transaction: the statement itself
// fails, where a checkpoint that lost to another connection succeeds and says
// busy.
func TestSQLiteJournalTruncateReportsARefusedCheckpointStatement(t *testing.T) {
	ctx := context.Background()
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "refused.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	// One connection: the cut gets the very one the transaction is open on.
	pool.SetMaxOpenConns(1)
	for _, step := range []string{"CREATE TABLE journal_probe (id INTEGER PRIMARY KEY)", "BEGIN IMMEDIATE", "INSERT INTO journal_probe DEFAULT VALUES"} {
		if err := database.Exec(step).Error; err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}

	err = truncateSQLiteJournal(ctx, database, sqliteJournalConnectionWait)
	if err == nil || !strings.Contains(err.Error(), "checkpoint failed") || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("a refused checkpoint must be reported as failed, got %v", err)
	}

	if err := database.Exec("ROLLBACK").Error; err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if err := truncateSQLiteJournal(ctx, database, sqliteJournalConnectionWait); err != nil {
		t.Fatalf("once the transaction is over the cut should complete, got %v", err)
	}
}

// The limit is on the wait for a connection alone. A cut that started, waited
// for a reader past that limit and then finished is a complete one: a warning
// for it would send the operator after pages that are gone.
func TestSQLiteJournalTruncateThatFinishesLateIsNotReported(t *testing.T) {
	ctx := context.Background()
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "late.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	reader, err := pool.Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	exec := func(run func(context.Context, string, ...any) (sql.Result, error), statement string) {
		t.Helper()
		if _, err := run(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	exec(pool.ExecContext, "CREATE TABLE journal_probe (body TEXT NOT NULL)")
	exec(pool.ExecContext, "INSERT INTO journal_probe (body) VALUES ('in-snapshot')")
	exec(reader.ExecContext, "BEGIN DEFERRED")
	var rows int
	if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM journal_probe").Scan(&rows); err != nil {
		t.Fatalf("reader select: %v", err)
	}
	exec(pool.ExecContext, "INSERT INTO journal_probe (body) VALUES ('after-snapshot')")

	const limit, readerStays = 200 * time.Millisecond, 600 * time.Millisecond
	readerEnded := make(chan error, 1)
	started := time.Now()
	time.AfterFunc(readerStays, func() {
		_, err := reader.ExecContext(ctx, "ROLLBACK")
		readerEnded <- err
	})
	err = truncateSQLiteJournal(ctx, database, limit)
	took := time.Since(started)
	if endErr := <-readerEnded; endErr != nil {
		t.Fatalf("reader rollback: %v", endErr)
	}
	if took <= limit {
		t.Fatalf("precondition: the cut must outlast its limit, it took %s", took)
	}
	if err != nil {
		t.Fatalf("a cut that finished must report nothing, got %v", err)
	}
}

// A cut with no free connection stops waiting at its limit and says so, and the
// pool serves the next cut. The request it came from is already cancelled: that
// must neither end the wait early nor stand in for the limit.
func TestSQLiteJournalTruncateStopsWaitingForAConnection(t *testing.T) {
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "held.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	pool.SetMaxOpenConns(1)
	var busyTimeout int
	if err := database.Raw("PRAGMA busy_timeout").Row().Scan(&busyTimeout); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	const shutdownGrace = 9500 * time.Millisecond // serverStopBudget in cmd/ovumcy
	if lockWait := time.Duration(busyTimeout) * time.Millisecond; sqliteJournalConnectionWait+lockWait >= shutdownGrace {
		t.Fatalf("%s for a connection and %s for a lock outlast the %s of a stopping server, which then loses the warning", sqliteJournalConnectionWait, lockWait, shutdownGrace)
	}
	held, err := pool.Conn(context.Background())
	if err != nil {
		t.Fatalf("hold the connection: %v", err)
	}

	left, leave := context.WithCancel(context.Background())
	leave()
	const budget = 50 * time.Millisecond
	result := make(chan error, 1)
	started := time.Now()
	go func() { result <- truncateSQLiteJournal(left, database, budget) }()
	select {
	case err = <-result:
	case <-time.After(5 * time.Second):
		_ = held.Close()
		t.Fatal("the cut still waits for a connection long after its budget")
	}
	if waited := time.Since(started); waited < budget {
		t.Fatalf("the cut gave up after %s, before its budget: the client leaving ended it", waited)
	}
	if err == nil || !strings.Contains(err.Error(), "no free connection within 50ms") {
		t.Fatalf("a cut that got no connection must say so, got %v", err)
	}

	if err := held.Close(); err != nil {
		t.Fatalf("give the connection back: %v", err)
	}
	if err := truncateSQLiteJournal(left, database, sqliteJournalConnectionWait); err != nil {
		t.Fatalf("with a free connection the next cut completes, client gone or not, got %v", err)
	}
	if inUse := pool.Stats().InUse; inUse != 0 {
		t.Fatalf("a finished cut keeps %d connection(s) of the pool", inUse)
	}
}

func TestSQLiteJournalTruncateWarnsOnlyOnAnIncompleteCut(t *testing.T) {
	calls := 0
	logf := func(string, ...any) { calls++ }
	warnIncompleteSQLiteJournalTruncate(nil, logf)
	if calls != 0 {
		t.Fatalf("a complete cut must log nothing, logged %d", calls)
	}
	warnIncompleteSQLiteJournalTruncate(errors.New("checkpoint failed: disk I/O error"), logf)
	if calls != 1 {
		t.Fatalf("a failed cut must log once, logged %d", calls)
	}
}
