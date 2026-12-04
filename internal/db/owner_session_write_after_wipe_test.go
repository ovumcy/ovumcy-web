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

// assertWipeResetHolds: the wipe's reset of the derived owner columns holds and
// no custom symptom an import would create survives it.
func assertWipeResetHolds(t *testing.T, database *gorm.DB, userID uint) {
	t.Helper()
	var custom int64
	if err := database.Model(&models.SymptomType{}).Where("user_id = ? AND is_builtin = ?", userID, false).Count(&custom).Error; err != nil {
		t.Fatalf("count custom symptoms: %v", err)
	}
	var owner models.User
	if err := database.Select("id", "luteal_phase", "long_period_warning_cycle_start").Where("id = ?", userID).First(&owner).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	if custom != 0 || owner.LongPeriodWarningCycleStart != nil || owner.LutealPhase != 14 {
		t.Fatalf("expected the wipe's reset to hold, got %d custom symptoms, long-period ack %v, luteal phase %d", custom, owner.LongPeriodWarningCycleStart, owner.LutealPhase)
	}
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
	symptoms := services.NewSymptomService(repos.Symptoms)
	imports := services.NewImportService(repos.DailyLogs, repos.Users, symptoms, runner)
	imports.BindSymptomsInTx(func(tx services.DayLogRepository) services.ImportSymptomReconciler {
		return symptoms.OnCheckedTransaction(tx.(*DailyLogRepository).SymptomRepository())
	})
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	now := day.AddDate(0, 0, 2)
	payload := []byte(`{"entries":[{"date":"2026-03-10","period":true,"flow":"light","other_symptoms":["Wipe residue"]}],"last_period_start":"2026-03-10"}`)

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
		if err := days.AcknowledgeLongPeriodWarning(stale, userID, day, time.UTC); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
			t.Fatalf("expected the revoked session's long-period ack to be refused, got %v", err)
		}
		catalogue := services.NewSymptomService(repos.Symptoms)
		catalogue.BindOwnerSessionTx(runner, func(tx services.DayLogRepository) services.SymptomRepository {
			return tx.(*DailyLogRepository).SymptomRepository()
		})
		if _, err := catalogue.CreateSymptomForUser(stale, userID, "Wipe residue", "", ""); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
			t.Fatalf("expected the revoked session's symptom create to be refused, got %v", err)
		}
		if err := days.AcknowledgePeriodTip(stale, userID); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
			t.Fatalf("expected the revoked session's period-tip ack to be refused, got %v", err)
		}
		if n, hasStart := ownerDataLeftAfterWipe(t, database, userID); n != 0 || hasStart {
			t.Fatalf("expected nothing written after the wipe, got %d days, start set=%v", n, hasStart)
		}
		assertWipeResetHolds(t, database, userID)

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
			var writeErr, importErr, ackErr, clearErr error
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
				ackErr = days.AcknowledgeLongPeriodWarning(session, userID, day, time.UTC)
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
			if ackErr != nil && !errors.Is(ackErr, models.ErrAuthSessionVersionChanged) {
				t.Fatalf("long-period ack: %v", ackErr)
			}
			if n, hasStart := ownerDataLeftAfterWipe(t, database, userID); n != 0 || hasStart {
				t.Fatalf("iteration %d: expected nothing to outlive the wipe, got %d days, start set=%v", i, n, hasStart)
			}
			assertWipeResetHolds(t, database, userID)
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
