package db

import (
	"context"
	"path/filepath"
	"testing"
)

var onceTipColumnNames = []string{"shown_dashboard_tour_tip", "shown_sex_settings_tip", "shown_cervical_mucus_tip"}

// TestMigration048AddsTheOnceTipColumnsUnshown rewinds migration 048 on a
// populated database and re-applies it: an existing owner comes out with
// every once-tip still pending.
func TestMigration048AddsTheOnceTipColumnsUnshown(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "ovumcy-migration-048.db")
	database := openSQLiteForMigrationBootstrapTest(t, databasePath)
	repo := NewUserRepository(database)
	user := createUserForTimezoneTest(t, repo, "migration-048@example.com")

	for _, column := range onceTipColumnNames {
		if err := database.Exec(`ALTER TABLE users DROP COLUMN ` + column).Error; err != nil {
			t.Fatalf("drop users.%s to rewind the schema: %v", column, err)
		}
	}
	if err := database.Exec(`DELETE FROM schema_migrations WHERE version = ?`, "048").Error; err != nil {
		t.Fatalf("delete the migration 048 record: %v", err)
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
		t.Fatalf("expected migration 048 to apply to a populated database: %v", err)
	}
	reopenedSQLDB, err := reopened.DB()
	if err != nil {
		t.Fatalf("get reopened sql db handle: %v", err)
	}
	t.Cleanup(func() { _ = reopenedSQLDB.Close() })
	assertAllEmbeddedMigrationsApplied(t, reopened)

	upgraded, err := NewUserRepository(reopened).FindByID(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("reload the upgraded owner: %v", err)
	}
	if upgraded.Email == "" {
		t.Fatal("the seeded owner lost data across the upgrade, so the tip assertions could be reading an empty row")
	}
	if upgraded.ShownDashboardTourTip || upgraded.ShownSexSettingsTip || upgraded.ShownCervicalMucusTip {
		t.Fatalf("the upgrade marked a once-tip shown for an existing owner: %+v", upgraded)
	}
	for _, column := range onceTipColumnNames {
		if !reopened.Migrator().HasColumn("users", column) {
			t.Fatalf("migration 048 did not add users.%s", column)
		}
	}
}

// TestClearDataResetsTheOnceTips: clear-data returns every once-tip to
// pending, exactly as it does shown_period_tip.
func TestClearDataResetsTheOnceTips(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "ovumcy-once-tips-clear.db")
	database := openSQLiteForMigrationBootstrapTest(t, databasePath)
	repo := NewUserRepository(database)
	user := createUserForTimezoneTest(t, repo, "once-tips-clear@example.com")
	ctx := context.Background()

	updates := map[string]any{"shown_period_tip": true}
	for _, column := range onceTipColumnNames {
		updates[column] = true
	}
	if err := repo.UpdateByID(ctx, user.ID, updates); err != nil {
		t.Fatalf("mark every tip shown: %v", err)
	}
	marked, err := repo.FindByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("reload marked owner: %v", err)
	}
	if !marked.ShownDashboardTourTip || !marked.ShownSexSettingsTip || !marked.ShownCervicalMucusTip {
		t.Fatalf("the setup did not mark the tips, so the reset below proves nothing: %+v", marked)
	}

	if err := repo.ClearAllDataAndResetSettings(ctx, user.ID, marked.AuthSessionVersion); err != nil {
		t.Fatalf("clear data: %v", err)
	}
	cleared, err := repo.FindByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("reload cleared owner: %v", err)
	}
	if cleared.ShownDashboardTourTip || cleared.ShownSexSettingsTip || cleared.ShownCervicalMucusTip || cleared.ShownPeriodTip {
		t.Fatalf("clear-data left a tip marked shown: %+v", cleared)
	}
}
