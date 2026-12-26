package db

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// holdWriteTurn keeps one transaction open until release is called, which waits
// for its commit.
func holdWriteTurn(t *testing.T, repo *DailyLogRepository) (release func()) {
	t.Helper()
	started, end, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- repo.WithinTransaction(context.Background(), func(*DailyLogRepository) error {
			close(started)
			<-end
			return nil
		})
	}()
	<-started
	return sync.OnceFunc(func() {
		close(end)
		if err := <-done; err != nil {
			t.Errorf("the transaction holding the turn: %v", err)
		}
	})
}

// SQLite lets a writer whose next transaction is ready take the lock ahead of
// one that polls for it. An account that saves again and again must not hold
// another account's save back for longer than the transaction it is running.
func TestASVS_V15_2_2_SQLiteTransactionsRunInTheOrderTheyCame(t *testing.T) {
	repo := openConcurrencyRepo(t).DailyLogs
	const following = 40
	release := holdWriteTurn(t, repo)

	other := make(chan error, 1)
	var mu sync.Mutex
	ran, aheadOfOther := 0, -1
	go func() {
		other <- repo.WithinTransaction(context.Background(), func(*DailyLogRepository) error {
			mu.Lock()
			defer mu.Unlock()
			aheadOfOther = ran
			return nil
		})
	}()
	time.Sleep(200 * time.Millisecond)

	release()
	for range following {
		if err := repo.WithinTransaction(context.Background(), func(*DailyLogRepository) error {
			mu.Lock()
			ran++
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			return nil
		}); err != nil {
			t.Fatalf("following transaction: %v", err)
		}
	}
	if err := <-other; err != nil {
		t.Fatalf("waiting transaction: %v", err)
	}
	if aheadOfOther != 0 {
		t.Fatalf("%d transactions that came later ran first, want 0", aheadOfOther)
	}
}

// PostgreSQL locks each owner's rows, so its transactions need no common order.
func TestPostgresTransactionsTakeNoTurns(t *testing.T) {
	database, err := gorm.Open(postgres.New(postgres.Config{
		DSN: "host=127.0.0.1 port=1 user=ovumcy dbname=ovumcy sslmode=disable",
	}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatalf("open dry-run postgres: %v", err)
	}
	if NewDailyLogRepository(database).writeTurn != nil {
		t.Fatal("transactions of different owners wait for each other on PostgreSQL")
	}
}

// The pool has four connections: writers that wait must not use them up, or
// nobody can read a page meanwhile.
func TestSQLiteWaitingTransactionsLeaveConnectionsToReaders(t *testing.T) {
	repo := openConcurrencyRepo(t).DailyLogs
	release := holdWriteTurn(t, repo)
	defer release()

	waiting := make(chan error, 8)
	for range cap(waiting) {
		go func() {
			waiting <- repo.WithinTransaction(context.Background(), func(*DailyLogRepository) error { return nil })
		}()
	}
	time.Sleep(200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := repo.ListByUser(ctx, 1); err != nil {
		t.Fatalf("read while writers wait: %v", err)
	}
	release()
	for range cap(waiting) {
		if err := <-waiting; err != nil {
			t.Fatalf("waiting transaction: %v", err)
		}
	}
}

func TestSQLiteTransactionLeavesTheQueueWhenItsContextEnds(t *testing.T) {
	repo := openConcurrencyRepo(t).DailyLogs
	release := holdWriteTurn(t, repo)
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ran := false
	err := repo.WithinTransaction(ctx, func(*DailyLogRepository) error {
		ran = true
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || ran {
		t.Fatalf("got ran=%t err=%v, want an untouched transaction and the deadline", ran, err)
	}

	release()
	if err := repo.WithinTransaction(context.Background(), func(*DailyLogRepository) error { return nil }); err != nil {
		t.Fatalf("transaction after the one that gave up: %v", err)
	}
}

func TestSQLiteWriteTurnIsFreeAfterAPanic(t *testing.T) {
	repo := openConcurrencyRepo(t).DailyLogs
	func() {
		defer func() { _ = recover() }()
		_ = repo.WithinTransaction(context.Background(), func(*DailyLogRepository) error { panic("boom") })
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := repo.WithinTransaction(ctx, func(*DailyLogRepository) error { return nil }); err != nil {
		t.Fatalf("transaction after a panic: %v", err)
	}
}

// A request that never gets the lock must end with its own deadline, which is
// answered as a 503 to try again, and not with the lock error, which is a 500.
func TestWithinTransactionRetriesOnBusyUntilTheDeadline(t *testing.T) {
	repo := openConcurrencyRepo(t).DailyLogs
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	err := repo.WithinTransaction(ctx, func(*DailyLogRepository) error {
		calls++
		return errors.New("SQLITE_BUSY: database is locked (retryable)")
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the deadline", err)
	}
	if calls <= busyRetryAttempts {
		t.Fatalf("gave up after %d attempts with time left", calls)
	}
}
