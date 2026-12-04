package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
)

// A failed onboarding write must surface the driver's error, never be
// reported as the owner-role refusal its RowsAffected==0 check stands for.

func TestOnboardingStepWriteReturnsTheWriteErrorSQLite(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "onboarding-write-error.db"))
	assertOnboardingStepWriteReturnsTheWriteError(t, database, "onboarding-write-error-sqlite@example.com")
}

func TestOnboardingStepWriteReturnsTheWriteErrorPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	assertOnboardingStepWriteReturnsTheWriteError(t, database, "onboarding-write-error-postgres@example.com")
}

func assertOnboardingStepWriteReturnsTheWriteError(t *testing.T, database *gorm.DB, email string) {
	t.Helper()
	owner := createDailyLogTestUser(t, database, email)
	repo := NewUserRepository(database)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	writes := map[string]func() error{
		"SaveOnboardingStep1": func() error {
			return repo.SaveOnboardingStep1(ctx, owner, time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC))
		},
		"ClearOnboardingStart": func() error { return repo.ClearOnboardingStart(ctx, owner) },
		"SaveOnboardingStep2": func() error {
			return repo.SaveOnboardingStep2(ctx, owner, 30, 5, true, false, "health")
		},
	}
	for name, write := range writes {
		err := write()
		if err == nil {
			t.Fatalf("%s on a cancelled context must fail", name)
		}
		if errors.Is(err, ErrUserOwnerRequired) {
			t.Fatalf("%s must return the write error, not the owner refusal: %v", name, err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s must return the cancelled context's error, got %v", name, err)
		}
	}
}
