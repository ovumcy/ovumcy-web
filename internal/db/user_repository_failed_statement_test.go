package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// failNthStatement makes the nth query or update on table, counted from here,
// fail with the returned error. gorm runs a failed statement's callbacks but
// sends nothing to the database.
func failNthStatement(t *testing.T, database *gorm.DB, kind string, table string, nth int) error {
	t.Helper()
	injected := errors.New("injected " + kind + " failure on " + table)
	seen := 0
	fail := func(tx *gorm.DB) {
		if tx.Statement.Table != table {
			return
		}
		if seen++; seen == nth {
			_ = tx.AddError(injected)
		}
	}
	name := "test:fail_nth_" + kind
	var err error
	if kind == "update" {
		err = database.Callback().Update().Before("gorm:update").Register(name, fail)
	} else {
		err = database.Callback().Query().Before("gorm:query").Register(name, fail)
	}
	if err != nil {
		t.Fatalf("register callback: %v", err)
	}
	return injected
}

// "No accounts", "no such address" and an empty operator list are answers; a
// read that failed is none of them.
func TestAccountReadsReportAFailedReadInsteadOfAnEmptyAnswer(t *testing.T) {
	repo := openRegistrationRepositoryForTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if count, err := repo.CountUsers(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("CountUsers = %d, %v; want the failed read", count, err)
	}
	if summaries, err := repo.ListOperatorUserSummaries(ctx); !errors.Is(err, context.Canceled) || summaries != nil {
		t.Errorf("ListOperatorUserSummaries = %v, %v; want the failed read and no list", summaries, err)
	}
	if exists, err := repo.ExistsByNormalizedEmail(ctx, "anyone@example.com"); !errors.Is(err, context.Canceled) {
		t.Errorf("ExistsByNormalizedEmail = %t, %v; want the failed read", exists, err)
	}
}

func TestSetUserEmailByIDAndRevokeSessionsRefusesNoAccountBeforeTheFence(t *testing.T) {
	repo := openRegistrationRepositoryForTest(t)
	fence := &refusingCalendarFeedFence{}
	repo.calendarFeedFence = fence

	rehomed, err := repo.SetUserEmailByIDAndRevokeSessions(context.Background(), 0, "", "new@example.com")
	if rehomed || !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("re-homing no account = %t, %v; want the refusal", rehomed, err)
	}
	if fence.sessions != 0 {
		t.Fatalf("the fence recorded %d revocation(s) that never happened", fence.sessions)
	}
}

func TestCreateUserWithSymptomsRefusesATakenAddressAndSeedsNothing(t *testing.T) {
	repo := openRegistrationRepositoryForTest(t)
	ctx := context.Background()
	account := func() *models.User {
		return &models.User{Email: "taken@example.com", PasswordHash: "hash", Role: models.RoleOwner, CreatedAt: time.Now().UTC()}
	}
	if err := repo.Create(ctx, account()); err != nil {
		t.Fatalf("create the first account: %v", err)
	}

	err := repo.CreateUserWithSymptoms(ctx, account(), []models.SymptomType{{Name: "Cramps", Icon: "A", Color: "#FF7755"}})
	var taken *UniqueConstraintError
	if !errors.As(err, &taken) {
		t.Fatalf("want the taken address, got %v", err)
	}
	for table, want := range map[string]int64{"users": 1, "symptom_types": 0} {
		var rows int64
		if err := repo.database.Table(table).Count(&rows).Error; err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if rows != want {
			t.Errorf("%s holds %d row(s), want %d", table, rows, want)
		}
	}
}

// The wipe locks the owner's row before it deletes anything: without that lock
// it must not go on.
func TestClearAllDataErasesNothingWhenTheOwnerRowCannotBeLocked(t *testing.T) {
	repo := openRegistrationRepositoryForTest(t)
	ctx := context.Background()
	ownerID, _, dayID := seedOnboardingOwnerWithExistingDay(t, repo)
	before, err := repo.FindByID(ctx, ownerID)
	if err != nil {
		t.Fatalf("load owner: %v", err)
	}

	injected := failNthStatement(t, repo.database, "query", "users", 1)
	if err := repo.ClearAllDataAndResetSettings(ctx, ownerID, before.AuthSessionVersion); !errors.Is(err, injected) {
		t.Fatalf("want the failed lock back, got %v", err)
	}

	after, err := repo.FindByID(ctx, ownerID)
	if err != nil {
		t.Fatalf("reload owner: %v", err)
	}
	if after.AuthSessionVersion != before.AuthSessionVersion {
		t.Errorf("a wipe that erased nothing moved the session version from %d to %d", before.AuthSessionVersion, after.AuthSessionVersion)
	}
	if err := repo.database.First(&models.DailyLog{}, dayID).Error; err != nil {
		t.Errorf("the day is gone after a failed wipe: %v", err)
	}
}

// The period fill shares completion's transaction: a day it cannot read or
// mark leaves the account not onboarded and every day as it was.
func TestCompleteOnboardingRollsBackTheFillWhenOneDayFails(t *testing.T) {
	for name, fault := range map[string]struct {
		kind string
		nth  int
	}{
		"the second day's read fails":    {"query", 2},
		"marking the existing day fails": {"update", 1},
	} {
		t.Run(name, func(t *testing.T) {
			repo := openRegistrationRepositoryForTest(t)
			ctx := context.Background()
			ownerID, startDay, dayID := seedOnboardingOwnerWithExistingDay(t, repo)
			var before models.DailyLog
			if err := repo.database.First(&before, dayID).Error; err != nil {
				t.Fatalf("load day: %v", err)
			}

			injected := failNthStatement(t, repo.database, fault.kind, "daily_logs", fault.nth)
			err := repo.CompleteOnboarding(ctx, ownerID, &startDay, startDay.AddDate(0, 0, 2), true, "", "")
			if !errors.Is(err, injected) {
				t.Fatalf("want the failed statement back, got %v", err)
			}

			owner, err := repo.FindByID(ctx, ownerID)
			if err != nil {
				t.Fatalf("reload owner: %v", err)
			}
			if owner.OnboardingCompleted {
				t.Error("a failed completion left the account onboarded")
			}
			var days []models.DailyLog
			if err := repo.database.Where("user_id = ?", ownerID).Find(&days).Error; err != nil {
				t.Fatalf("list days: %v", err)
			}
			if len(days) != 1 || days[0].ID != dayID || days[0].IsPeriod != before.IsPeriod {
				t.Errorf("a failed completion left %+v, want only the day as it was", days)
			}
		})
	}
}
