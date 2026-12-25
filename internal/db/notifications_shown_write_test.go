package db

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The writes behind the outdated notification forms (WEB-657): a pinned removal
// and a guarded rule write refuse a row changed meanwhile and write nothing.
func TestOutdatedNotificationWritesAreRefusedByTheStore(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		users := openWebhookRepoForTest(t)
		assertOutdatedNotificationWritesRefused(t, users)
	})
	t.Run("postgres", func(t *testing.T) {
		users := NewUserRepository(openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
		assertOutdatedNotificationWritesRefused(t, users)
	})
}

func assertOutdatedNotificationWritesRefused(t *testing.T, users *UserRepository) {
	t.Helper()
	ctx := context.Background()
	rules := NewCycleDayReminderRepository(users.database)
	user := createUserForTimezoneTest(t, users, "shown-writes@example.com")
	save := func(sealed string) {
		t.Helper()
		if err := users.SaveWebhookSettings(ctx, user.ID, models.WebhookSettingsColumns{Enabled: true, EncryptedURL: sealed, NotifyPeriod: true, ExpectedConfigVersion: reloadUserForWebhook(t, users, user.ID).WebhookConfigVersion}); err != nil {
			t.Fatalf("save webhook: %v", err)
		}
	}

	save("sealed-old")
	read := reloadUserForWebhook(t, users, user.ID).WebhookConfigVersion
	save("sealed-new")
	if err := users.RemoveWebhookDestination(ctx, user.ID, read); !errors.Is(err, models.ErrWebhookConfigVersionChanged) {
		t.Fatalf("removal pinned to an old version: got %v", err)
	}
	after := reloadUserForWebhook(t, users, user.ID)
	if after.WebhookURL != "sealed-new" || !after.WebhookEnabled {
		t.Fatal("a refused removal wrote the row")
	}
	if err := users.RemoveWebhookDestination(ctx, user.ID, after.WebhookConfigVersion); err != nil {
		t.Fatalf("removal pinned to the current version: %v", err)
	}
	if reloadUserForWebhook(t, users, user.ID).WebhookURL != "" {
		t.Fatal("a current removal must remove")
	}

	save("sealed-now")
	rule := createCycleDayRuleForTest(t, rules, user.ID, 5, 9)
	refused := errors.New("refused")
	var seen []string
	guard := func(stored models.CycleDayReminder, sealed string) error {
		seen = append(seen, stored.Label+"|"+sealed)
		return refused
	}
	edit := cycleDayReminderInputForTest(6, 10)
	if err := rules.Create(ctx, user.ID, edit, guard); !errors.Is(err, refused) {
		t.Fatalf("guarded create: got %v", err)
	}
	if _, err := rules.UpdateReportingLabelCleared(ctx, user.ID, rule.ID, edit, guard); !errors.Is(err, refused) {
		t.Fatalf("guarded update: got %v", err)
	}
	if err := rules.Delete(ctx, user.ID, rule.ID, guard); !errors.Is(err, refused) {
		t.Fatalf("guarded delete: got %v", err)
	}
	if len(seen) != 3 || seen[0] != "|sealed-now" || seen[1] != "vitamin|sealed-now" || seen[2] != "vitamin|sealed-now" {
		t.Fatalf("guards must read the stored rule and address, saw %q", seen)
	}
	stored, err := rules.ListByUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}
	if len(stored) != 1 || stored[0].CycleDay != 5 || stored[0].RemindAtHour != 9 {
		t.Fatalf("a refused write changed the rules: %+v", stored)
	}

	pass := func(models.CycleDayReminder, string) error { return nil }
	if err := rules.Delete(ctx, user.ID, rule.ID+1000, pass); !errors.Is(err, ErrCycleDayReminderNotFound) {
		t.Fatalf("guarded delete of a missing rule: got %v", err)
	}
	if err := rules.Delete(ctx, user.ID, rule.ID, pass); err != nil {
		t.Fatalf("delete the guard allows: %v", err)
	}
}
