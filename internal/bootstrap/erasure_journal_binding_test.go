package bootstrap

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestBuildDependenciesCutsTheWALAfterOwnerErasures: the day and reminder
// services BuildDependencies hands the handlers truncate the SQLite WAL after a
// day delete and a reminder delete. Tests that bind the journal by hand cannot
// see a dropped bind in the composition root; this one can.
func TestBuildDependenciesCutsTheWALAfterOwnerErasures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "erasure-binding.db")
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: path})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	repositories, _ := BuildRepositories(database, "")
	deps := BuildDependencies(repositories, []byte("0123456789abcdef0123456789abcdef"), nil, Options{})

	owner := models.User{Email: "erasure-binding@example.com", PasswordHash: "test-hash", Role: models.RoleOwner, CycleLength: 28, PeriodLength: 5, AuthSessionVersion: 1, CreatedAt: time.Now().UTC()}
	if err := database.Create(&owner).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}
	ctx := services.WithOwnerSession(context.Background(), owner.ID, 1)

	walHolds := func(marker string) bool {
		t.Helper()
		content, err := os.ReadFile(path + "-wal")
		if os.IsNotExist(err) {
			return false
		}
		if err != nil {
			t.Fatalf("read -wal: %v", err)
		}
		return bytes.Contains(content, []byte(marker))
	}

	const reminderMarker = "binding-reminder-label-marker"
	if err := deps.CycleDayReminders.Create(ctx, owner.ID, models.CycleDayReminderInput{CycleDay: 3, RemindAtHour: 9, Label: reminderMarker}); err != nil {
		t.Fatalf("create reminder: %v", err)
	}
	rules, err := deps.CycleDayReminders.List(ctx, owner.ID)
	if err != nil || len(rules) != 1 || !walHolds(reminderMarker) {
		t.Fatalf("precondition: one rule with its label in the -wal (%d rules, %v)", len(rules), err)
	}
	if err := deps.CycleDayReminders.Delete(ctx, owner.ID, rules[0].ID); err != nil {
		t.Fatalf("delete reminder: %v", err)
	}
	if walHolds(reminderMarker) {
		t.Fatal("the production reminder service left the deleted label in the -wal")
	}

	const noteMarker = "binding-day-note-marker"
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	if _, err := deps.DayService.UpsertDayEntryWithAutoFillAt(ctx, owner.ID, day, services.DayEntryInput{Flow: models.FlowNone, Mood: 3, Notes: noteMarker}, day.AddDate(0, 0, 2), time.UTC); err != nil {
		t.Fatalf("write day: %v", err)
	}
	if !walHolds(noteMarker) {
		t.Fatal("precondition: expected the note in the -wal")
	}
	if err := deps.DayService.DeleteDayEntry(ctx, owner.ID, day, time.UTC); err != nil {
		t.Fatalf("delete day: %v", err)
	}
	if walHolds(noteMarker) {
		t.Fatal("the production day service left the deleted note in the -wal")
	}
}
