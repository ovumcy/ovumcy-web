package db

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

type migration052Row struct {
	CervicalMucus   string
	MucusSensation  string
	MucusAppearance string
}

const noBreakSpace = string(rune(0x00a0))

// TestMigration052MapsMixedCaseAndPaddedCervicalMucus replays migration 052 on
// both engines over days whose cervical_mucus differs from the vocabulary only
// in case or in ASCII whitespace and the no-break space. Those days, and a
// canonical value still on a none/none pair, get 051's mapping and a canonical
// cervical_mucus. A day whose pair is already set and an out-of-vocabulary
// value keep every column, and a second replay changes nothing.
func TestMigration052MapsMixedCaseAndPaddedCervicalMucus(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		ctx := context.Background()
		database := store.open(t)
		user := createUserForTimezoneTest(t, NewUserRepository(database), "migration-052@example.com")
		repo := NewDailyLogRepository(database)

		seeds := []migration052Row{
			{"Eggwhite", "none", "none"},
			{" dry", "none", "none"},
			{"MOIST  ", "none", "none"},
			{" Creamy ", "none", "none"},
			{"dry\r\n", "none", "none"},
			{"\tEggWhite", "none", "none"},
			{"moist" + noBreakSpace, "none", "none"},
			{"\vCreamy\f", "none", "none"},
			// Canonical value on a pair 051 never reached.
			{"dry", "none", "none"},
			// Canonical value with the pair a post-051 write stores.
			{"creamy", "none", "creamy"},
			// The pair is already set: the save path owns cervical_mucus here.
			{"Eggwhite", "wet", "none"},
			// Outside the vocabulary.
			{"sticky", "none", "none"},
			{"egg white", "none", "none"},
			{" NONE ", "none", "none"},
			// Padding outside 052's trim set: the row stays, the reader maps it
			// (TestStoredDayFieldsReadNormalisedOnSQLite).
			{" dry", "none", "none"},
			{"\u0085creamy", "none", "none"},
		}
		want := []migration052Row{
			{"eggwhite", "none", "stretchy"},
			{"dry", "dry", "none"},
			{"moist", "moist", "none"},
			{"creamy", "none", "creamy"},
			{"dry", "dry", "none"},
			{"eggwhite", "none", "stretchy"},
			{"moist", "moist", "none"},
			{"creamy", "none", "creamy"},
			{"dry", "dry", "none"},
			seeds[9],
			seeds[10],
			seeds[11],
			seeds[12],
			seeds[13],
			seeds[14],
			seeds[15],
		}

		start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
		for index, seed := range seeds {
			entry := models.DailyLog{UserID: user.ID, Date: start.AddDate(0, 0, index)}
			if err := repo.Create(ctx, &entry); err != nil {
				t.Fatalf("seed day %d: %v", index, err)
			}
			// Raw write: the repository never stores a non-canonical value.
			if err := database.Exec(
				`UPDATE daily_logs SET cervical_mucus = ?, mucus_sensation = ?, mucus_appearance = ? WHERE id = ?`,
				seed.CervicalMucus, seed.MucusSensation, seed.MucusAppearance, entry.ID,
			).Error; err != nil {
				t.Fatalf("store raw values for day %d: %v", index, err)
			}
		}

		reopened := replayMigration052(t, store, database)
		assertMigration052Rows(t, reopened, user.ID, start, seeds, want)

		replayed := replayMigration052(t, store, reopened)
		assertMigration052Rows(t, replayed, user.ID, start, seeds, want)
	})
}

func replayMigration052(t *testing.T, store migrationReplayStore, database *gorm.DB) *gorm.DB {
	t.Helper()
	if err := database.Exec(`DELETE FROM schema_migrations WHERE version = ?`, "052").Error; err != nil {
		t.Fatalf("delete the migration 052 record: %v", err)
	}
	closeForMigrationReplay(t, database)
	reopened := store.open(t)
	store.assertMigrationsApplied(t, reopened)
	return reopened
}

func assertMigration052Rows(t *testing.T, database *gorm.DB, userID uint, start time.Time, seeds, want []migration052Row) {
	t.Helper()
	for index, expected := range want {
		var row migration052Row
		if err := database.Raw(
			`SELECT cervical_mucus, mucus_sensation, mucus_appearance FROM daily_logs WHERE user_id = ? AND date = ?`,
			userID, start.AddDate(0, 0, index),
		).Scan(&row).Error; err != nil {
			t.Fatalf("read day %d: %v", index, err)
		}
		if row != expected {
			t.Errorf("day %d (seeded %+v): got %+v, want %+v", index, seeds[index], row, expected)
		}
	}
}
