package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// withOwnerSessionTx is service on database's real transaction runner, so its
// writes run under the owner-session check as bootstrap wires them.
func withOwnerSessionTx(database *gorm.DB) *DayService {
	repositories := db.NewRepositories(database)
	return NewDayServiceWithTx(repositories.DailyLogs, repositories.Users, func(ctx context.Context, fn func(DayLogRepository) error) error {
		return repositories.DailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error {
			return fn(tx)
		})
	})
}

func storedLutealPhase(t *testing.T, database *gorm.DB, userID uint) int {
	t.Helper()
	var owner models.User
	if err := database.Select("id", "luteal_phase").Where("id = ?", userID).First(&owner).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	return owner.LutealPhase
}

// assertLutealRefreshHonorsOwnerSession: a luteal-phase recompute whose session
// a revocation has since bumped writes nothing; the current session's writes.
func assertLutealRefreshHonorsOwnerSession(t *testing.T, database *gorm.DB, refresh func(ctx context.Context, userID uint)) {
	t.Helper()
	userID := createDayServiceTestUser(t, database, "luteal-refresh@example.com").ID
	if err := database.Exec(`UPDATE users SET auth_session_version = 2, luteal_phase = 9 WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("seed owner: %v", err)
	}

	refresh(WithOwnerSession(context.Background(), userID, 1), userID)
	if got := storedLutealPhase(t, database, userID); got != 9 {
		t.Fatalf("expected a revoked session's recompute to write nothing, luteal phase %d", got)
	}

	refresh(WithOwnerSession(context.Background(), userID, 2), userID)
	if got := storedLutealPhase(t, database, userID); got == 9 {
		t.Fatal("expected the current session's recompute to write the derived luteal phase")
	}
}

func TestDayLutealRefreshHonorsOwnerSessionOnSQLite(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	service := withOwnerSessionTx(database)
	assertLutealRefreshHonorsOwnerSession(t, database, func(ctx context.Context, userID uint) {
		service.refreshDerivedCycleSettings(ctx, userID, time.Now(), time.UTC)
	})
}

func TestDayLutealRefreshHonorsOwnerSessionOnPostgres(t *testing.T) {
	_, database := newDayServicePostgresIntegration(t)
	service := withOwnerSessionTx(database)
	assertLutealRefreshHonorsOwnerSession(t, database, func(ctx context.Context, userID uint) {
		service.refreshDerivedCycleSettings(ctx, userID, time.Now(), time.UTC)
	})
}

// TestOwnerSessionRefusalReachesTheTransport: the delete and the onboarding
// start restore report a refused write as the refusal itself, not as their
// generic write failure, so the transport can answer it as a revoked session.
func TestOwnerSessionRefusalReachesTheTransport(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	dayService := withOwnerSessionTx(database)
	imports := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms))
	userID := createDayServiceTestUser(t, database, "refusal-transport@example.com").ID
	stale := WithOwnerSession(context.Background(), userID, 1)
	if err := database.Exec(`UPDATE users SET auth_session_version = 2 WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("bump version: %v", err)
	}

	if err := dayService.DeleteDayEntry(stale, userID, time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC), time.UTC); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the delete to report the refusal, got %v", err)
	}
	if _, err := imports.ImportJSON(stale, userID, []byte(`{"entries":[],"last_period_start":"2026-03-10"}`), time.UTC); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the start restore to report the refusal, got %v", err)
	}
	if err := ownerSessionRefusalOr(errors.New("storage fault"), ErrDeleteDayFailed); !errors.Is(err, ErrDeleteDayFailed) {
		t.Fatalf("expected any other failure to keep its fallback, got %v", err)
	}
}

func TestImportLutealRefreshHonorsOwnerSession(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	service := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms))
	assertLutealRefreshHonorsOwnerSession(t, database, func(ctx context.Context, userID uint) {
		service.refreshDerivedCycleSettings(ctx, userID, time.Now(), time.UTC)
	})
}
