package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestRequireOwnerSessionVersionForUpdateRefusesEveryMissingOperand(t *testing.T) {
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "owner-check.db")))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	ctx := context.Background()
	repo := NewDailyLogRepository(database)
	userID := createDailyLogTestUser(t, database, "owner-check@example.com")

	if err := repo.RequireOwnerSessionVersionForUpdate(ctx, 0, 1); err == nil {
		t.Fatal("expected a zero user id to be refused")
	}
	if err := repo.RequireOwnerSessionVersionForUpdate(ctx, userID, 0); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected a version below 1 to be refused, got %v", err)
	}
	if err := repo.RequireOwnerSessionVersionForUpdate(ctx, userID+1000, 1); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected a missing owner row to be refused, got %v", err)
	}
	if err := repo.RequireOwnerSessionVersionForUpdate(ctx, userID, 2); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected another version to be refused, got %v", err)
	}
	if err := database.Exec(`UPDATE users SET auth_session_version = 0 WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("store legacy version: %v", err)
	}
	if err := repo.RequireOwnerSessionVersionForUpdate(ctx, userID, 1); err != nil {
		t.Fatalf("expected a stored 0 to read as version 1, got %v", err)
	}

	if err := repo.RestoreLastPeriodStartIfUnset(ctx, 0, time.Now()); err == nil {
		t.Fatal("expected a zero user id to be refused by the restore")
	}
	if err := repo.UpdateLutealPhase(ctx, 0, 12); err == nil {
		t.Fatal("expected a zero user id to be refused by the luteal-phase write")
	}
	if err := repo.SetLongPeriodWarningCycleStart(ctx, 0, time.Now()); err == nil {
		t.Fatal("expected a zero user id to be refused by the long-period ack")
	}
	if err := repo.MarkPeriodTipShown(ctx, 0); err == nil {
		t.Fatal("expected a zero user id to be refused by the period-tip ack")
	}

	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	_ = sqlDB.Close()
	err = repo.RequireOwnerSessionVersionForUpdate(ctx, userID, 1)
	if err == nil || errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the storage fault itself, got %v", err)
	}
}
