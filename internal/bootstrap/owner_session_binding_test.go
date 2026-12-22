package bootstrap

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestBuildDependenciesBindsTheEgressAndOnboardingWritesToTheOwnerSession: the
// services the handler gets from BuildDependencies refuse a feed mint, a
// webhook save, an onboarding, settings, symptom and cycle-day reminder write
// from a session a revocation has since bumped. Unbound, the services refuse a
// request's owner session or, for the fenced ones, run unchecked, so this is
// what proves production binds every one.
func TestBuildDependenciesBindsTheEgressAndOnboardingWritesToTheOwnerSession(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "owner-session-binding.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	repositories, _ := BuildRepositories(database, "")
	deps := BuildDependencies(repositories, []byte("0123456789abcdef0123456789abcdef"), nil, Options{CalendarFeedEnabled: true})

	owner := models.User{Email: "binding@example.com", PasswordHash: "test-hash", Role: models.RoleOwner, CycleLength: 28, PeriodLength: 5, AuthSessionVersion: 2, CreatedAt: time.Now().UTC()}
	if err := database.Create(&owner).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}
	stale := services.WithOwnerSession(context.Background(), owner.ID, 1)

	if _, err := deps.CalendarFeedSettings.GenerateFeedToken(stale, owner.ID, services.CalendarFeedLinkOptions{}, nil); !errors.Is(err, services.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale feed mint to be refused, got %v", err)
	}
	form := services.WebhookSettingsFormUpdate{Enabled: true, URL: "https://hooks.example.com/x", URLProvided: true}
	if err := deps.WebhookSettingsService.SaveWebhookSettingsFromForm(stale, owner.ID, form); !errors.Is(err, services.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale webhook save to be refused, got %v", err)
	}
	if err := deps.OnboardingService.SaveStep1(stale, owner.ID, time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)); !errors.Is(err, services.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale onboarding write to be refused, got %v", err)
	}
	if _, err := deps.SettingsService.PersistTimezone(stale, owner.ID, "", "Europe/Berlin"); !errors.Is(err, services.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale settings write to be refused, got %v", err)
	}
	if _, err := deps.SymptomService.CreateSymptomForUser(stale, owner.ID, "Binding check", "", "#112233"); !errors.Is(err, services.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale symptom write to be refused, got %v", err)
	}
	rule := models.CycleDayReminderInput{CycleDay: 3, RemindAtHour: 9}
	if err := deps.CycleDayReminders.Create(stale, owner.ID, rule); !errors.Is(err, services.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale reminder create to be refused, got %v", err)
	}
	if rules, err := repositories.CycleDayReminders.ListByUser(context.Background(), owner.ID); err != nil || len(rules) != 0 {
		t.Fatalf("expected no reminder written by the stale session, got %d (%v)", len(rules), err)
	}
	current := services.WithOwnerSession(context.Background(), owner.ID, 2)
	if err := deps.CycleDayReminders.Create(current, owner.ID, rule); err != nil {
		t.Fatalf("expected the current session's reminder create to commit, got %v", err)
	}
	bindUsers := onboardingUsersOnTxHandle(db.NewUserRepository(nil))
	if bindUsers(&db.DailyLogRepository{}) == nil || bindUsers(nil) != nil {
		t.Fatal("expected only the database handle to get a transaction-bound user repository")
	}
}
