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

// checkedOnlyTxLogs passes the owner-session check but cannot write owner
// columns or symptoms on the transaction.
type checkedOnlyTxLogs struct{ importStubLogs }

func (*checkedOnlyTxLogs) RequireOwnerSessionVersionForUpdate(context.Context, uint, int) error {
	return nil
}

// TestCheckedTxRefusesABaseHandleWrite: a checked transaction whose handle
// cannot make a write itself refuses it instead of writing through the base
// repository, which would wait on the users row the transaction holds.
func TestCheckedTxRefusesABaseHandleWrite(t *testing.T) {
	handle := &checkedOnlyTxLogs{}
	runner := func(ctx context.Context, fn func(DayLogRepository) error) error { return fn(handle) }
	ctx := ownerCtx(1)

	days := NewDayServiceWithTx(handle, importStubUsers{}, runner)
	if err := days.AcknowledgeLongPeriodWarning(ctx, 1, time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC), time.UTC); !errors.Is(err, errOwnerTxHandleUnsupported) {
		t.Fatalf("expected the ack to be refused, got %v", err)
	}
	if err := refreshLutealPhaseUnderOwnerSession(ctx, importStubUsers{}, days.withinTransaction, 1, time.Now(), time.UTC); !errors.Is(err, errOwnerTxHandleUnsupported) {
		t.Fatalf("expected the luteal refresh to be refused, got %v", err)
	}

	imports := NewImportService(handle, importStubUsers{}, &importStubReconciler{}, runner)
	imports.BindSymptomsInTx(func(DayLogRepository) ImportSymptomReconciler { return nil })
	raw := []byte(`{"entries":[{"date":"2026-03-01","period":true,"flow":"light","cycle_factors":[]}]}`)
	if _, err := imports.ImportJSON(ctx, 1, raw, time.UTC); !errors.Is(err, ErrImportWriteFailed) {
		t.Fatalf("expected the import to be refused, got %v", err)
	}
}

func TestImportLutealRefreshHonorsOwnerSession(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	service := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms))
	assertLutealRefreshHonorsOwnerSession(t, database, func(ctx context.Context, userID uint) {
		service.refreshDerivedCycleSettings(ctx, userID, time.Now(), time.UTC)
	})
}
