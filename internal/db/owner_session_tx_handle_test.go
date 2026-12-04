package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// assertFencedWritesRefuseOnATransactionHandle: a fenced write on the
// repository OnTransactionOf binds to an open transaction would take the
// fence's writer lock after that transaction's owner-row lock, the reverse of
// clear-data's order; it is refused before either lock, and writes nothing.
func assertFencedWritesRefuseOnATransactionHandle(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	repos := NewRepositories(database)
	userID := createDailyLogTestUser(t, database, "fenced-in-tx@example.com")
	before := mustLoadUser(t, repos.Users, userID).AuthSessionVersion

	err := repos.DailyLogs.WithinTransaction(ctx, func(tx *DailyLogRepository) error {
		onTx := repos.Users.OnTransactionOf(tx)
		if err := onTx.BumpAuthSessionVersion(ctx, userID); !errors.Is(err, errFencedWriteInsideTransaction) {
			t.Errorf("expected the or-refuse fenced write to be refused, got %v", err)
		}
		if err := onTx.ClearCalendarFeedToken(ctx, userID); !errors.Is(err, errFencedWriteInsideTransaction) {
			t.Errorf("expected the fenced write to be refused, got %v", err)
		}
		if err := onTx.ClearAllDataAndResetSettings(ctx, userID, before); !errors.Is(err, errFencedWriteInsideTransaction) {
			t.Errorf("expected the best-effort fenced write to be refused, got %v", err)
		}
		if err := onTx.UnderOwnerSession(userID, before).ClearCalendarFeedToken(ctx, userID); !errors.Is(err, errFencedWriteInsideTransaction) {
			t.Errorf("expected the refusal to survive UnderOwnerSession, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("transaction: %v", err)
	}
	if after := mustLoadUser(t, repos.Users, userID).AuthSessionVersion; after != before {
		t.Fatalf("expected no fenced write to land, session version moved %d -> %d", before, after)
	}
}

// assertOnboardingWritesRequireAnOwnerRow: the onboarding writes refuse a row
// that is not an owner's, and a missing one, so the role check does not rest
// on the handler alone; the completion's refusal rolls its day writes back.
func assertOnboardingWritesRequireAnOwnerRow(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	repos := NewRepositories(database)
	userID := createDailyLogTestUser(t, database, "onboarding-role@example.com")
	if err := database.Exec(`UPDATE users SET role = ? WHERE id = ?`, "partner", userID).Error; err != nil {
		t.Fatalf("demote the row: %v", err)
	}
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)

	for _, id := range []uint{userID, userID + 1000} {
		if err := repos.Users.SaveOnboardingStep1(ctx, id, start); !errors.Is(err, ErrUserOwnerRequired) {
			t.Errorf("step 1 for %d: expected ErrUserOwnerRequired, got %v", id, err)
		}
		if err := repos.Users.ClearOnboardingStart(ctx, id); !errors.Is(err, ErrUserOwnerRequired) {
			t.Errorf("step 1 skip for %d: expected ErrUserOwnerRequired, got %v", id, err)
		}
		if err := repos.Users.SaveOnboardingStep2(ctx, id, 28, 5, true, false, ""); !errors.Is(err, ErrUserOwnerRequired) {
			t.Errorf("step 2 for %d: expected ErrUserOwnerRequired, got %v", id, err)
		}
	}
	if err := repos.Users.CompleteOnboarding(ctx, userID, &start, start.AddDate(0, 0, 2), true, "en", "monday"); !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("completion: expected ErrUserOwnerRequired, got %v", err)
	}
	var days int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&days).Error; err != nil {
		t.Fatalf("count days: %v", err)
	}
	if days != 0 {
		t.Fatalf("expected the refused completion to roll back its day writes, found %d", days)
	}
}

func mustLoadUser(t *testing.T, users *UserRepository, userID uint) models.User {
	t.Helper()
	user, err := users.FindByID(context.Background(), userID)
	if err != nil {
		t.Fatalf("load user: %v", err)
	}
	return user
}

func openOwnerSessionTxHandleSQLite(t *testing.T, name string) *gorm.DB {
	t.Helper()
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), name)))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return database
}

func TestFencedWritesRefuseOnATransactionHandleOnSQLite(t *testing.T) {
	assertFencedWritesRefuseOnATransactionHandle(t, openOwnerSessionTxHandleSQLite(t, "fenced-in-tx.db"))
}

func TestFencedWritesRefuseOnATransactionHandleOnPostgres(t *testing.T) {
	assertFencedWritesRefuseOnATransactionHandle(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
}

func TestOnboardingWritesRequireAnOwnerRowOnSQLite(t *testing.T) {
	assertOnboardingWritesRequireAnOwnerRow(t, openOwnerSessionTxHandleSQLite(t, "onboarding-role.db"))
}

func TestOnboardingWritesRequireAnOwnerRowOnPostgres(t *testing.T) {
	assertOnboardingWritesRequireAnOwnerRow(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
}
