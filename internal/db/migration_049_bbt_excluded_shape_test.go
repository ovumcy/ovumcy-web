package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestMigration049AddsBBTExcludedWithoutTouchingTheReading rewinds migration
// 049 on a database holding a measured day and re-applies it: the day must come
// out not excluded with its reading intact, and the column must be NOT NULL
// with a false default so no reader meets a NULL flag.
func TestMigration049AddsBBTExcludedWithoutTouchingTheReading(t *testing.T) {
	ctx := context.Background()
	databasePath := filepath.Join(t.TempDir(), "ovumcy-migration-049.db")
	database := openSQLiteForMigrationBootstrapTest(t, databasePath)
	user := createUserForTimezoneTest(t, NewUserRepository(database), "migration-049@example.com")

	day := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	reading := 36.55
	seeded := models.DailyLog{UserID: user.ID, Date: day, BBT: &reading, BBTExcluded: true}
	if err := NewDailyLogRepository(database).Create(ctx, &seeded); err != nil {
		t.Fatalf("seed a measured day: %v", err)
	}

	if err := database.Exec(`ALTER TABLE daily_logs DROP COLUMN bbt_excluded`).Error; err != nil {
		t.Fatalf("drop daily_logs.bbt_excluded to rewind the schema: %v", err)
	}
	if err := database.Exec(`DELETE FROM schema_migrations WHERE version = ?`, "049").Error; err != nil {
		t.Fatalf("delete the migration 049 record: %v", err)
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
		t.Fatalf("expected migration 049 to apply to a populated database: %v", err)
	}
	reopenedSQLDB, err := reopened.DB()
	if err != nil {
		t.Fatalf("get reopened sql db handle: %v", err)
	}
	t.Cleanup(func() { _ = reopenedSQLDB.Close() })
	assertAllEmbeddedMigrationsApplied(t, reopened)

	upgraded, found, err := NewDailyLogRepository(reopened).FindByUserAndDayRange(ctx, user.ID, day, day.AddDate(0, 0, 1))
	if err != nil || !found {
		t.Fatalf("reload the upgraded day: found=%v err=%v", found, err)
	}
	if upgraded.BBT == nil || *upgraded.BBT != reading {
		t.Fatalf("the upgrade changed the stored reading: got %v, want %v", upgraded.BBT, reading)
	}
	if upgraded.BBTExcluded {
		t.Fatal("the upgrade marked an existing reading excluded")
	}

	columnTypes, err := reopened.Migrator().ColumnTypes("daily_logs")
	if err != nil {
		t.Fatalf("read daily_logs column types: %v", err)
	}
	seen := false
	for _, columnType := range columnTypes {
		if strings.ToLower(strings.TrimSpace(columnType.Name())) != "bbt_excluded" {
			continue
		}
		seen = true
		if nullable, reported := columnType.Nullable(); reported && nullable {
			t.Error("daily_logs.bbt_excluded is nullable: an upgraded row could carry a NULL flag")
		}
		value, hasDefault := columnType.DefaultValue()
		if !hasDefault {
			t.Error("daily_logs.bbt_excluded has no default after the upgrade")
		}
		if normalized := strings.ToLower(strings.Trim(strings.TrimSpace(value), "'\"")); normalized != "0" && normalized != "false" {
			t.Errorf("daily_logs.bbt_excluded default is %q, want false", value)
		}
	}
	if !seen {
		t.Fatal("daily_logs.bbt_excluded does not exist after migrations")
	}
}

// TestDailyLogLockedReadCarriesBBTExcluded pins the column in the locking
// read's select list: a write merges onto that read and saves every column
// back, so a flag the read left out would be saved as false.
func TestDailyLogLockedReadCarriesBBTExcluded(t *testing.T) {
	ctx := context.Background()
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "ovumcy-bbt-excluded-read.db"))
	user := createUserForTimezoneTest(t, NewUserRepository(database), "bbt-excluded-read@example.com")
	repo := NewDailyLogRepository(database)

	day := time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)
	reading := 36.70
	entry := models.DailyLog{UserID: user.ID, Date: day, BBT: &reading, BBTExcluded: true}
	if err := repo.Create(ctx, &entry); err != nil {
		t.Fatalf("seed an excluded reading: %v", err)
	}

	locked, found, err := repo.FindByUserAndDayRangeForUpdate(ctx, user.ID, day, day.AddDate(0, 0, 1))
	if err != nil || !found {
		t.Fatalf("locking read: found=%v err=%v", found, err)
	}
	if !locked.BBTExcluded {
		t.Fatal("the locking read did not load bbt_excluded, so the next save would clear it")
	}
	locked.Notes = "edited"
	if err := repo.Save(ctx, &locked); err != nil {
		t.Fatalf("save the merged day: %v", err)
	}
	reloaded, _, err := repo.FindByUserAndDayRange(ctx, user.ID, day, day.AddDate(0, 0, 1))
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !reloaded.BBTExcluded || reloaded.Notes != "edited" {
		t.Fatalf("a save of an unrelated field changed the flag: excluded=%v notes=%q", reloaded.BBTExcluded, reloaded.Notes)
	}
}
