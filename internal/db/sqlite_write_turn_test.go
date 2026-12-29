package db

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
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
	if sqliteWriteTurnOf(database) != nil {
		t.Fatal("transactions of different owners wait for each other on PostgreSQL")
	}
}

// A sign-in, a sign-out or a sign-up writes outside WithinTransaction. It must
// not lose the lock to an account that saves again and again either.
func TestASVS_V15_2_2_SQLiteSingleWritesTakeTheirTurnToo(t *testing.T) {
	repos := openConcurrencyRepo(t)
	const following = 40
	release := holdWriteTurn(t, repos.DailyLogs)

	var ran, aheadOfOther atomic.Int64
	other := make(chan error, 1)
	go func() {
		err := repos.Users.Create(context.Background(), &models.User{
			Email: "turn@example.com", PasswordHash: "hash", RecoveryCodeHash: "recovery", Role: models.RoleOwner,
			CycleLength: models.DefaultCycleLength, PeriodLength: models.DefaultPeriodLength, CreatedAt: time.Now().UTC(),
		})
		aheadOfOther.Store(ran.Load())
		other <- err
	}()
	time.Sleep(200 * time.Millisecond)
	if len(other) != 0 {
		t.Fatal("the write finished while another one held the turn")
	}

	release()
	for range following {
		if err := repos.DailyLogs.WithinTransaction(context.Background(), func(*DailyLogRepository) error {
			ran.Add(1)
			time.Sleep(10 * time.Millisecond)
			return nil
		}); err != nil {
			t.Fatalf("following transaction: %v", err)
		}
	}
	if err := <-other; err != nil {
		t.Fatalf("waiting write: %v", err)
	}
	if exists, err := repos.Users.ExistsByNormalizedEmail(context.Background(), "turn@example.com"); err != nil || !exists {
		t.Fatalf("the waiting write stored nothing (error %v)", err)
	}
	// Its insert may finish while the first of the later ones already runs.
	if ahead := aheadOfOther.Load(); ahead > 2 {
		t.Fatalf("%d transactions that came later ran first", ahead)
	}
}

// openOwnTransaction opens a transaction through gorm and returns it unfinished.
func openOwnTransaction(t *testing.T, ctx context.Context, database *gorm.DB) *gorm.DB {
	t.Helper()
	tx := database.WithContext(ctx).Begin()
	if tx.Error != nil {
		t.Fatalf("begin: %v", tx.Error)
	}
	return tx
}

func turnIsFree(repo *DailyLogRepository) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return repo.WithinTransaction(ctx, func(*DailyLogRepository) error { return nil })
}

func TestSQLiteWriteTurnIsGivenBack(t *testing.T) {
	repo := openConcurrencyRepo(t).DailyLogs
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended, end := context.WithCancel(context.Background())
	end()
	for _, step := range []struct {
		name string
		run  func()
	}{
		{"commit", func() { openOwnTransaction(t, ctx, repo.database).Commit() }},
		{"rollback", func() { openOwnTransaction(t, ctx, repo.database).Rollback() }},
		{"a context that ended before the turn came", func() {
			release := holdWriteTurn(t, repo)
			if err := repo.database.WithContext(ended).Begin().Error; !errors.Is(err, context.Canceled) {
				t.Errorf("got %v, want the context's error", err)
			}
			release()
		}},
		{"a transaction nobody ends", func() { openOwnTransaction(t, ctx, repo.database); cancel() }},
	} {
		step.run()
		if err := turnIsFree(repo); err != nil {
			t.Fatalf("after %s: %v", step.name, err)
		}
	}
}

func TestSQLiteWriteTurnIsGivenBackWhenTheDatabaseIsGone(t *testing.T) {
	database := openConcurrencyRepo(t).DailyLogs.database
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for range 2 {
		if err := database.WithContext(ctx).Begin().Error; err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want the closed database's own error", err)
		}
	}
}

// The pool has four connections: writers that wait must not use them up, or
// nobody can read a page meanwhile.
func TestSQLiteWaitingTransactionsLeaveConnectionsToReaders(t *testing.T) {
	repos := openConcurrencyRepo(t)
	repo := repos.DailyLogs
	owner := createUserForTimezoneTest(t, repos.Users, "readers@example.com")
	if err := repo.Create(context.Background(), &models.DailyLog{UserID: owner.ID, Date: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), Mood: 3}); err != nil {
		t.Fatalf("seed a day: %v", err)
	}
	release := holdWriteTurn(t, repo)
	defer release()

	waiting := make(chan error, 8)
	for range cap(waiting) {
		go func() {
			waiting <- repo.WithinTransaction(context.Background(), func(*DailyLogRepository) error { return nil })
		}()
	}
	time.Sleep(200 * time.Millisecond)
	if finished := len(waiting); finished != 0 {
		t.Fatalf("%d writers did not wait for the turn", finished)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if days, err := repo.ListByUser(ctx, owner.ID); err != nil || len(days) != 1 {
		t.Fatalf("read while writers wait: %d days, %v; want the stored one", len(days), err)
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
