package db

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestMigration051MapsCervicalMucusOntoSensationAndAppearance replays migration
// 051 on both engines over days whose pair still reads none/none — the state
// every pre-051 day is in once the columns are added — next to days a post-051
// write left. The legacy days are mapped (dry and moist to the sensation,
// creamy and eggwhite to the appearance), and the written pairs are left alone:
// a replay never rewrites an observation the legacy value cannot express.
func TestMigration051MapsCervicalMucusOntoSensationAndAppearance(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		ctx := context.Background()
		database := store.open(t)
		user := createUserForTimezoneTest(t, NewUserRepository(database), "migration-051@example.com")
		repo := NewDailyLogRepository(database)

		type seeded struct {
			legacy, sensation, appearance string
		}
		seeds := []seeded{
			{models.CervicalMucusNone, "", ""},
			{models.CervicalMucusDry, "", ""},
			{models.CervicalMucusMoist, "", ""},
			{models.CervicalMucusCreamy, "", ""},
			{models.CervicalMucusEggWhite, "", ""},
			// Written after 051: a wet sensation derives eggwhite, and a pair
			// carrying both halves.
			{models.CervicalMucusEggWhite, models.MucusSensationWet, models.MucusAppearanceNone},
			{models.CervicalMucusEggWhite, models.MucusSensationDry, models.MucusAppearanceStretchy},
		}
		start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
		for index, seed := range seeds {
			entry := models.DailyLog{
				UserID:          user.ID,
				Date:            start.AddDate(0, 0, index),
				CervicalMucus:   seed.legacy,
				MucusSensation:  seed.sensation,
				MucusAppearance: seed.appearance,
			}
			if err := repo.Create(ctx, &entry); err != nil {
				t.Fatalf("seed day %d: %v", index, err)
			}
		}

		if err := database.Exec(`DELETE FROM schema_migrations WHERE version = ?`, "051").Error; err != nil {
			t.Fatalf("delete the migration 051 record: %v", err)
		}
		closeForMigrationReplay(t, database)

		reopened := store.open(t)
		store.assertMigrationsApplied(t, reopened)

		want := [][2]string{
			{models.MucusSensationNone, models.MucusAppearanceNone},
			{models.MucusSensationDry, models.MucusAppearanceNone},
			{models.MucusSensationMoist, models.MucusAppearanceNone},
			{models.MucusSensationNone, models.MucusAppearanceCreamy},
			{models.MucusSensationNone, models.MucusAppearanceStretchy},
			{models.MucusSensationWet, models.MucusAppearanceNone},
			{models.MucusSensationDry, models.MucusAppearanceStretchy},
		}
		for index, pair := range want {
			var row struct {
				CervicalMucus   string
				MucusSensation  string
				MucusAppearance string
			}
			if err := reopened.Raw(
				`SELECT cervical_mucus, mucus_sensation, mucus_appearance FROM daily_logs WHERE user_id = ? AND date = ?`,
				user.ID, start.AddDate(0, 0, index),
			).Scan(&row).Error; err != nil {
				t.Fatalf("read day %d: %v", index, err)
			}
			if row.MucusSensation != pair[0] || row.MucusAppearance != pair[1] {
				t.Errorf("day %d (cervical_mucus %q): got sensation %q appearance %q, want %q %q",
					index, seeds[index].legacy, row.MucusSensation, row.MucusAppearance, pair[0], pair[1])
			}
			if row.CervicalMucus != seeds[index].legacy {
				t.Errorf("day %d: cervical_mucus changed from %q to %q", index, seeds[index].legacy, row.CervicalMucus)
			}
		}
	})
}
