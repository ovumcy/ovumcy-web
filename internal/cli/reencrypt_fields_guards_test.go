package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"gorm.io/gorm"
)

func execOnDatabase(t *testing.T, databasePath string, statements ...string) {
	t.Helper()
	withDatabase(t, databasePath, func(database *gorm.DB) {
		for _, statement := range statements {
			if err := database.Exec(statement).Error; err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
	})
}

// The key epoch alone does not show that the server reads what this release
// writes: an older one records it too.
func TestASVS_V11_2_2_ReencryptFieldsWaitsForAServerOfThisRelease(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	before := fixture.stored(t)
	refuse := func(name string) {
		t.Helper()
		output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
		if err == nil || !strings.Contains(err.Error(), "nothing was changed: no server of this release has started") {
			t.Fatalf("%s: run = %v, want the refusal", name, err)
		}
		requireNoValues(t, output+err.Error(), rotatedCLIValue, testWebhookSecretKey)
		if output != "" || fixture.stored(t) != before {
			t.Fatalf("%s: a refused run reported or wrote something: %q", name, output)
		}
	}

	// This release ran under the old key, then an older one started with the
	// new key.
	recordOlderServerStart(t, fixture.databasePath, rotatedCLIValue)
	refuse("marker of another key")
	execOnDatabase(t, fixture.databasePath, "DELETE FROM app_state WHERE key = 'field_ciphertext_format'")
	refuse("no marker")
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeRefused, models.OperatorActionOutcomeRefused)

	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	if _, err := fixture.run(rotatedCLIValue, testWebhookSecretKey); err != nil {
		t.Fatalf("after a start of this release: %v", err)
	}
}

// A server on an older release refuses to restart on a newer schema, so the
// refusal must come before the command migrates anything.
func TestASVS_V11_2_2_ReencryptFieldsLeavesAnOlderSchemaAlone(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	unmigrated := func(use func(database *gorm.DB)) {
		t.Helper()
		database, err := db.OpenDatabaseWithoutMigrations(sqliteConfig(fixture.databasePath))
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		sqlDB, err := database.DB()
		if err != nil {
			t.Fatalf("open sql db: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()
		use(database)
	}
	versions := func() (applied []string) {
		t.Helper()
		unmigrated(func(database *gorm.DB) {
			if err := database.Raw("SELECT version FROM schema_migrations ORDER BY version").Scan(&applied).Error; err != nil {
				t.Fatalf("read the ledger: %v", err)
			}
		})
		return applied
	}
	unmigrated(func(database *gorm.DB) {
		if err := database.Exec("DELETE FROM schema_migrations WHERE version = '055'").Error; err != nil {
			t.Fatalf("forget a migration: %v", err)
		}
	})
	before := versions()

	output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err == nil || !strings.Contains(err.Error(), "nothing was changed: the database still has the schema of an older release") {
		t.Fatalf("run = %v, want the refusal", err)
	}
	if after := versions(); output != "" || !slices.Equal(before, after) {
		t.Fatalf("the refused run reported %q or migrated: %d versions, then %d", output, len(before), len(after))
	}

	// An empty file under a mistyped path is not an older release.
	fixture.databasePath = filepath.Join(t.TempDir(), "typo.db")
	if err := os.WriteFile(fixture.databasePath, nil, 0o600); err != nil {
		t.Fatalf("write the empty file: %v", err)
	}
	if _, err := fixture.run(rotatedCLIValue, testWebhookSecretKey); err == nil || !strings.Contains(err.Error(), "may not be the Ovumcy database") {
		t.Fatalf("run on an empty database = %v, want its own refusal", err)
	}
}

// A process still on the old key saves under it whatever the command said, so
// the message names that condition, and another run moves the value while the
// old key is set.
func TestASVS_V11_2_2_AValueSavedUnderTheOldKeyAfterTheRunIsMovedByTheNext(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err != nil || !strings.Contains(output, "once no other server or scheduled command still runs with it as its SECRET_KEY") {
		t.Fatalf("run = %q, %v", output, err)
	}

	late := sealCLIValue(t, testWebhookSecretKey, rotationCLISeed, fmt.Sprintf("ovumcy.field.totp_secret:%d", fixture.owner.ID))
	storeTOTP(t, fixture.databasePath, fixture.owner.ID, late)
	output, err = fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err != nil || !strings.Contains(output, models.FieldColumnTOTPSecret+": 1 rewritten") {
		t.Fatalf("second run = %q, %v", output, err)
	}
	if !security.FieldSealedUnder(fixture.stored(t)[0], []byte(rotatedCLIValue)) {
		t.Fatal("the late value is not under the new key")
	}
}

// The journal row stands before the first rewrite, so a killed run leaves it.
func TestReencryptFieldsJournalsBeforeItsFirstWrite(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	execOnDatabase(t, fixture.databasePath,
		"CREATE TABLE seen (failed INTEGER)",
		"CREATE TRIGGER see_journal BEFORE UPDATE OF totp_secret ON users BEGIN INSERT INTO seen SELECT count(*) FROM operator_actions WHERE command = 'reencrypt-fields' AND outcome = 'failed'; END")
	if _, err := fixture.run(rotatedCLIValue, testWebhookSecretKey); err != nil {
		t.Fatalf("run: %v", err)
	}
	withDatabase(t, fixture.databasePath, func(database *gorm.DB) {
		var seen []int
		if err := database.Raw("SELECT failed FROM seen").Scan(&seen).Error; err != nil {
			t.Fatalf("read what the write saw: %v", err)
		}
		if len(seen) != 1 || seen[0] != 1 {
			t.Fatalf("failed journal rows at the first write = %v, want one", seen)
		}
	})
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeOK)
}

func TestReencryptFieldsWritesNothingItCannotJournal(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	before := fixture.stored(t)
	execOnDatabase(t, fixture.databasePath, "CREATE TRIGGER refuse_journal BEFORE INSERT ON operator_actions BEGIN SELECT RAISE(ABORT, 'refused by the test'); END")
	if _, err := fixture.run(rotatedCLIValue, testWebhookSecretKey); err == nil || !strings.Contains(err.Error(), "the operator journal could not be written") {
		t.Fatalf("run without a journal = %v", err)
	}
	if fixture.stored(t) != before {
		t.Fatal("a run that could not be recorded changed a field")
	}
}

func TestReencryptFieldsJournalsAFailedConversionAsFailed(t *testing.T) {
	t.Parallel()

	legacy, oldKey := unboundCLIValue(t)
	fixture := seedRotationFixture(t, oldKey)
	storeTOTP(t, fixture.databasePath, fixture.owner.ID, legacy)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	execOnDatabase(t, fixture.databasePath, "CREATE TRIGGER refuse_secret BEFORE UPDATE OF totp_secret ON users BEGIN SELECT RAISE(ABORT, 'refused by the test'); END")

	output, err := fixture.run(rotatedCLIValue, oldKey)
	if err == nil || strings.Contains(output, "safe to remove") {
		t.Fatalf("run = %q, %v; want the storage failure", output, err)
	}
	if fixture.stored(t)[0] != legacy {
		t.Fatal("the refused row changed")
	}
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeFailed)
}
