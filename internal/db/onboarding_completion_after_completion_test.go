package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// A second completion of an account that already completed onboarding writes
// nothing: the final users UPDATE matches no row, so the day fill written
// before it in the same transaction rolls back with it.

func TestOnboardingCompletionAfterCompletionLeavesTheAccountSQLite(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "onboarding-completion-after-completion.db"))
	assertOnboardingCompletionAfterCompletionLeavesTheAccount(t, database)
}

func TestOnboardingCompletionAfterCompletionLeavesTheAccountPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	assertOnboardingCompletionAfterCompletionLeavesTheAccount(t, database)
}

type completedOnboardingState struct {
	LastPeriodStart   time.Time
	WeekStartsOn      string
	InterfaceLanguage string
	DayRows           int64
}

func loadCompletedOnboardingState(t *testing.T, database *gorm.DB, userID uint) completedOnboardingState {
	t.Helper()
	var user models.User
	if err := database.Select("id", "last_period_start", "week_starts_on", "interface_language", "onboarding_completed").
		Where("id = ?", userID).First(&user).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	if !user.OnboardingCompleted || user.LastPeriodStart == nil {
		t.Fatalf("expected a completed account with a start, got completed=%v start=%v", user.OnboardingCompleted, user.LastPeriodStart)
	}
	var rows int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&rows).Error; err != nil {
		t.Fatalf("count day rows: %v", err)
	}
	return completedOnboardingState{
		LastPeriodStart:   user.LastPeriodStart.UTC(),
		WeekStartsOn:      user.WeekStartsOn,
		InterfaceLanguage: user.InterfaceLanguage,
		DayRows:           rows,
	}
}

func assertOnboardingCompletionAfterCompletionLeavesTheAccount(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repos := NewRepositories(database)
	onboarding := services.NewOnboardingService(repos.Users)
	onboarding.BindOwnerSessionTx(ownerSessionTxRunner(repos), func(tx services.DayLogRepository) services.OnboardingUserRepository {
		return repos.Users.OnTransactionOf(tx.(*DailyLogRepository))
	})

	userID := createDailyLogTestUser(t, database, "onboarding-completion-after-completion@example.com")
	session := services.WithOwnerSession(ctx, userID, 1)
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)

	if err := onboarding.SaveStep1(session, userID, start); err != nil {
		t.Fatalf("step 1: %v", err)
	}
	if _, _, err := onboarding.SaveStep2(session, userID, 28, 5, true, false, models.UsageGoalHealth); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if _, err := onboarding.CompleteOnboardingForUser(session, userID, now, time.UTC, "en"); err != nil {
		t.Fatalf("complete: %v", err)
	}
	completed := loadCompletedOnboardingState(t, database, userID)

	otherWeekStart := models.WeekStartMonday
	if completed.WeekStartsOn == models.WeekStartMonday {
		otherWeekStart = models.WeekStartSunday
	}
	otherStart := start.AddDate(0, 0, -20)
	err := repos.Users.CompleteOnboarding(ctx, userID, &otherStart, otherStart.AddDate(0, 0, 4), true, "de", otherWeekStart)
	if !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("expected a second completion to match no row on a completed account, got %v", err)
	}
	if got := loadCompletedOnboardingState(t, database, userID); got != completed {
		t.Fatalf("a second completion rewrote the completed account: before %+v, after %+v", completed, got)
	}

	if _, err := onboarding.CompleteOnboardingForUser(session, userID, now, time.UTC, "de"); !errors.Is(err, services.ErrOnboardingCompletionNotNeeded) {
		t.Fatalf("expected ErrOnboardingCompletionNotNeeded from the service, got %v", err)
	}
	if got := loadCompletedOnboardingState(t, database, userID); got != completed {
		t.Fatalf("the service's second completion rewrote the completed account: before %+v, after %+v", completed, got)
	}
}
