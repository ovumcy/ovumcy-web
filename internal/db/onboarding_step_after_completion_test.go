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

// A step submitted after the account completed onboarding (a second tab, a late
// resubmit) writes nothing: the completed account's answers, its last period
// start included, stay as the completion left them.

func TestOnboardingStepAfterCompletionLeavesTheAccountSQLite(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "onboarding-step-after-completion.db"))
	assertOnboardingStepAfterCompletionLeavesTheAccount(t, database)
}

func TestOnboardingStepAfterCompletionLeavesTheAccountPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	assertOnboardingStepAfterCompletionLeavesTheAccount(t, database)
}

type onboardingAnswers struct {
	LastPeriodStart *time.Time
	CycleLength     int
	PeriodLength    int
	AutoPeriodFill  bool
	IrregularCycle  bool
	UsageGoal       string
	Completed       bool
}

func loadOnboardingAnswers(t *testing.T, database *gorm.DB, userID uint) onboardingAnswers {
	t.Helper()
	var user models.User
	if err := database.Select("id", "last_period_start", "cycle_length", "period_length", "auto_period_fill", "irregular_cycle", "usage_goal", "onboarding_completed").
		Where("id = ?", userID).First(&user).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	answers := onboardingAnswers{
		CycleLength:    user.CycleLength,
		PeriodLength:   user.PeriodLength,
		AutoPeriodFill: user.AutoPeriodFill,
		IrregularCycle: user.IrregularCycle,
		UsageGoal:      user.UsageGoal,
		Completed:      user.OnboardingCompleted,
	}
	if user.LastPeriodStart != nil {
		start := user.LastPeriodStart.UTC()
		answers.LastPeriodStart = &start
	}
	return answers
}

func assertOnboardingStepAfterCompletionLeavesTheAccount(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repos := NewRepositories(database)
	onboarding := services.NewOnboardingService(repos.Users)
	onboarding.BindOwnerSessionTx(ownerSessionTxRunner(repos), func(tx services.DayLogRepository) services.OnboardingUserRepository {
		return repos.Users.OnTransactionOf(tx.(*DailyLogRepository))
	})

	userID := createDailyLogTestUser(t, database, "onboarding-after-completion@example.com")
	session := services.WithOwnerSession(ctx, userID, 1)
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)

	// Tab one: both steps and the completion.
	if err := onboarding.SaveStep1(session, userID, start); err != nil {
		t.Fatalf("step 1: %v", err)
	}
	if _, _, err := onboarding.SaveStep2(session, userID, 28, 5, true, false, models.UsageGoalHealth); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if _, err := onboarding.CompleteOnboardingForUser(session, userID, now, time.UTC, "en"); err != nil {
		t.Fatalf("complete: %v", err)
	}
	completed := loadOnboardingAnswers(t, database, userID)
	if !completed.Completed || completed.LastPeriodStart == nil {
		t.Fatalf("expected a completed account with a start, got %+v", completed)
	}

	// Tab two, still on the form, submits other answers.
	late := map[string]func() error{
		"step 2 with another body": func() error {
			_, _, err := onboarding.SaveStep2(session, userID, 35, 7, false, true, models.UsageGoalTrying)
			return err
		},
		"step 1 with another date": func() error {
			return onboarding.SaveStep1(session, userID, start.AddDate(0, 0, -20))
		},
		"step 1 skipped": func() error { return onboarding.SkipStep1(session, userID) },
	}
	for name, write := range late {
		if err := write(); !errors.Is(err, services.ErrOnboardingCompletionNotNeeded) {
			t.Fatalf("%s: expected ErrOnboardingCompletionNotNeeded, got %v", name, err)
		}
		got := loadOnboardingAnswers(t, database, userID)
		if got.Completed != completed.Completed || got.CycleLength != completed.CycleLength || got.PeriodLength != completed.PeriodLength ||
			got.AutoPeriodFill != completed.AutoPeriodFill || got.IrregularCycle != completed.IrregularCycle || got.UsageGoal != completed.UsageGoal ||
			got.LastPeriodStart == nil || !got.LastPeriodStart.Equal(*completed.LastPeriodStart) {
			t.Fatalf("%s rewrote the completed account: before %+v, after %+v", name, completed, got)
		}
	}

	// The repository itself refuses the step on a completed account.
	if err := repos.Users.SaveOnboardingStep2(ctx, userID, 35, 7, false, true, models.UsageGoalTrying); !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("expected the step-2 write to match no row on a completed account, got %v", err)
	}
	if err := repos.Users.ClearOnboardingStart(ctx, userID); !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("expected the step-1 clear to match no row on a completed account, got %v", err)
	}
}
