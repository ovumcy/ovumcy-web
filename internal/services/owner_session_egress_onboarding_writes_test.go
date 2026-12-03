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

var ownerSessionEgressTestKey = []byte("0123456789abcdef0123456789abcdef")

// boundEgressServices are the feed and webhook settings services as bootstrap
// wires them: each save bound to the owner-session check its fenced write runs.
func boundEgressServices(database *gorm.DB) (*CalendarFeedSettingsService, *WebhookSettingsService) {
	users := db.NewRepositories(database).Users
	feed := NewCalendarFeedSettingsService(users, ownerSessionEgressTestKey)
	feed.BindOwnerSession(func(userID uint, sessionVersion int) CalendarFeedTokenWriter {
		return users.UnderOwnerSession(userID, sessionVersion)
	})
	webhook := NewWebhookSettingsService(users, ownerSessionEgressTestKey)
	webhook.BindOwnerSession(func(userID uint, sessionVersion int) WebhookSettingsWriter {
		return users.UnderOwnerSession(userID, sessionVersion)
	})
	return feed, webhook
}

// boundOnboardingService is the onboarding service as bootstrap wires it.
func boundOnboardingService(database *gorm.DB) *OnboardingService {
	repositories := db.NewRepositories(database)
	service := NewOnboardingService(repositories.Users)
	service.BindOwnerSessionTx(func(ctx context.Context, fn func(DayLogRepository) error) error {
		return repositories.DailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error {
			return fn(tx)
		})
	}, func(tx DayLogRepository) OnboardingUserRepository {
		return repositories.Users.OnTransactionOf(tx.(*db.DailyLogRepository))
	})
	return service
}

var egressTestWebhookForm = WebhookSettingsFormUpdate{Enabled: true, NotifyPeriod: true, URL: "https://hooks.example.com/ovumcy", URLProvided: true}

// assertEgressWritesHonorOwnerSession: a feed mint and a webhook save from a
// session a revocation has since bumped arm nothing and report the refusal;
// from the current session both land.
func assertEgressWritesHonorOwnerSession(t *testing.T, database *gorm.DB) {
	t.Helper()
	feed, webhook := boundEgressServices(database)
	userID := createDayServiceTestUser(t, database, "egress-owner-session@example.com").ID
	if err := database.Exec(`UPDATE users SET auth_session_version = 2 WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("seed owner: %v", err)
	}

	for name, ctx := range map[string]context.Context{
		"revoked session":  WithOwnerSession(context.Background(), userID, 1),
		"no owner session": context.Background(),
		"another owner":    WithOwnerSession(context.Background(), userID+1, 2),
	} {
		delivered := false
		_, err := feed.GenerateFeedToken(ctx, userID, CalendarFeedLinkOptions{}, func(string, string) error {
			delivered = true
			return nil
		})
		if !errors.Is(err, ErrAuthSessionVersionChanged) || !errors.Is(err, ErrCalendarFeedTokenPersist) {
			t.Fatalf("%s: expected the mint to be refused as a persist failure, got %v", name, err)
		}
		if !delivered {
			t.Fatalf("%s: expected the delivery to run before the refused save", name)
		}
		if err := webhook.SaveWebhookSettingsFromForm(ctx, userID, egressTestWebhookForm); !errors.Is(err, ErrAuthSessionVersionChanged) {
			t.Fatalf("%s: expected the webhook save to be refused, got %v", name, err)
		}
		owner := loadOwnerPreferences(t, database, userID)
		if owner.CalendarFeedSelector != "" || owner.WebhookURL != "" || owner.WebhookEnabled {
			t.Fatalf("%s: expected the refused writes to arm nothing, got selector %q url set %v enabled %v",
				name, owner.CalendarFeedSelector, owner.WebhookURL != "", owner.WebhookEnabled)
		}
	}

	current := WithOwnerSession(context.Background(), userID, 2)
	if _, err := feed.GenerateFeedToken(current, userID, CalendarFeedLinkOptions{}, nil); err != nil {
		t.Fatalf("expected the current session's mint to land, got %v", err)
	}
	if err := webhook.SaveWebhookSettingsFromForm(current, userID, egressTestWebhookForm); err != nil {
		t.Fatalf("expected the current session's webhook save to land, got %v", err)
	}
	owner := loadOwnerPreferences(t, database, userID)
	if owner.CalendarFeedSelector == "" || owner.WebhookURL == "" || !owner.WebhookEnabled {
		t.Fatalf("expected the current session's writes to arm the feed and the endpoint, got selector %q url set %v enabled %v",
			owner.CalendarFeedSelector, owner.WebhookURL != "", owner.WebhookEnabled)
	}
}

func TestEgressWritesHonorOwnerSessionOnSQLite(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	assertEgressWritesHonorOwnerSession(t, database)
}

func TestEgressWritesHonorOwnerSessionOnPostgres(t *testing.T) {
	_, database := newDayServicePostgresIntegration(t)
	assertEgressWritesHonorOwnerSession(t, database)
}

// TestEgressWritesRefuseABinderThatYieldsNoWriter: a bound save whose binder
// yields no writer is refused instead of writing through the unchecked
// repository.
func TestEgressWritesRefuseABinderThatYieldsNoWriter(t *testing.T) {
	feed := NewCalendarFeedSettingsService(nil, ownerSessionEgressTestKey)
	feed.BindOwnerSession(func(uint, int) CalendarFeedTokenWriter { return nil })
	if _, err := feed.GenerateFeedToken(ownerCtx(1), 1, CalendarFeedLinkOptions{}, nil); !errors.Is(err, ErrCalendarFeedTokenPersist) || errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the mint to be refused as a plain persist failure, got %v", err)
	}
	webhook := NewWebhookSettingsService(nil, ownerSessionEgressTestKey)
	webhook.BindOwnerSession(func(uint, int) WebhookSettingsWriter { return nil })
	if err := webhook.withinOwnerSession(ownerCtx(1), 1, func(WebhookSettingsWriter) error {
		t.Fatal("expected no write to run")
		return nil
	}); !errors.Is(err, errOwnerTxHandleUnsupported) {
		t.Fatalf("expected the webhook save to be refused, got %v", err)
	}
}

type onboardingWrite struct {
	name  string
	write func(ctx context.Context, service *OnboardingService, userID uint) error
}

var ownerSessionOnboardingStart = time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)

var ownerSessionOnboardingWrites = []onboardingWrite{
	{"step 1", func(ctx context.Context, service *OnboardingService, userID uint) error {
		return service.SaveStep1(ctx, userID, ownerSessionOnboardingStart)
	}},
	{"step 2", func(ctx context.Context, service *OnboardingService, userID uint) error {
		_, _, err := service.SaveStep2(ctx, userID, 31, 6, true, false, models.UsageGoalAvoid)
		return err
	}},
	{"completion", func(ctx context.Context, service *OnboardingService, userID uint) error {
		_, err := service.CompleteOnboardingForUser(ctx, userID, ownerSessionOnboardingStart.AddDate(0, 0, 10), time.UTC, "en")
		return err
	}},
}

func countOwnerDayLogs(t *testing.T, database *gorm.DB, userID uint) int64 {
	t.Helper()
	var count int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
		t.Fatalf("count day logs: %v", err)
	}
	return count
}

// assertOnboardingWritesHonorOwnerSession: every onboarding write from a
// session a revocation has since bumped writes nothing (no answer, no seeded
// day, no completion) and reports the refusal; from the current session they
// land.
func assertOnboardingWritesHonorOwnerSession(t *testing.T, database *gorm.DB) {
	t.Helper()
	service := boundOnboardingService(database)
	userID := createDayServiceTestUser(t, database, "onboarding-owner-session@example.com").ID
	seeded := ownerSessionOnboardingStart.AddDate(0, 0, -30)
	if err := database.Exec(`UPDATE users SET auth_session_version = 2, onboarding_completed = ?, last_period_start = ? WHERE id = ?`, false, seeded, userID).Error; err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	before := loadOwnerPreferences(t, database, userID)

	stale := WithOwnerSession(context.Background(), userID, 1)
	writes := append([]onboardingWrite{{"skip step 1", func(ctx context.Context, service *OnboardingService, userID uint) error {
		return service.SkipStep1(ctx, userID)
	}}}, ownerSessionOnboardingWrites...)
	for _, write := range writes {
		if err := write.write(stale, service, userID); !errors.Is(err, ErrAuthSessionVersionChanged) {
			t.Fatalf("%s: expected the revoked session's write to be refused, got %v", write.name, err)
		}
	}
	after := loadOwnerPreferences(t, database, userID)
	if after.OnboardingCompleted || after.LastPeriodStart == nil || !after.LastPeriodStart.Equal(*before.LastPeriodStart) ||
		after.CycleLength != before.CycleLength || after.PeriodLength != before.PeriodLength || after.UsageGoal != before.UsageGoal {
		t.Fatalf("expected the refused writes to write nothing, before %+v after %+v", before, after)
	}
	if count := countOwnerDayLogs(t, database, userID); count != 0 {
		t.Fatalf("expected the refused completion to seed no day, got %d", count)
	}

	current := WithOwnerSession(context.Background(), userID, 2)
	for _, write := range ownerSessionOnboardingWrites {
		if err := write.write(current, service, userID); err != nil {
			t.Fatalf("%s: expected the current session's write to land, got %v", write.name, err)
		}
	}
	after = loadOwnerPreferences(t, database, userID)
	if !after.OnboardingCompleted || after.LastPeriodStart == nil || !after.LastPeriodStart.Equal(ownerSessionOnboardingStart) ||
		after.CycleLength != 31 || after.PeriodLength != 6 || after.UsageGoal != models.UsageGoalAvoid {
		t.Fatalf("expected the current session's writes to land, got %+v", after)
	}
	if count := countOwnerDayLogs(t, database, userID); count == 0 {
		t.Fatal("expected the completion to seed the first period")
	}
}

func TestOnboardingWritesHonorOwnerSessionOnSQLite(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	assertOnboardingWritesHonorOwnerSession(t, database)
}

func TestOnboardingWritesHonorOwnerSessionOnPostgres(t *testing.T) {
	_, database := newDayServicePostgresIntegration(t)
	assertOnboardingWritesHonorOwnerSession(t, database)
}

// TestCheckedTxRefusesAnOnboardingWriteItsHandleCannotMake: a checked
// transaction whose handle yields no user repository refuses the write instead
// of writing through the base repository beside the transaction.
func TestCheckedTxRefusesAnOnboardingWriteItsHandleCannotMake(t *testing.T) {
	handle := &checkedOnlyTxLogs{}
	runner := func(ctx context.Context, fn func(DayLogRepository) error) error { return fn(handle) }
	writes := append([]onboardingWrite{{"skip step 1", func(ctx context.Context, service *OnboardingService, userID uint) error {
		return service.SkipStep1(ctx, userID)
	}}}, ownerSessionOnboardingWrites...)
	for name, txUsers := range map[string]func(DayLogRepository) OnboardingUserRepository{
		"no binder":          nil,
		"binder yields none": func(DayLogRepository) OnboardingUserRepository { return nil },
	} {
		service := NewOnboardingService(nil)
		service.BindOwnerSessionTx(runner, txUsers)
		for _, write := range writes {
			if err := write.write(ownerCtx(1), service, 1); !errors.Is(err, errOwnerTxHandleUnsupported) {
				t.Fatalf("%s / %s: expected the write to be refused, got %v", name, write.name, err)
			}
		}
	}
}
