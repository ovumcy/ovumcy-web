package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// assertNoReminderWriteOutlivesClearData: a cycle-day reminder create or edit
// bound to the session version clear-data revoked writes nothing after the
// wipe, and a repository bound to one owner refuses a write of another's rows.
func assertNoReminderWriteOutlivesClearData(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	repos := NewRepositories(database)
	userID := createDailyLogTestUser(t, database, "reminder-after-wipe@example.com")
	otherID := createDailyLogTestUser(t, database, "reminder-other-owner@example.com")
	rule := models.CycleDayReminderInput{CycleDay: 5, RemindAtHour: 8, Label: "iron"}

	if err := repos.Users.ClearAllDataAndResetSettings(ctx, userID, 1); err != nil {
		t.Fatalf("clear data: %v", err)
	}
	stale := repos.CycleDayReminders.UnderOwnerSession(userID, 1)
	if err := stale.Create(ctx, userID, rule); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale create to be refused, got %v", err)
	}
	if rules, err := repos.CycleDayReminders.ListByUser(ctx, userID); err != nil || len(rules) != 0 {
		t.Fatalf("expected no rule to outlive the wipe, got %d (%v)", len(rules), err)
	}

	current := repos.CycleDayReminders.UnderOwnerSession(userID, 2)
	if err := current.Create(ctx, userID, rule); err != nil {
		t.Fatalf("expected the current session's create to commit, got %v", err)
	}
	rules, err := repos.CycleDayReminders.ListByUser(ctx, userID)
	if err != nil || len(rules) != 1 {
		t.Fatalf("expected one rule, got %d (%v)", len(rules), err)
	}
	edited := models.CycleDayReminderInput{CycleDay: 9, RemindAtHour: 20, Label: "edited"}
	if err := stale.Update(ctx, userID, rules[0].ID, edited); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the stale update to be refused, got %v", err)
	}
	if err := current.Update(ctx, userID, rules[0].ID, edited); err != nil {
		t.Fatalf("expected the current session's update to commit, got %v", err)
	}
	if rules, _ = repos.CycleDayReminders.ListByUser(ctx, userID); rules[0].Label != "edited" {
		t.Fatalf("expected the current session's edit to land, got %q", rules[0].Label)
	}

	boundToOther := repos.CycleDayReminders.UnderOwnerSession(otherID, 1)
	if err := boundToOther.Create(ctx, userID, rule); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected a create of another owner's rules to be refused, got %v", err)
	}
	if err := boundToOther.Update(ctx, userID, rules[0].ID, rule); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected an update of another owner's rule to be refused, got %v", err)
	}
	if rules, _ = repos.CycleDayReminders.ListByUser(ctx, userID); len(rules) != 1 || rules[0].Label != "edited" {
		t.Fatalf("expected the refused writes to leave the rule as it was, got %+v", rules)
	}

	// The user repository's fenced writes compare the same way.
	if err := repos.Users.UnderOwnerSession(otherID, 1).ClearCalendarFeedToken(ctx, userID); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected a fenced write of another owner's row to be refused, got %v", err)
	}
	if err := repos.Users.UnderOwnerSession(userID, 2).ClearCalendarFeedToken(ctx, userID); err != nil {
		t.Fatalf("expected the bound owner's fenced write to commit, got %v", err)
	}
	if err := repos.Users.UnderOwnerSession(userID, 2).Create(ctx, &models.User{Email: "bound-create@example.com", PasswordHash: "x", Role: models.RoleOwner}); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
		t.Fatalf("expected a bound repository to refuse an account creation, got %v", err)
	}
}

func TestNoReminderWriteOutlivesClearDataOnSQLite(t *testing.T) {
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "reminder-wipe.db")))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	assertNoReminderWriteOutlivesClearData(t, database)
}

func TestNoReminderWriteOutlivesClearDataOnPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	assertNoReminderWriteOutlivesClearData(t, database)
}

func TestSymptomReadsRefuseAZeroOwner(t *testing.T) {
	repo := NewSymptomRepository(nil)
	ctx := context.Background()
	if _, err := repo.CountBuiltinByUser(ctx, 0); !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("CountBuiltinByUser: expected the zero owner refused, got %v", err)
	}
	if _, err := repo.CountByUserAndIDs(ctx, 0, []uint{1}); !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("CountByUserAndIDs: expected the zero owner refused, got %v", err)
	}
	if _, err := repo.ListByUser(ctx, 0); !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("ListByUser: expected the zero owner refused, got %v", err)
	}
	if _, err := repo.FindByIDForUser(ctx, 1, 0); !errors.Is(err, ErrUserOwnerRequired) {
		t.Fatalf("FindByIDForUser: expected the zero owner refused, got %v", err)
	}
}
