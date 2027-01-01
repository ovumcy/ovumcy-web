package db

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var _ services.ErasureJournal = (*SQLiteJournal)(nil)

// TestSQLiteDayErasureLeavesNoRemnantInTheWAL: deleting one day and clearing
// one note are erasures too, so the erased note must leave the -wal file as
// soon as the write commits, not at the next automatic checkpoint.
func TestSQLiteDayErasureLeavesNoRemnantInTheWAL(t *testing.T) {
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	now := day.AddDate(0, 0, 2)
	erasures := map[string]func(context.Context, *services.DayService, uint) error{
		"day delete": func(ctx context.Context, days *services.DayService, userID uint) error {
			return days.DeleteDayEntry(ctx, userID, day, time.UTC)
		},
		"note clear": func(ctx context.Context, days *services.DayService, userID uint) error {
			_, err := days.UpsertDayEntryWithAutoFillAt(ctx, userID, day, services.DayEntryInput{Flow: models.FlowNone, Mood: 3}, now, time.UTC)
			return err
		},
	}
	for name, erase := range erasures {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "day-erasure.db")
			database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
			if err != nil {
				t.Fatalf("open sqlite: %v", err)
			}
			sqlDB, err := database.DB()
			if err != nil {
				t.Fatalf("sql.DB: %v", err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })

			repos := NewRepositories(database)
			days := services.NewDayServiceWithTx(repos.DailyLogs, repos.Users, ownerSessionTxRunner(repos))
			days.BindErasureJournal(repos.Journal)
			userID := createDailyLogTestUser(t, database, "day-erasure-remnant@example.com")
			stored, err := repos.Users.FindByID(context.Background(), userID)
			if err != nil {
				t.Fatalf("reload user: %v", err)
			}
			ctx := services.WithOwnerSession(context.Background(), userID, stored.AuthSessionVersion)

			const marker = "erased-day-note-remnant-marker"
			if _, err := days.UpsertDayEntryWithAutoFillAt(ctx, userID, day, services.DayEntryInput{Flow: models.FlowNone, Mood: 3, Notes: marker}, now, time.UTC); err != nil {
				t.Fatalf("write day: %v", err)
			}
			if wal, err := os.ReadFile(path + "-wal"); err != nil || !bytes.Contains(wal, []byte(marker)) {
				t.Fatalf("precondition: expected the note in the -wal before the erasure (err %v)", err)
			}

			if err := erase(ctx, days, userID); err != nil {
				t.Fatalf("erase: %v", err)
			}

			assertNoMarkerInSQLiteFiles(t, path, marker)
		})
	}
}

// TestSQLiteErasureLeavesNoRemnantInTheFile: an erased day must not stay
// readable in the database file. Without secure_delete SQLite only unlinks the
// deleted cells, and their bytes — the owner's notes — survive in free pages
// and cell slack until something reuses them.
func TestSQLiteErasureLeavesNoRemnantInTheFile(t *testing.T) {
	erasures := map[string]func(*UserRepository, models.User) error{
		"clear-data": func(repo *UserRepository, user models.User) error {
			return repo.ClearAllDataAndResetSettings(context.Background(), user.ID, user.AuthSessionVersion)
		},
		"account deletion": func(repo *UserRepository, user models.User) error {
			return repo.DeleteAccountFromAuthSessionVersion(context.Background(), user.ID, user.AuthSessionVersion)
		},
		"operator account deletion": func(repo *UserRepository, user models.User) error {
			return repo.DeleteAccountAndRelatedData(context.Background(), shownAccountOf(user))
		},
	}
	for name, erase := range erasures {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "erasure.db")
			database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
			if err != nil {
				t.Fatalf("open sqlite: %v", err)
			}
			sqlDB, err := database.DB()
			if err != nil {
				t.Fatalf("sql.DB: %v", err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })

			repos := NewRepositories(database)
			ctx := context.Background()
			user := &models.User{
				Email:            "erasure-remnant@example.com",
				PasswordHash:     "hash",
				RecoveryCodeHash: "recovery",
				Role:             models.RoleOwner,
				CycleLength:      models.DefaultCycleLength,
				PeriodLength:     models.DefaultPeriodLength,
				CreatedAt:        time.Now().UTC(),
			}
			if err := repos.Users.Create(ctx, user); err != nil {
				t.Fatalf("create user: %v", err)
			}
			const marker = "erased-note-remnant-marker"
			start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
			for day := range 40 {
				if err := repos.DailyLogs.Create(ctx, &models.DailyLog{
					UserID: user.ID, Date: start.AddDate(0, 0, day), IsPeriod: true,
					Notes: fmt.Sprintf("%s %02d", marker, day), CycleFactorKeys: []string{},
				}); err != nil {
					t.Fatalf("create day %d: %v", day, err)
				}
			}
			stored, err := repos.Users.FindByID(ctx, user.ID)
			if err != nil {
				t.Fatalf("reload user: %v", err)
			}

			if err := erase(repos.Users, stored); err != nil {
				t.Fatalf("erase: %v", err)
			}
			// Read with the pool still open: closing the last connection
			// checkpoints the log on its own, which a copy of a running volume
			// never gets.

			for _, file := range []string{path, path + "-wal"} {
				content, err := os.ReadFile(file)
				if os.IsNotExist(err) {
					continue
				}
				if err != nil {
					t.Fatalf("read %s: %v", filepath.Base(file), err)
				}
				if bytes.Contains(content, []byte(marker)) {
					t.Fatalf("%s still holds an erased day's note", filepath.Base(file))
				}
			}
		})
	}
}

// TestSQLiteReminderDeleteLeavesNoRemnantInTheWAL: a deleted cycle-day
// reminder, or one whose label was blanked, must take the label out of the
// -wal file as soon as the write commits.
func TestSQLiteReminderDeleteLeavesNoRemnantInTheWAL(t *testing.T) {
	erasures := map[string]func(context.Context, *services.CycleDayReminderService, uint, uint) error{
		"rule delete": func(ctx context.Context, reminders *services.CycleDayReminderService, userID uint, ruleID uint) error {
			return reminders.Delete(ctx, userID, ruleID)
		},
		"label clear": func(ctx context.Context, reminders *services.CycleDayReminderService, userID uint, ruleID uint) error {
			return reminders.Update(ctx, userID, ruleID, models.CycleDayReminderInput{CycleDay: 3, RemindAtHour: 9})
		},
	}
	for name, erase := range erasures {
		t.Run(name, func(t *testing.T) {
			assertReminderErasureLeavesNoRemnant(t, erase)
		})
	}
}

func assertReminderErasureLeavesNoRemnant(t *testing.T, erase func(context.Context, *services.CycleDayReminderService, uint, uint) error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reminder-erasure.db")
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	repos := NewRepositories(database)
	reminders := services.NewCycleDayReminderService(repos.CycleDayReminders)
	reminders.BindErasureJournal(repos.Journal)
	userID := createDailyLogTestUser(t, database, "reminder-erasure-remnant@example.com")
	ctx := context.Background()

	const marker = "erased-reminder-label-marker"
	if err := reminders.Create(ctx, userID, models.CycleDayReminderInput{CycleDay: 3, RemindAtHour: 9, Label: marker}); err != nil {
		t.Fatalf("create reminder: %v", err)
	}
	if wal, err := os.ReadFile(path + "-wal"); err != nil || !bytes.Contains(wal, []byte(marker)) {
		t.Fatalf("precondition: expected the label in the -wal before the delete (err %v)", err)
	}
	rules, err := reminders.List(ctx, userID)
	if err != nil || len(rules) != 1 {
		t.Fatalf("list reminders: %v (%d rules)", err, len(rules))
	}

	if err := erase(ctx, reminders, userID, rules[0].ID); err != nil {
		t.Fatalf("erase: %v", err)
	}

	assertNoMarkerInSQLiteFiles(t, path, marker)
}

// TestSQLiteDisplayNameChangeLeavesNoRemnantInTheWAL: a changed or cleared
// display name must take the previous one out of the -wal file as soon as the
// write commits.
func TestSQLiteDisplayNameChangeLeavesNoRemnantInTheWAL(t *testing.T) {
	for name, next := range map[string]string{"change": "Replacement Name", "clear": ""} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "display-name.db")
			database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
			if err != nil {
				t.Fatalf("open sqlite: %v", err)
			}
			sqlDB, err := database.DB()
			if err != nil {
				t.Fatalf("sql.DB: %v", err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })

			repos := NewRepositories(database)
			userID := createDailyLogTestUser(t, database, "display-name-remnant@example.com")
			ctx := context.Background()

			const marker = "erased-display-name-marker"
			if err := repos.Users.UpdateDisplayName(ctx, userID, marker); err != nil {
				t.Fatalf("set display name: %v", err)
			}
			if err := repos.Users.UpdateDisplayName(ctx, userID, "Interim Name"); err != nil {
				t.Fatalf("replace display name: %v", err)
			}
			assertNoMarkerInSQLiteFiles(t, path, marker)

			if err := repos.Users.UpdateDisplayName(ctx, userID, "Second "+marker); err != nil {
				t.Fatalf("set second display name: %v", err)
			}
			if err := repos.Users.UpdateDisplayName(ctx, userID, next); err != nil {
				t.Fatalf("update display name: %v", err)
			}
			assertNoMarkerInSQLiteFiles(t, path, marker)
		})
	}
}

// TestUpdateDisplayNameSurfacesAFailedWrite: a write that fails is reported,
// not followed by the journal cut as if it had committed.
func TestUpdateDisplayNameSurfacesAFailedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "display-name-closed.db")
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	repos := NewRepositories(database)
	userID := createDailyLogTestUser(t, database, "display-name-closed@example.com")
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sql db: %v", err)
	}

	if err := repos.Users.UpdateDisplayName(context.Background(), userID, "Unwritten Name"); err == nil {
		t.Fatal("expected UpdateDisplayName on a closed database to return an error")
	}
}

func assertNoMarkerInSQLiteFiles(t *testing.T, path string, marker string) {
	t.Helper()
	for _, file := range []string{path, path + "-wal", path + "-journal"} {
		content, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", filepath.Base(file), err)
		}
		if bytes.Contains(content, []byte(marker)) {
			t.Fatalf("%s still holds the erased text", filepath.Base(file))
		}
	}
}
