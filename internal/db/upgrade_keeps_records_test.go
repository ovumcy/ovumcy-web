package db

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// upgradeRelease is a published release a person may still be running. Its
// schema is the migrations it shipped: every migration file is byte-identical
// to the one in its release, and the ledger refuses a changed one.
type upgradeRelease struct {
	name          string
	lastMigration int
}

// upgradeReleases are the schemas the tables were last rebuilt or rewritten
// from, and the newest one that holds every kind of day value:
// 0.9.3 precedes the date rewrite (019) and the daily_logs rebuild (024),
// 1.5.0 is the last one before that rebuild and has the pregnancy test,
// 2.2.1 precedes the cervical mucus pair (051) and has cycle-day reminders,
// 3.0.1 has every day column, so a later rebuild meets all of them,
// 3.1.0 has the signed-in devices and precedes the removal of provider links
// whose account no longer exists (056).
var upgradeReleases = []upgradeRelease{
	{name: "0.9.3", lastMigration: 17},
	{name: "1.5.0", lastMigration: 23},
	{name: "2.2.1", lastMigration: 46},
	{name: "3.0.1", lastMigration: 54},
	{name: "3.1.0", lastMigration: 55},
}

// storedDay is a calendar day without a time.
type storedDay string

// daysComparedInQueries are the days SQL compares: they must be stored as their
// UTC midnight. One that kept another offset reads as the same day, but a range
// query can miss it, and the next save of that day then adds a second entry.
var daysComparedInQueries = map[string]bool{"daily_logs.date": true, "users.last_period_start": true}

func midnightUTC(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
}

// notMeasured is a day without a temperature: 0 up to release 1.5.0, NULL
// since migration 024.
type notMeasured struct{}

// upgradeTable is one table's made-up rows. A row names every column whose
// value matters; added holds what a column must read as on a row written before
// the column existed, and stands in for a column a row does not name.
type upgradeTable struct {
	name  string
	key   string
	added map[string]any
	rows  []upgradeRow
}

type upgradeRow struct {
	// since is the migration without which the row could not be written.
	since  int
	values map[string]any
}

// tablesNotCarried are the tables whose rows an upgrade does not keep.
var tablesNotCarried = map[string]string{
	"schema_migrations":  "the migration ledger itself",
	"sqlite_sequence":    "SQLite's own counter table",
	"oidc_logout_states": "033 and 044 empty it on purpose: short-lived sign-out state, no record of the owner",
}

// columnsWithOneValue cannot show a lost value, because the product stores only
// one.
var columnsWithOneValue = map[string]string{
	"users.role": "every account is an owner",
}

func upgradeInstant(day int, hour int) time.Time {
	return time.Date(2026, time.February, day, hour, 30, 5, 0, time.UTC)
}

func upgradeTables() []upgradeTable {
	return []upgradeTable{
		{
			name: "users", key: "id",
			added: map[string]any{
				"totp_secret": nil, "totp_enabled": false, "totp_last_used_step": 0,
				"show_historical_phases": false, "timezone": nil,
				"webhook_enabled": false, "webhook_url": nil,
				"webhook_notify_period": true, "webhook_notify_ovulation": true,
				"webhook_period_last_sent_cycle_start": nil, "webhook_ovulation_last_sent_cycle_start": nil,
				"reminder_lead_days":     3,
				"calendar_feed_selector": nil, "calendar_feed_verifier_hash": nil, "calendar_feed_verifier_mac": nil,
				"week_starts_on": "sunday", "interface_language": "",
				"recovery_code_revealed_at": nil, "calendar_feed_revealed_at": nil,
				"webhook_config_version": 0, "webhook_last_delivered_at": nil,
				"calendar_feed_key_epoch": nil, "calendar_feed_last_polled_on": nil,
				"calendar_feed_detailed_titles": false, "calendar_feed_period_span": false, "calendar_feed_fertile_window": false,
				"webhook_cycle_day_hold_sent_start": nil, "track_lh_test": false,
				"shown_dashboard_tour_tip": false, "shown_sex_settings_tip": false, "shown_cervical_mucus_tip": false,
				"track_bbt_details": false, "webhook_last_failed_at": nil, "webhook_last_failure_reason": nil,
			},
			rows: []upgradeRow{
				{values: map[string]any{
					"id": 3, "email": "first-owner@example.com", "role": "owner", "display_name": "Першая",
					"password_hash": "made up one", "recovery_code_hash": "made up two", "must_change_password": true,
					"created_at": upgradeInstant(1, 8), "onboarding_completed": true,
					"cycle_length": 31, "period_length": 6, "luteal_phase": 12, "auto_period_fill": true,
					"last_period_start": storedDay("2026-02-10"), "long_period_warning_cycle_start": storedDay("2026-01-09"),
					"track_bbt": true, "track_cervical_mucus": true, "hide_sex_chip": false,
					"irregular_cycle": true, "unpredictable_cycle": false,
					"auth_session_version": 4, "temperature_unit": "f",
					"shown_period_tip": true, "age_group": "age_35_plus", "usage_goal": "trying_to_conceive",
					"local_auth_enabled": true, "hide_cycle_factors": false, "hide_notes_field": true,
					"totp_secret": "made up three", "totp_enabled": true, "totp_last_used_step": 58000000,
					"show_historical_phases": true, "timezone": "Europe/Belgrade",
					"webhook_enabled": true, "webhook_url": "made up four",
					"webhook_notify_period": false, "webhook_notify_ovulation": true,
					"webhook_period_last_sent_cycle_start":    storedDay("2026-02-10"),
					"webhook_ovulation_last_sent_cycle_start": storedDay("2026-01-10"),
					"reminder_lead_days":                      5,
					"calendar_feed_selector":                  "made up five", "calendar_feed_verifier_hash": "made up six",
					"calendar_feed_verifier_mac": "made up seven", "week_starts_on": "monday", "interface_language": "de",
					"recovery_code_revealed_at": upgradeInstant(2, 9), "calendar_feed_revealed_at": upgradeInstant(3, 9),
					"webhook_config_version": 7, "webhook_last_delivered_at": upgradeInstant(4, 9),
					"calendar_feed_key_epoch": "made up eight", "calendar_feed_last_polled_on": storedDay("2026-02-12"),
					"calendar_feed_detailed_titles": true, "calendar_feed_period_span": true, "calendar_feed_fertile_window": false,
					"webhook_cycle_day_hold_sent_start": storedDay("2026-02-10"), "track_lh_test": true,
					"shown_dashboard_tour_tip": true, "shown_sex_settings_tip": true, "shown_cervical_mucus_tip": true,
					"track_bbt_details": true, "webhook_last_failed_at": upgradeInstant(5, 9),
					"webhook_last_failure_reason": "timeout",
				}},
				{values: map[string]any{
					"id": 8, "email": "second-owner@example.com", "role": "owner", "display_name": "",
					"password_hash": "made up nine", "recovery_code_hash": "made up ten", "must_change_password": false,
					"created_at": upgradeInstant(2, 23), "onboarding_completed": false,
					"cycle_length": 24, "period_length": 3, "luteal_phase": 15, "auto_period_fill": false,
					"last_period_start": nil, "long_period_warning_cycle_start": nil,
					"track_bbt": false, "track_cervical_mucus": false, "hide_sex_chip": true,
					"irregular_cycle": false, "unpredictable_cycle": true,
					"auth_session_version": 1, "temperature_unit": "c",
					"shown_period_tip": false, "age_group": "", "usage_goal": "avoid_pregnancy",
					"local_auth_enabled": false, "hide_cycle_factors": true, "hide_notes_field": false,
					"webhook_notify_period": true, "webhook_notify_ovulation": false,
					"calendar_feed_fertile_window": true,
				}},
			},
		},
		{
			name: "symptom_types", key: "id",
			added: map[string]any{"archived_at": nil},
			rows: []upgradeRow{
				{values: map[string]any{"id": 11, "user_id": 3, "name": "Cramps", "icon": "🩸", "color": "#FF4444", "is_builtin": true}},
				{values: map[string]any{"id": 12, "user_id": 3, "name": "Тянет поясницу; 'сильно'", "icon": "🌧", "color": "#123ABC", "is_builtin": false}},
				{values: map[string]any{"id": 14, "user_id": 3, "name": "Left out", "icon": "✨", "color": "#00AA00", "is_builtin": false, "archived_at": upgradeInstant(6, 7)}},
				{values: map[string]any{"id": 19, "user_id": 8, "name": "Cramps", "icon": "🩸", "color": "#FF4444", "is_builtin": true}},
			},
		},
		{
			name: "daily_logs", key: "id",
			added: map[string]any{
				"pregnancy_test": "none", "auto_filled": nil, "lh_test": "none", "bbt_excluded": false,
				"bbt_time_minutes": nil, "bbt_site": "", "new_thermometer": false,
			},
			rows: []upgradeRow{
				{values: map[string]any{
					"id": 21, "user_id": 3, "date": storedDay("2026-02-10"),
					"is_period": true, "cycle_start": true, "is_uncertain": false, "flow": "heavy",
					"symptom_ids": "[11,12]", "notes": "first line; still it's\nthe \"same\" note 🌙",
					"mood": 2, "sex_activity": "none", "bbt": 36.55,
					"cervical_mucus": "none", "mucus_sensation": "none", "mucus_appearance": "none",
					"cycle_factor_keys": `["stress","travel"]`,
					"pregnancy_test":    "negative", "lh_test": "negative", "auto_filled": false,
					"bbt_excluded": true, "bbt_time_minutes": 405, "bbt_site": "vaginal", "new_thermometer": true,
					"created_at": upgradeInstant(10, 6), "updated_at": upgradeInstant(11, 22),
				}},
				{values: map[string]any{
					"id": 22, "user_id": 3, "date": storedDay("2026-02-11"),
					"is_period": true, "cycle_start": false, "is_uncertain": true, "flow": "spotting",
					"symptom_ids": "[]", "notes": "", "mood": 0, "sex_activity": "none", "bbt": notMeasured{},
					"cervical_mucus": "dry", "mucus_sensation": "dry", "mucus_appearance": "none",
					"cycle_factor_keys": "[]", "auto_filled": true,
					"created_at": upgradeInstant(11, 6), "updated_at": upgradeInstant(11, 6),
				}},
				{values: map[string]any{
					"id": 25, "user_id": 3, "date": storedDay("2026-02-22"),
					"is_period": false, "cycle_start": false, "is_uncertain": false, "flow": "none",
					"symptom_ids": "[14]", "notes": "", "mood": 5, "sex_activity": "unprotected", "bbt": 36.4,
					"cervical_mucus": "moist", "mucus_sensation": "moist", "mucus_appearance": "none",
					"cycle_factor_keys": `["illness"]`, "lh_test": "positive", "bbt_site": "oral", "bbt_time_minutes": 0,
					"created_at": upgradeInstant(22, 6), "updated_at": upgradeInstant(22, 7),
				}},
				{values: map[string]any{
					"id": 26, "user_id": 3, "date": storedDay("2026-02-23"),
					"is_period": false, "cycle_start": false, "is_uncertain": false, "flow": "none",
					"symptom_ids": nil, "notes": nil, "mood": 4, "sex_activity": "protected", "bbt": 36.37,
					"cervical_mucus": "eggwhite", "mucus_sensation": "none", "mucus_appearance": "stretchy",
					"cycle_factor_keys": "[]",
					"created_at":        upgradeInstant(23, 6), "updated_at": upgradeInstant(23, 6),
				}},
				{values: map[string]any{
					"id": 27, "user_id": 3, "date": storedDay("2026-03-01"),
					"is_period": false, "cycle_start": false, "is_uncertain": false, "flow": "none",
					"symptom_ids": "[12]", "notes": "plain", "mood": 1, "sex_activity": "none", "bbt": 37.02,
					"cervical_mucus": "creamy", "mucus_sensation": "none", "mucus_appearance": "creamy",
					"cycle_factor_keys": "[]", "pregnancy_test": "positive",
					"created_at": upgradeInstant(28, 6), "updated_at": upgradeInstant(28, 6),
				}},
				// Felt wet, saw creamy mucus: only the pair can say that.
				{since: 51, values: map[string]any{
					"id": 28, "user_id": 3, "date": storedDay("2026-03-02"),
					"is_period": false, "cycle_start": false, "is_uncertain": false, "flow": "none",
					"symptom_ids": "[]", "notes": "", "mood": 3, "sex_activity": "none", "bbt": notMeasured{},
					"cervical_mucus": "eggwhite", "mucus_sensation": "wet", "mucus_appearance": "creamy",
					"cycle_factor_keys": "[]",
					"created_at":        upgradeInstant(28, 7), "updated_at": upgradeInstant(28, 7),
				}},
				// The other owner's entry for a day the first owner also has.
				{values: map[string]any{
					"id": 40, "user_id": 8, "date": storedDay("2026-02-10"),
					"is_period": true, "cycle_start": false, "is_uncertain": false, "flow": "light",
					"symptom_ids": "[19]", "notes": "second owner", "mood": 3, "sex_activity": "none", "bbt": notMeasured{},
					"cervical_mucus": "none", "mucus_sensation": "none", "mucus_appearance": "none",
					"cycle_factor_keys": "[]",
					"created_at":        upgradeInstant(10, 12), "updated_at": upgradeInstant(10, 12),
				}},
			},
		},
		{
			name: "oidc_identities", key: "id",
			rows: []upgradeRow{
				{values: map[string]any{"id": 2, "user_id": 3, "issuer": "https://one.example", "subject": "subject one", "created_at": upgradeInstant(3, 4), "last_used_at": upgradeInstant(9, 4)}},
				{values: map[string]any{"id": 5, "user_id": 8, "issuer": "https://two.example", "subject": "subject two", "created_at": upgradeInstant(4, 4), "last_used_at": nil}},
			},
		},
		{
			name: "cycle_day_reminders", key: "id",
			rows: []upgradeRow{
				{values: map[string]any{"id": 4, "user_id": 3, "cycle_day": 12, "remind_at_hour": 0, "label": "Übung; \"A\"", "send_label": true, "last_sent_on": storedDay("2026-02-21"), "created_at": upgradeInstant(5, 5)}},
				{values: map[string]any{"id": 6, "user_id": 8, "cycle_day": 90, "remind_at_hour": 23, "label": "", "send_label": false, "last_sent_on": nil, "created_at": upgradeInstant(6, 5)}},
			},
		},
		{
			name: "register_pickup_tokens", key: "nonce",
			rows: []upgradeRow{
				{values: map[string]any{"nonce": "a", "user_id": 3, "expires_at": upgradeInstant(7, 5), "consumed_at": nil, "created_at": upgradeInstant(7, 4)}},
				{values: map[string]any{"nonce": "b", "user_id": 8, "expires_at": upgradeInstant(8, 5), "consumed_at": upgradeInstant(8, 4), "created_at": upgradeInstant(8, 3)}},
			},
		},
		{
			name: "auth_sessions", key: "sid_hash",
			rows: []upgradeRow{
				{values: map[string]any{"sid_hash": "made up a", "user_id": 3, "session_version": 4, "created_at": upgradeInstant(7, 6), "last_seen_at": upgradeInstant(9, 6), "expires_at": upgradeInstant(20, 6), "remembered": true, "revoked_at": nil}},
				{values: map[string]any{"sid_hash": "made up b", "user_id": 8, "session_version": 1, "created_at": upgradeInstant(8, 6), "last_seen_at": upgradeInstant(8, 7), "expires_at": upgradeInstant(15, 6), "remembered": false, "revoked_at": upgradeInstant(8, 8)}},
			},
		},
		{
			name: "app_state", key: "key",
			rows: []upgradeRow{
				{values: map[string]any{"key": "made up marker", "value": "1", "updated_at": upgradeInstant(7, 1)}},
				{values: map[string]any{"key": "other made up marker", "value": "2026-02-10", "updated_at": upgradeInstant(8, 1)}},
			},
		},
		{
			name: "operator_actions", key: "id",
			rows: []upgradeRow{
				{values: map[string]any{"id": 1, "occurred_at": upgradeInstant(7, 2), "command": "users list", "target_user_id": nil, "outcome": "succeeded", "flags": "", "reported_at": nil}},
				{values: map[string]any{"id": 2, "occurred_at": upgradeInstant(8, 2), "command": "reset-password", "target_user_id": 8, "outcome": "failed", "flags": "--made-up", "reported_at": upgradeInstant(9, 2)}},
			},
		},
	}
}

// TestUpgradeKeepsEveryStoredRecord stores made-up records of every kind under
// the schema of an old release, starts this version on them, and compares each
// stored value with the one written here by hand. It does so on both engines
// and once more after a second start.
//
// The tables and columns are read from the old schema itself: one this file
// does not know, or whose rows all hold the same value, fails the test, so a
// new column cannot join an upgrade unwatched.
//
// It covers the migrations. The start's own later passes (stored e-mail form,
// sealed values, the derived luteal phase) have their tests in cmd/ovumcy.
func TestUpgradeKeepsEveryStoredRecord(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		for _, release := range upgradeReleases {
			t.Run("from "+release.name, func(t *testing.T) {
				t.Parallel()
				assertUpgradeKeepsEveryStoredRecord(t, release, Config{
					Driver:     DriverSQLite,
					SQLitePath: filepath.Join(t.TempDir(), "upgrade.db"),
				})
			})
		}
	})

	t.Run("postgres", func(t *testing.T) {
		server := startPostgresTestConfig(t)
		for index, release := range upgradeReleases {
			config := postgresDatabaseForUpgrade(t, server, index)
			t.Run("from "+release.name, func(t *testing.T) {
				t.Parallel()
				assertUpgradeKeepsEveryStoredRecord(t, release, config)
			})
		}
	})
}

func assertUpgradeKeepsEveryStoredRecord(t *testing.T, release upgradeRelease, config Config) {
	t.Helper()

	old := openUpgradeDatabase(t, config)
	applyReleaseSchema(t, old, config.Driver, release)
	oldColumns := seedReleaseRecords(t, old, config.Driver, release)
	closeForMigrationReplay(t, old)

	for _, start := range []string{"first start", "second start"} {
		upgraded, err := OpenDatabase(config)
		requireNoErr(t, err, start+" on a database of "+release.name)
		assertAllEmbeddedMigrationsAppliedForDriver(t, upgraded, config.Driver)
		assertUpgradedRecords(t, start, upgraded, release, oldColumns)
		assertUpgradedDaysAreFound(t, start, upgraded, release)
		closeForMigrationReplay(t, upgraded)
	}
}

// TestUpgradeLeavesTwoEntriesOfOneDayUntouched covers what release 0.9.3 could
// leave on SQLite. It stored a day as local midnight with the offset and looked
// it up by text, so a day edited again after moving to an offset further east
// got a second row. Migration 019 cannot bring both to one stored day; it must
// then change nothing, because either row may hold what the other lacks.
func TestUpgradeLeavesTwoEntriesOfOneDayUntouched(t *testing.T) {
	config := Config{Driver: DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "two-entries.db")}
	old := openUpgradeDatabase(t, config)
	applyReleaseSchema(t, old, config.Driver, upgradeReleases[0])
	requireNoErr(t, old.Exec(
		`INSERT INTO users (id, email, password_hash, role, local_auth_enabled) VALUES (3, 'first-owner@example.com', 'made up', 'owner', 1)`,
	).Error, "seed owner")
	requireNoErr(t, old.Exec(
		`INSERT INTO daily_logs (id, user_id, date, flow, notes, bbt) VALUES
		 (21, 3, '2026-02-10 00:00:00+01:00', 'heavy', 'written at home', 36.55),
		 (22, 3, '2026-02-10 00:00:00+02:00', 'none', 'written on a trip', 0)`,
	).Error, "seed two entries of one day")
	closeForMigrationReplay(t, old)

	for _, start := range []string{"first start", "second start"} {
		upgraded, err := OpenDatabase(config)
		if err == nil {
			closeForMigrationReplay(t, upgraded)
			t.Fatalf("%s: two entries of one day were accepted; the unique day index allows only one of them", start)
		}
		if !strings.Contains(err.Error(), "019_canonicalize_date_fields_utc.sql") {
			t.Errorf("%s: the refusal must name the migration that stopped, got %v", start, err)
		}

		reader := openUpgradeDatabase(t, config)
		var stored []string
		requireNoErr(t, reader.Raw(
			`SELECT id || '|' || date || '|' || flow || '|' || notes || '|' || bbt FROM daily_logs ORDER BY id`,
		).Scan(&stored).Error, "read the entries after the refusal")
		closeForMigrationReplay(t, reader)

		want := []string{
			"21|2026-02-10 00:00:00+01:00|heavy|written at home|36.55",
			"22|2026-02-10 00:00:00+02:00|none|written on a trip|0.0",
		}
		if !slices.Equal(stored, want) {
			t.Errorf("%s: the refused upgrade changed the entries\n got: %q\nwant: %q", start, stored, want)
		}
	}
}

// openUpgradeDatabase opens the storage without running a migration, as the old
// release's own connection would be.
func openUpgradeDatabase(t *testing.T, config Config) *gorm.DB {
	t.Helper()

	if config.Driver == DriverSQLite {
		return openSQLiteFileForReplayTest(t, config.SQLitePath)
	}
	database, err := openPostgresConnection(config.PostgresURL)
	requireNoErr(t, err, "open postgres directly")
	return database
}

// postgresDatabaseForUpgrade gives each release its own database on one server.
func postgresDatabaseForUpgrade(t *testing.T, server Config, index int) Config {
	t.Helper()

	name := fmt.Sprintf("upgrade_%d", index)
	admin := openUpgradeDatabase(t, server)
	requireNoErr(t, admin.Exec("CREATE DATABASE "+name).Error, "create database "+name)
	closeForMigrationReplay(t, admin)

	url := strings.Replace(server.PostgresURL, "dbname=ovumcy_test", "dbname="+name, 1)
	if url == server.PostgresURL {
		t.Fatal("the test server's address names no database to replace, so every release would share one")
	}
	return Config{Driver: DriverPostgres, PostgresURL: url}
}

// applyReleaseSchema runs the statements the release shipped, without this
// version's runner, and records them in a ledger of that release's shape:
// up to 2.5.0 it had no checksum column.
func applyReleaseSchema(t *testing.T, database *gorm.DB, driver Driver, release upgradeRelease) {
	t.Helper()

	migrations, err := loadEmbeddedMigrations(driver)
	requireNoErr(t, err, "load embedded migrations")
	requireNoErr(t, ensureSchemaMigrationsTable(database, nil), "create the ledger")

	applied := 0
	requireNoErr(t, database.Transaction(func(tx *gorm.DB) error {
		for _, migration := range migrations {
			if migration.Order > release.lastMigration {
				break
			}
			for _, statement := range splitSQLStatements(migration.SQL) {
				if err := tx.Exec(statement).Error; err != nil {
					return fmt.Errorf("%s: %w", migration.Name, err)
				}
			}
			if err := tx.Exec(
				`INSERT INTO schema_migrations(version, name, checksum) VALUES (?, ?, ?)`,
				migration.Version, migration.Name, migration.Checksum(),
			).Error; err != nil {
				return fmt.Errorf("record %s: %w", migration.Name, err)
			}
			applied++
		}
		return nil
	}), "build the schema of "+release.name)
	if applied != release.lastMigration || applied >= len(migrations) {
		t.Fatalf("applied %d of %d migrations for %s, want %d and at least one left to run", applied, len(migrations), release.name, release.lastMigration)
	}
	if release.lastMigration <= 52 {
		requireNoErr(t, database.Exec(`ALTER TABLE schema_migrations DROP COLUMN checksum`).Error, "give the ledger its old shape")
	}
}

// seedReleaseRecords writes the made-up rows with the columns the old schema
// has, and returns those columns per table.
func seedReleaseRecords(t *testing.T, database *gorm.DB, driver Driver, release upgradeRelease) map[string][]string {
	t.Helper()

	tables, err := database.Migrator().GetTables()
	requireNoErr(t, err, "list the tables of "+release.name)

	known := make(map[string]bool)
	oldColumns := make(map[string][]string)
	for _, table := range upgradeTables() {
		known[table.name] = true
		if !slices.Contains(tables, table.name) {
			continue
		}
		columns, err := tableColumnNames(database, table.name)
		requireNoErr(t, err, "read columns of "+table.name)
		oldColumns[table.name] = columns

		for _, column := range columns {
			requireValuesThatShowALoss(t, table, column, release)
		}
		for _, row := range table.rowsOf(release) {
			values := make([]any, 0, len(columns))
			for _, column := range columns {
				values = append(values, asReleaseStoredIt(table.value(t, row, column), driver, release))
			}
			requireNoErr(t, database.Exec(fmt.Sprintf(
				"INSERT INTO %s (%s) VALUES (?%s)",
				table.name, strings.Join(columns, ", "), strings.Repeat(", ?", len(columns)-1),
			), values...).Error, "seed "+table.name)
		}
	}

	for _, table := range tables {
		if _, exempt := tablesNotCarried[table]; !exempt && !known[table] {
			t.Errorf("table %s of %s has no made-up rows: add some, or say in tablesNotCarried why an upgrade may drop them", table, release.name)
		}
	}
	return oldColumns
}

// requireValuesThatShowALoss wants two different values in every old column: if
// an upgrade reset the column to anything, one row at least would differ.
func requireValuesThatShowALoss(t *testing.T, table upgradeTable, column string, release upgradeRelease) {
	t.Helper()

	if _, exempt := columnsWithOneValue[table.name+"."+column]; exempt {
		return
	}
	distinct := make(map[string]bool)
	for _, row := range table.rowsOf(release) {
		distinct[fmt.Sprintf("%#v", table.value(t, row, column))] = true
	}
	if len(distinct) < 2 {
		t.Errorf("%s.%s holds one value in every made-up row of %s, so losing it would not show", table.name, column, release.name)
	}
}

func (table upgradeTable) rowsOf(release upgradeRelease) []upgradeRow {
	rows := make([]upgradeRow, 0, len(table.rows))
	for _, row := range table.rows {
		if row.since <= release.lastMigration {
			rows = append(rows, row)
		}
	}
	return rows
}

func (table upgradeTable) value(t *testing.T, row upgradeRow, column string) any {
	t.Helper()

	if value, named := row.values[column]; named {
		return value
	}
	value, named := table.added[column]
	if !named {
		t.Fatalf("%s.%s has no made-up value: name it in the rows, and in added if a release before it is listed", table.name, column)
	}
	return value
}

// expectedAfterUpgrade is the value a column must hold once this version has
// started. The mucus pair is the one value that is filled from an older column
// instead of taking its default.
func (table upgradeTable) expectedAfterUpgrade(t *testing.T, row upgradeRow, column string, oldColumns []string) any {
	t.Helper()

	fromOldColumn := table.name == "daily_logs" && (column == "mucus_sensation" || column == "mucus_appearance")
	if slices.Contains(oldColumns, column) || fromOldColumn {
		return table.value(t, row, column)
	}
	value, named := table.added[column]
	if !named {
		t.Fatalf("%s.%s was added after the release: name in added what an older row must read as", table.name, column)
	}
	return value
}

// asReleaseStoredIt gives a made-up value the form the release wrote. On SQLite
// 0.9.3 stored a day as local midnight with its offset; the text below is what
// that release's own code writes for an owner in Belgrade in winter.
func asReleaseStoredIt(value any, driver Driver, release upgradeRelease) any {
	switch value := value.(type) {
	case storedDay:
		switch {
		case driver == DriverPostgres:
			return string(value)
		case release.lastMigration < 19:
			return string(value) + " 00:00:00+01:00"
		default:
			return string(value) + " 00:00:00+00:00"
		}
	case notMeasured:
		if release.lastMigration < 24 {
			return 0.0
		}
		return nil
	default:
		return value
	}
}

func assertUpgradedRecords(t *testing.T, start string, database *gorm.DB, release upgradeRelease, oldColumns map[string][]string) {
	t.Helper()

	compared := 0
	for _, table := range upgradeTables() {
		if _, existed := oldColumns[table.name]; !existed {
			continue
		}
		columns, err := tableColumnNames(database, table.name)
		requireNoErr(t, err, "read upgraded columns of "+table.name)
		for _, column := range oldColumns[table.name] {
			if !slices.Contains(columns, column) {
				t.Errorf("%s: the upgrade from %s removed %s.%s", start, release.name, table.name, column)
			}
		}

		var stored []map[string]any
		requireNoErr(t, database.Table(table.name).Order(table.key).Find(&stored).Error, "read upgraded "+table.name)
		rows := table.rowsOf(release)
		if len(stored) != len(rows) {
			t.Errorf("%s: %s holds %d rows after the upgrade from %s, want %d", start, table.name, len(stored), release.name, len(rows))
			continue
		}
		for index, row := range rows {
			for _, column := range columns {
				want := table.expectedAfterUpgrade(t, row, column, oldColumns[table.name])
				got := stored[index][column]
				if !sameStoredValue(got, want) {
					t.Errorf("%s: after the upgrade from %s, %s.%s of row %v is %#v, want %#v",
						start, release.name, table.name, column, row.values[table.key], got, want)
				}
				if day, ok := got.(time.Time); ok && daysComparedInQueries[table.name+"."+column] && !day.Equal(midnightUTC(day)) {
					t.Errorf("%s: after the upgrade from %s, %s.%s of row %v is %v, want the UTC midnight of that day",
						start, release.name, table.name, column, row.values[table.key], day)
				}
				compared++
			}
		}
	}
	if compared == 0 {
		t.Fatal("no stored value was compared")
	}
}

// assertUpgradedDaysAreFound reads every day the way a page does: a record that
// is in the table and that no page finds is lost to its owner all the same.
func assertUpgradedDaysAreFound(t *testing.T, start string, database *gorm.DB, release upgradeRelease) {
	t.Helper()

	repository := NewDailyLogRepository(database)
	for _, table := range upgradeTables() {
		if table.name != "daily_logs" {
			continue
		}
		for _, row := range table.rowsOf(release) {
			text := string(row.values["date"].(storedDay))
			day, err := time.Parse(time.DateOnly, text)
			requireNoErr(t, err, "parse made-up day "+text)
			found, ok, err := repository.FindByUserAndDayRange(context.Background(), uint(row.values["user_id"].(int)), day, day.AddDate(0, 0, 1))
			requireNoErr(t, err, "look up "+text)
			if !ok || found.ID != uint(row.values["id"].(int)) {
				t.Errorf("%s: after the upgrade from %s the day %s of owner %v is not found (found=%t, row %d)",
					start, release.name, text, row.values["user_id"], ok, found.ID)
			}
		}
	}
}

// sameStoredValue compares a value read back from either engine with the
// hand-written one. SQLite returns a boolean as a number on some columns.
func sameStoredValue(got any, want any) bool {
	switch want := want.(type) {
	case nil, notMeasured:
		return got == nil
	case bool:
		switch got := got.(type) {
		case bool:
			return got == want
		case int64:
			return (got == 1 && want) || (got == 0 && !want)
		}
		return false
	case storedDay:
		// Midnight in the offset it was stored with: the day services.CalendarDay
		// reads from it.
		stored, ok := got.(time.Time)
		return ok && stored.Format(time.DateTime) == string(want)+" 00:00:00"
	case time.Time:
		stored, ok := got.(time.Time)
		return ok && stored.Equal(want)
	case int:
		return fmt.Sprintf("%d", got) == fmt.Sprintf("%d", want)
	default:
		return got == want
	}
}
