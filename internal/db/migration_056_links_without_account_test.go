package db

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

// TestUpgradeRemovesOnlyProviderLinksWithoutAnAccount stores one provider link
// whose account does not exist beside the made-up records of the oldest and the
// newest release upgradeReleases lists. The upgrade must remove that link and
// keep everything else as it was, the links of living accounts included; a
// second start changes nothing more, and the old database put back from a
// backup loses the link again at its next start.
//
// SQLite only: TestPostgresRefusesAProviderLinkWithoutAnAccount is the
// Postgres half.
func TestUpgradeRemovesOnlyProviderLinksWithoutAnAccount(t *testing.T) {
	oldest, newest := upgradeReleases[0], upgradeReleases[len(upgradeReleases)-1]
	for _, release := range []upgradeRelease{oldest, newest} {
		t.Run("from "+release.name, func(t *testing.T) {
			t.Parallel()
			config := Config{Driver: DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "links.db")}

			old := openUpgradeDatabase(t, config)
			applyReleaseSchema(t, old, config.Driver, release)
			oldColumns := seedReleaseRecords(t, old, config.Driver, release)
			requireNoErr(t, old.Exec(insertLinkWithoutAccount, upgradeInstant(5, 4)).Error, "store a link without its account")
			var withoutAccount int64
			requireNoErr(t, old.Raw(
				`SELECT COUNT(*) FROM oidc_identities LEFT JOIN users ON users.id = oidc_identities.user_id WHERE users.id IS NULL`,
			).Scan(&withoutAccount).Error, "count links without an account")
			if withoutAccount != 1 {
				t.Fatalf("the old database holds %d links without an account, want 1", withoutAccount)
			}
			closeForMigrationReplay(t, old)
			backup, err := os.ReadFile(config.SQLitePath)
			requireNoErr(t, err, "back up the old database")

			assertOnlyLivingLinksAfterStart(t, "first start", config, release, oldColumns)
			assertOnlyLivingLinksAfterStart(t, "second start", config, release, oldColumns)

			for _, suffix := range []string{"-wal", "-shm"} {
				if err := os.Remove(config.SQLitePath + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("remove %s before the restore: %v", suffix, err)
				}
			}
			requireNoErr(t, os.WriteFile(config.SQLitePath, backup, 0o600), "restore the backup")
			assertOnlyLivingLinksAfterStart(t, "start after the restore", config, release, oldColumns)
		})
	}
}

// TestPostgresRefusesAProviderLinkWithoutAnAccount holds what the Postgres half
// of migration 056 rests on: it removes nothing because neither the oldest
// release upgradeReleases lists nor this version stores a provider link whose
// account does not exist.
func TestPostgresRefusesAProviderLinkWithoutAnAccount(t *testing.T) {
	config, release := startPostgresTestConfig(t), upgradeReleases[0]

	old := openUpgradeDatabase(t, config)
	applyReleaseSchema(t, old, config.Driver, release)
	oldColumns := seedReleaseRecords(t, old, config.Driver, release)
	assertRefusesLinkWithoutAccount(t, old, release.name)
	closeForMigrationReplay(t, old)

	assertOnlyLivingLinksAfterStart(t, "first start", config, release, oldColumns)

	upgraded := openUpgradeDatabase(t, config)
	assertRefusesLinkWithoutAccount(t, upgraded, "this version")
	closeForMigrationReplay(t, upgraded)
}

// insertLinkWithoutAccount names account 5, which lies between the two
// made-up accounts, 3 and 8.
const insertLinkWithoutAccount = `INSERT INTO oidc_identities (id, user_id, issuer, subject, created_at) VALUES (9, 5, 'https://one.example', 'subject three', ?)`

func assertRefusesLinkWithoutAccount(t *testing.T, database *gorm.DB, schema string) {
	t.Helper()

	if err := database.Exec(insertLinkWithoutAccount, upgradeInstant(5, 4)).Error; !errors.Is(err, gorm.ErrForeignKeyViolated) {
		t.Fatalf("store a link without its account in the schema of %s: got %v, want a foreign key violation", schema, err)
	}
}

// assertOnlyLivingLinksAfterStart starts this version and compares every stored
// record with the made-up rows, which do not contain the link without an
// account.
func assertOnlyLivingLinksAfterStart(t *testing.T, start string, config Config, release upgradeRelease, oldColumns map[string][]string) {
	t.Helper()

	upgraded, err := OpenDatabase(config)
	requireNoErr(t, err, start+" on a database of "+release.name)
	assertAllEmbeddedMigrationsAppliedForDriver(t, upgraded, config.Driver)
	assertUpgradedRecords(t, start, upgraded, release, oldColumns)
	closeForMigrationReplay(t, upgraded)
}
