package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestMigration050AddsTheMeasurementDetailsWithSafeDefaults rewinds migration
// 050 on a database holding an owner and a measured day and re-applies it: the
// owner comes out with the setting off, the day with its reading intact and no
// details, and every NOT NULL column carries the default the model assigns.
func TestMigration050AddsTheMeasurementDetailsWithSafeDefaults(t *testing.T) {
	ctx := context.Background()
	databasePath := filepath.Join(t.TempDir(), "ovumcy-migration-050.db")
	database := openSQLiteForMigrationBootstrapTest(t, databasePath)
	user := createUserForTimezoneTest(t, NewUserRepository(database), "migration-050@example.com")

	day := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	reading := 36.55
	seeded := models.DailyLog{UserID: user.ID, Date: day, BBT: &reading}
	if err := NewDailyLogRepository(database).Create(ctx, &seeded); err != nil {
		t.Fatalf("seed a measured day: %v", err)
	}

	for _, statement := range []string{
		`ALTER TABLE users DROP COLUMN track_bbt_details`,
		`ALTER TABLE daily_logs DROP COLUMN bbt_time_minutes`,
		`ALTER TABLE daily_logs DROP COLUMN bbt_site`,
		`ALTER TABLE daily_logs DROP COLUMN new_thermometer`,
	} {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("rewind the schema with %q: %v", statement, err)
		}
	}
	if err := database.Exec(`DELETE FROM schema_migrations WHERE version = ?`, "050").Error; err != nil {
		t.Fatalf("delete the migration 050 record: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("get sql db handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sql db: %v", err)
	}

	reopened, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("expected migration 050 to apply to a populated database: %v", err)
	}
	reopenedSQLDB, err := reopened.DB()
	if err != nil {
		t.Fatalf("get reopened sql db handle: %v", err)
	}
	t.Cleanup(func() { _ = reopenedSQLDB.Close() })
	assertAllEmbeddedMigrationsApplied(t, reopened)

	owner, err := NewUserRepository(reopened).FindByID(ctx, user.ID)
	if err != nil || owner.Email == "" {
		t.Fatalf("reload the upgraded owner: email=%q err=%v", owner.Email, err)
	}
	if owner.TrackBBTDetails {
		t.Fatal("the upgrade switched the measurement details on for an existing owner")
	}
	upgraded, found, err := NewDailyLogRepository(reopened).FindByUserAndDayRange(ctx, user.ID, day, day.AddDate(0, 0, 1))
	if err != nil || !found {
		t.Fatalf("reload the upgraded day: found=%v err=%v", found, err)
	}
	if upgraded.BBT == nil || *upgraded.BBT != reading {
		t.Fatalf("the upgrade changed the stored reading: got %v, want %v", upgraded.BBT, reading)
	}
	if upgraded.BBTTimeMinutes != nil || upgraded.BBTSite != "" || upgraded.NewThermometer {
		t.Fatalf("the upgrade gave an existing reading details: time=%v site=%q new=%v", upgraded.BBTTimeMinutes, upgraded.BBTSite, upgraded.NewThermometer)
	}

	wantDefaults := map[string]map[string][]string{
		"users":      {"track_bbt_details": {"0", "false"}},
		"daily_logs": {"bbt_site": {""}, "new_thermometer": {"0", "false"}},
	}
	for table, columns := range wantDefaults {
		columnTypes, err := reopened.Migrator().ColumnTypes(table)
		if err != nil {
			t.Fatalf("read %s column types: %v", table, err)
		}
		seen := map[string]bool{}
		for _, columnType := range columnTypes {
			name := strings.ToLower(strings.TrimSpace(columnType.Name()))
			if name == "bbt_time_minutes" {
				seen[name] = true
				if nullable, reported := columnType.Nullable(); reported && !nullable {
					t.Error("daily_logs.bbt_time_minutes is NOT NULL: a day without a recorded time has no value to store")
				}
				continue
			}
			accepted, ok := columns[name]
			if !ok {
				continue
			}
			seen[name] = true
			if nullable, reported := columnType.Nullable(); reported && nullable {
				t.Errorf("%s.%s is nullable: an upgraded row could carry a NULL", table, name)
			}
			value, hasDefault := columnType.DefaultValue()
			if !hasDefault {
				t.Errorf("%s.%s has no default after the upgrade", table, name)
			}
			normalized := strings.ToLower(strings.Trim(strings.TrimSpace(value), "'\""))
			matched := false
			for _, want := range accepted {
				matched = matched || normalized == want
			}
			if !matched {
				t.Errorf("%s.%s default is %q, want one of %q", table, name, value, accepted)
			}
		}
		for name := range columns {
			if !seen[name] {
				t.Errorf("%s.%s does not exist after migrations", table, name)
			}
		}
		if table == "daily_logs" && !seen["bbt_time_minutes"] {
			t.Error("daily_logs.bbt_time_minutes does not exist after migrations")
		}
	}
}

// TestDailyLogLockedReadCarriesTheMeasurementDetails pins the three columns in
// the locking read's select list: a write merges onto that read and saves every
// column back, so a detail the read left out would be saved as none.
func TestDailyLogLockedReadCarriesTheMeasurementDetails(t *testing.T) {
	ctx := context.Background()
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "ovumcy-bbt-details-read.db"))
	user := createUserForTimezoneTest(t, NewUserRepository(database), "bbt-details-read@example.com")
	repo := NewDailyLogRepository(database)

	day := time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)
	reading := 36.70
	minutes := 6*60 + 45
	entry := models.DailyLog{UserID: user.ID, Date: day, BBT: &reading, BBTTimeMinutes: &minutes, BBTSite: models.BBTSiteVaginal, NewThermometer: true}
	if err := repo.Create(ctx, &entry); err != nil {
		t.Fatalf("seed a detailed reading: %v", err)
	}

	locked, found, err := repo.FindByUserAndDayRangeForUpdate(ctx, user.ID, day, day.AddDate(0, 0, 1))
	if err != nil || !found {
		t.Fatalf("locking read: found=%v err=%v", found, err)
	}
	locked.Notes = "edited"
	if err := repo.Save(ctx, &locked); err != nil {
		t.Fatalf("save the merged day: %v", err)
	}
	reloaded, _, err := repo.FindByUserAndDayRange(ctx, user.ID, day, day.AddDate(0, 0, 1))
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.BBTTimeMinutes == nil || *reloaded.BBTTimeMinutes != minutes || reloaded.BBTSite != models.BBTSiteVaginal || !reloaded.NewThermometer || reloaded.Notes != "edited" {
		t.Fatalf("a save of an unrelated field changed the details: time=%v site=%q new=%v notes=%q",
			reloaded.BBTTimeMinutes, reloaded.BBTSite, reloaded.NewThermometer, reloaded.Notes)
	}
}

// TestLoadSettingsByIDCarriesTrackBBTDetails pins the setting in the settings
// read: a column the Select leaves out reads back as off on every settings page.
func TestLoadSettingsByIDCarriesTrackBBTDetails(t *testing.T) {
	ctx := context.Background()
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "ovumcy-bbt-details-settings.db"))
	repo := NewUserRepository(database)
	user := createUserForTimezoneTest(t, repo, "bbt-details-settings@example.com")

	if err := repo.UpdateByID(ctx, user.ID, map[string]any{"track_bbt_details": true}); err != nil {
		t.Fatalf("turn the setting on: %v", err)
	}
	settings, err := repo.LoadSettingsByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("LoadSettingsByID: %v", err)
	}
	if !settings.TrackBBTDetails {
		t.Fatal("LoadSettingsByID read track_bbt_details back as off")
	}
}
