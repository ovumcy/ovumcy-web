package db

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func ownerSessionTxRunner(repos *Repositories) services.DayLogTxRunner {
	return func(ctx context.Context, fn func(services.DayLogRepository) error) error {
		return repos.DailyLogs.WithinTransaction(ctx, func(tx *DailyLogRepository) error {
			return fn(tx)
		})
	}
}

func ownerDataLeftAfterWipe(t *testing.T, database *gorm.DB, userID uint) (int64, bool) {
	t.Helper()
	var days int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&days).Error; err != nil {
		t.Fatalf("count days: %v", err)
	}
	var owner models.User
	if err := database.Select("id", "last_period_start").Where("id = ?", userID).First(&owner).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	return days, owner.LastPeriodStart != nil
}

// assertNoWriteOutlivesClearData: a day write or an import authenticated at
// the session version clear-data revokes writes nothing once the wipe has
// committed, and a write racing the wipe either lands before it (and is wiped)
// or is refused — no row it writes survives.
func assertNoWriteOutlivesClearData(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repos := NewRepositories(database)
	runner := ownerSessionTxRunner(repos)
	days := services.NewDayServiceWithTx(repos.DailyLogs, repos.Users, runner)
	imports := services.NewImportService(repos.DailyLogs, repos.Users, services.NewSymptomService(repos.Symptoms), runner)
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	now := day.AddDate(0, 0, 2)
	payload := []byte(`{"entries":[{"date":"2026-03-10","period":true,"flow":"light"}],"last_period_start":"2026-03-10"}`)

	t.Run("stale session after the wipe", func(t *testing.T) {
		userID := createDailyLogTestUser(t, database, "stale-after-wipe@example.com")
		stale := services.WithOwnerSession(ctx, userID, 1)
		if err := repos.Users.ClearAllDataAndResetSettings(ctx, userID, 1); err != nil {
			t.Fatalf("clear data: %v", err)
		}
		_, err := days.UpsertDayEntryWithAutoFillAt(stale, userID, day, services.DayEntryInput{IsPeriod: true, Flow: models.FlowLight}, now, time.UTC)
		if !errors.Is(err, models.ErrAuthSessionVersionChanged) {
			t.Fatalf("expected the revoked session's day write to be refused, got %v", err)
		}
		if _, err := imports.ImportJSON(stale, userID, payload, time.UTC); err == nil {
			t.Fatal("expected the revoked session's import to be refused")
		}
		if n, hasStart := ownerDataLeftAfterWipe(t, database, userID); n != 0 || hasStart {
			t.Fatalf("expected nothing written after the wipe, got %d days, start set=%v", n, hasStart)
		}

		fresh := services.WithOwnerSession(ctx, userID, 2)
		if _, err := days.UpsertDayEntryWithAutoFillAt(fresh, userID, day, services.DayEntryInput{IsPeriod: true, Flow: models.FlowLight}, now, time.UTC); err != nil {
			t.Fatalf("expected the session minted after the wipe to write, got %v", err)
		}
	})

	t.Run("no owner session in context", func(t *testing.T) {
		userID := createDailyLogTestUser(t, database, "no-owner-session@example.com")
		_, err := days.UpsertDayEntryWithAutoFillAt(ctx, userID, day, services.DayEntryInput{IsPeriod: true, Flow: models.FlowLight}, now, time.UTC)
		if !errors.Is(err, models.ErrAuthSessionVersionChanged) {
			t.Fatalf("expected a write with no owner session to be refused, got %v", err)
		}
		other := services.WithOwnerSession(ctx, userID+1000, 1)
		_, err = days.UpsertDayEntryWithAutoFillAt(other, userID, day, services.DayEntryInput{IsPeriod: true, Flow: models.FlowLight}, now, time.UTC)
		if !errors.Is(err, models.ErrAuthSessionVersionChanged) {
			t.Fatalf("expected a write for another owner's session to be refused, got %v", err)
		}
	})

	t.Run("write racing the wipe", func(t *testing.T) {
		for i := range 8 {
			userID := createDailyLogTestUser(t, database, fmt.Sprintf("race-wipe-%d@example.com", i))
			session := services.WithOwnerSession(ctx, userID, 1)
			start := make(chan struct{})
			var wait sync.WaitGroup
			var writeErr, importErr, clearErr error
			wait.Go(func() {
				<-start
				_, writeErr = days.UpsertDayEntryWithAutoFillAt(session, userID, day.AddDate(0, 0, -1), services.DayEntryInput{Flow: models.FlowNone, Mood: 3}, now, time.UTC)
			})
			wait.Go(func() {
				<-start
				_, importErr = imports.ImportJSON(session, userID, payload, time.UTC)
			})
			wait.Go(func() {
				<-start
				clearErr = repos.Users.ClearAllDataAndResetSettings(ctx, userID, 1)
			})
			close(start)
			wait.Wait()
			if clearErr != nil {
				t.Fatalf("clear data: %v", clearErr)
			}
			if writeErr != nil && !errors.Is(writeErr, models.ErrAuthSessionVersionChanged) {
				t.Fatalf("day write: %v", writeErr)
			}
			if importErr != nil && !errors.Is(importErr, models.ErrAuthSessionVersionChanged) && !errors.Is(importErr, services.ErrImportWriteFailed) {
				t.Fatalf("import: %v", importErr)
			}
			if n, hasStart := ownerDataLeftAfterWipe(t, database, userID); n != 0 || hasStart {
				t.Fatalf("iteration %d: expected nothing to outlive the wipe, got %d days, start set=%v", i, n, hasStart)
			}
		}
	})
}

func TestNoDayWriteOrImportOutlivesClearDataOnSQLite(t *testing.T) {
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "wipe-race.db")))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	assertNoWriteOutlivesClearData(t, database)
}

func TestNoDayWriteOrImportOutlivesClearDataOnPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	assertNoWriteOutlivesClearData(t, database)
}
