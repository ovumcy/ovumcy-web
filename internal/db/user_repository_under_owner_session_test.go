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
)

// lockingCalendarFeedFence holds one writer lock across commit, as the server's
// fence does, so a test sees the order a fenced write takes its locks in.
type lockingCalendarFeedFence struct {
	writing sync.Mutex
	entered int
}

func (fence *lockingCalendarFeedFence) advance(commit func(string) error) error {
	fence.writing.Lock()
	defer fence.writing.Unlock()
	fence.entered++
	return commit("")
}

func (fence *lockingCalendarFeedFence) Advance(_ context.Context, commit func(string) error) error {
	return fence.advance(commit)
}

func (fence *lockingCalendarFeedFence) AdvanceOrRefuse(_ context.Context, commit func(string) error) error {
	return fence.advance(commit)
}

func (fence *lockingCalendarFeedFence) AdvanceOrDiverge(_ context.Context, commit func(string) error) error {
	return fence.advance(commit)
}

func underOwnerSessionFeedColumns(userID uint) models.CalendarFeedTokenColumns {
	return models.CalendarFeedTokenColumns{Selector: fmt.Sprintf("sel-under-owner-session-%d", userID), VerifierHash: "hash", VerifierMAC: "mac"}
}

func loadUnderOwnerSessionUser(t *testing.T, database *gorm.DB, userID uint) models.User {
	t.Helper()
	var user models.User
	if err := database.First(&user, userID).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	return user
}

// assertUnderOwnerSessionChecksInsideTheFence: a fenced write bound to a
// session a revocation has since bumped is refused inside the fence's own
// transaction (the fence was entered, the row did not move); bound to the
// stored version it lands.
func assertUnderOwnerSessionChecksInsideTheFence(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	fence := &lockingCalendarFeedFence{}
	repo := NewUserRepository(database)
	repo.calendarFeedFence = fence
	userID := createDailyLogTestUser(t, database, "under-owner-session@example.com")
	if err := database.Exec(`UPDATE users SET auth_session_version = 2 WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("seed version: %v", err)
	}

	stale := repo.UnderOwnerSession(userID, 1)
	if err := stale.SaveCalendarFeedToken(ctx, userID, underOwnerSessionFeedColumns(userID)); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale feed mint to be refused, got %v", err)
	}
	if err := stale.SaveWebhookSettings(ctx, userID, models.WebhookSettingsColumns{Enabled: true, EncryptedURL: "ciphertext"}); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale webhook save to be refused, got %v", err)
	}
	if fence.entered != 2 {
		t.Fatalf("expected both refusals to come from inside the fence, entered %d", fence.entered)
	}
	if user := loadUnderOwnerSessionUser(t, database, userID); user.CalendarFeedSelector != "" || user.WebhookURL != "" || user.WebhookEnabled {
		t.Fatalf("expected the refused writes to arm nothing, got selector %q url set %v", user.CalendarFeedSelector, user.WebhookURL != "")
	}

	current := repo.UnderOwnerSession(userID, 2)
	if err := current.SaveCalendarFeedToken(ctx, userID, underOwnerSessionFeedColumns(userID)); err != nil {
		t.Fatalf("expected the current feed mint to land, got %v", err)
	}
	if err := current.SaveWebhookSettings(ctx, userID, models.WebhookSettingsColumns{Enabled: true, EncryptedURL: "ciphertext"}); err != nil {
		t.Fatalf("expected the current webhook save to land, got %v", err)
	}
	if user := loadUnderOwnerSessionUser(t, database, userID); user.CalendarFeedSelector == "" || user.WebhookURL == "" || !user.WebhookEnabled {
		t.Fatalf("expected the current writes to land, got selector %q url set %v", user.CalendarFeedSelector, user.WebhookURL != "")
	}
}

// assertUnderOwnerSessionDoesNotDeadlockWithClearData: clear-data takes the
// fence lock and then the owner row; a checked mint racing it takes them in
// the same order, so every round finishes, and a mint that loses the race to
// the wipe is refused rather than re-arming the feed after it.
func assertUnderOwnerSessionDoesNotDeadlockWithClearData(t *testing.T, database *gorm.DB) {
	t.Helper()
	fence := &lockingCalendarFeedFence{}
	repo := NewUserRepository(database)
	repo.calendarFeedFence = fence
	userID := createDailyLogTestUser(t, database, "under-owner-session-race@example.com")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	for round := 1; round <= 10; round++ {
		if err := database.Exec(`UPDATE users SET auth_session_version = ? WHERE id = ?`, round, userID).Error; err != nil {
			t.Fatalf("round %d: seed version: %v", round, err)
		}
		var wg sync.WaitGroup
		var wipeErr, mintErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			wipeErr = repo.ClearAllDataAndResetSettings(ctx, userID, round)
		}()
		go func() {
			defer wg.Done()
			mintErr = repo.UnderOwnerSession(userID, round).SaveCalendarFeedToken(ctx, userID, underOwnerSessionFeedColumns(userID))
		}()
		wg.Wait()
		if ctx.Err() != nil {
			t.Fatalf("round %d: the mint and the wipe did not both finish: %v", round, ctx.Err())
		}
		if wipeErr != nil {
			t.Fatalf("round %d: wipe failed: %v", round, wipeErr)
		}
		user := loadUnderOwnerSessionUser(t, database, userID)
		switch {
		case mintErr == nil:
			// The mint committed first; the wipe that followed cleared it.
			if user.CalendarFeedSelector != "" {
				t.Fatalf("round %d: expected the wipe after the mint to clear the feed, got %q", round, user.CalendarFeedSelector)
			}
		case errors.Is(mintErr, models.ErrAuthSessionVersionChanged):
			if user.CalendarFeedSelector != "" {
				t.Fatalf("round %d: expected the refused mint to arm nothing, got %q", round, user.CalendarFeedSelector)
			}
		default:
			t.Fatalf("round %d: mint failed: %v", round, mintErr)
		}
	}
}

func TestUnderOwnerSessionChecksInsideTheFenceOnSQLite(t *testing.T) {
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "under-owner-session.db")))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	assertUnderOwnerSessionChecksInsideTheFence(t, database)
	assertUnderOwnerSessionDoesNotDeadlockWithClearData(t, database)
}

func TestUnderOwnerSessionChecksInsideTheFenceOnPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	assertUnderOwnerSessionChecksInsideTheFence(t, database)
	assertUnderOwnerSessionDoesNotDeadlockWithClearData(t, database)
}
