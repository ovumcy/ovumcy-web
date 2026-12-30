package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// The key the server is rotated to; testWebhookSecretKey is the one it leaves.
const rotatedCLIValue = "rotated-to-this-one-for-cli-0001"

const (
	rotationCLISeed = "JBSWY3DPEHPK3PXP"
	rotationCLIHint = "provider-hint-value"
	rotationSession = "rotation-session"
	rotationCommand = "reencrypt-fields"
)

type rotationCLIFixture struct {
	databasePath string
	fencePath    string
	owner        models.User
}

func withDatabase(t *testing.T, databasePath string, use func(database *gorm.DB)) {
	t.Helper()
	database, err := db.OpenDatabase(sqliteConfig(databasePath))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()
	use(database)
}

func sealCLIValue(t *testing.T, key string, plaintext string, aad string) string {
	t.Helper()
	sealed, err := security.EncryptField(plaintext, []byte(key), []byte(aad))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	return sealed
}

func storeTOTP(t *testing.T, databasePath string, userID uint, value string) {
	t.Helper()
	withDatabase(t, databasePath, func(database *gorm.DB) {
		if err := database.Model(&models.User{}).Where("id = ?", userID).UpdateColumn("totp_secret", value).Error; err != nil {
			t.Fatalf("store totp_secret: %v", err)
		}
	})
}

// recordServerStart is what a start of this release records under key.
func recordServerStart(t *testing.T, databasePath string, key string) {
	t.Helper()
	recordOlderServerStart(t, databasePath, key)
	marker, err := security.FieldFormatMarker([]byte(key))
	if err != nil {
		t.Fatalf("field format: %v", err)
	}
	withDatabase(t, databasePath, func(database *gorm.DB) {
		if err := db.NewRepositories(database).AppState.Set(context.Background(), models.AppStateKeyFieldCiphertextFormat, marker); err != nil {
			t.Fatalf("record the field format: %v", err)
		}
	})
}

// recordOlderServerStart is what a start of a release without field key ids
// records under key.
func recordOlderServerStart(t *testing.T, databasePath string, key string) {
	t.Helper()
	withDatabase(t, databasePath, func(database *gorm.DB) {
		repositories := db.NewRepositories(database)
		sentinel := services.NewCalendarFeedRotationSentinel(repositories.AppState, repositories.Users, []byte(key))
		if _, err := sentinel.Enforce(context.Background()); err != nil {
			t.Fatalf("record the server start: %v", err)
		}
	})
}

// seedRotationFixture stores one value of each encrypted column under oldKey,
// for an owner of a server that has started with oldKey only.
func seedRotationFixture(t *testing.T, oldKey string) rotationCLIFixture {
	t.Helper()
	fixture := rotationCLIFixture{databasePath: createCLIWebhookDatabase(t)}
	fixture.owner = createCLIWebhookOwner(t, fixture.databasePath, "owner@example.com")
	fixture.fencePath = webhookTestFence(t, fixture.databasePath)
	if err := runWebhookCommandWithFence(sqliteConfig(fixture.databasePath), oldKey, fixture.fencePath, permissiveWebhookPolicy(),
		[]string{"set", fixture.owner.Email, "--enabled=true", "--url-stdin"}, strings.NewReader(testWebhookURLWithToken+"\n"), &bytes.Buffer{}); err != nil {
		t.Fatalf("arm the webhook: %v", err)
	}
	storeTOTP(t, fixture.databasePath, fixture.owner.ID, sealCLIValue(t, oldKey, rotationCLISeed, fmt.Sprintf("ovumcy.field.totp_secret:%d", fixture.owner.ID)))
	withDatabase(t, fixture.databasePath, func(database *gorm.DB) {
		logout := services.NewOIDCLogoutStateService(db.NewRepositories(database).OIDCLogout, []byte(oldKey))
		if err := logout.Save(context.Background(), rotationSession, services.OIDCLogoutState{
			UserID: fixture.owner.ID, EndSessionEndpoint: "https://id.example.test/logout", IDTokenHint: rotationCLIHint,
		}, time.Now()); err != nil {
			t.Fatalf("seed the logout state: %v", err)
		}
	})
	recordServerStart(t, fixture.databasePath, oldKey)
	return fixture
}

// stored is the three ciphertext columns as they stand.
func (fixture rotationCLIFixture) stored(t *testing.T) [3]string {
	t.Helper()
	var values [3]string
	withDatabase(t, fixture.databasePath, func(database *gorm.DB) {
		var user models.User
		if err := database.First(&user, fixture.owner.ID).Error; err != nil {
			t.Fatalf("load the owner: %v", err)
		}
		var state models.OIDCLogoutState
		if err := database.Where("session_id = ?", rotationSession).First(&state).Error; err != nil {
			t.Fatalf("load the logout state: %v", err)
		}
		values = [3]string{user.TOTPSecret, user.WebhookURL, state.IDTokenHint}
	})
	return values
}

func (fixture rotationCLIFixture) run(current, previous string) (string, error) {
	var output bytes.Buffer
	err := runReencryptFieldsCommand(sqliteConfig(fixture.databasePath), fixture.fencePath, current, previous, nil, &output)
	return output.String(), err
}

func (fixture rotationCLIFixture) journalOutcomes(t *testing.T) []string {
	t.Helper()
	var outcomes []string
	for _, row := range readOperatorJournal(t, fixture.databasePath) {
		if row.Command == rotationCommand {
			if row.TargetUserID != nil || row.Flags != "" {
				t.Fatalf("journal row names a target or an option: %+v", row)
			}
			outcomes = append(outcomes, row.Outcome)
		}
	}
	return outcomes
}

func requireOutcomes(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("journal outcomes = %v, want %v", got, want)
	}
}

func requireNoValues(t *testing.T, output string, values ...string) {
	t.Helper()
	for _, value := range values {
		if value != "" && strings.Contains(output, value) {
			t.Fatalf("the output holds a key, a value or an address: %q", output)
		}
	}
}

func TestASVS_V11_2_2_ReencryptFieldsWaitsForAServerStartWithTheNewKey(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	before := fixture.stored(t)

	output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err == nil {
		t.Fatal("a server that never started with this key must stop the run")
	}
	for _, want := range []string{"nothing was changed", "Restart the server with the new key first", "SECRET_KEY_PREVIOUS"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal lacks %q: %v", want, err)
		}
	}
	requireNoValues(t, output+err.Error(), rotatedCLIValue, testWebhookSecretKey)
	if output != "" || fixture.stored(t) != before {
		t.Fatalf("a refused run reported or wrote something: %q", output)
	}
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeRefused)

	// A database that no server has started on holds no epoch at all.
	empty := rotationCLIFixture{databasePath: createCLIWebhookDatabase(t)}
	empty.fencePath = webhookTestFence(t, empty.databasePath)
	if _, err := empty.run(rotatedCLIValue, ""); err == nil || !strings.Contains(err.Error(), "has not started with this SECRET_KEY") {
		t.Fatalf("no recorded start = %v, want the refusal", err)
	}
}

func TestASVS_V11_2_2_ReencryptFieldsRewritesAndSaysThePreviousKeyCanGo(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	before := fixture.stored(t)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	journalBefore := len(fixture.journalOutcomes(t))

	output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, column := range []string{models.FieldColumnTOTPSecret, models.FieldColumnWebhookURL, models.FieldColumnOIDCLogoutIDTokenHint} {
		want := column + ": 1 rewritten, 0 already under the current key, 0 left untouched (no configured key opens them, or they were copied or moved), 0 changed during the run\n"
		if !strings.Contains(output, want) {
			t.Fatalf("output lacks %q: %q", want, output)
		}
	}
	if !strings.Contains(output, "It is safe to remove the previous key") {
		t.Fatalf("output does not say the previous key can go: %q", output)
	}
	after := fixture.stored(t)
	requireNoValues(t, output, append([]string{rotatedCLIValue, testWebhookSecretKey, rotationCLISeed, rotationCLIHint, testWebhookTokenSubstring, fixture.owner.Email, "ntfy.example"}, append(before[:], after[:]...)...)...)
	for index, value := range after {
		if value == before[index] || !security.FieldSealedUnder(value, []byte(rotatedCLIValue)) {
			t.Fatalf("column %d was not sealed under the new key", index)
		}
	}
	if journalBefore != 0 {
		t.Fatalf("journal held %d rows before the first run", journalBefore)
	}
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeOK)

	// A finished run writes nothing and journals nothing.
	output, err = fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if strings.Count(output, "0 rewritten, 1 already under the current key") != 3 || fixture.stored(t) != after {
		t.Fatalf("a finished run wrote again: %q", output)
	}
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeOK)

	output, err = fixture.run(rotatedCLIValue, "")
	if err != nil || !strings.Contains(output, "No previous key is set") {
		t.Fatalf("run without a previous key = %q, %v", output, err)
	}
}

func TestASVS_V11_2_2_ReencryptFieldsFailsWhenARowStaysUnreadable(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	const elsewhere = "configured-nowhere-in-cli-000001"
	stray := sealCLIValue(t, elsewhere, rotationCLISeed, fmt.Sprintf("ovumcy.field.totp_secret:%d", fixture.owner.ID))
	storeTOTP(t, fixture.databasePath, fixture.owner.ID, stray)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)

	// The first run rewrote the other two columns, the second nothing.
	for range 2 {
		output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
		if err == nil || !strings.Contains(err.Error(), "1 stored field(s) could not be rewritten") {
			t.Fatalf("run = %v, want the unreadable row reported", err)
		}
		if !strings.Contains(output, models.FieldColumnTOTPSecret+": 0 rewritten, 0 already under the current key, 1 left untouched") {
			t.Fatalf("output: %q", output)
		}
		if !strings.Contains(output, "1 stored field(s) were left as they are: neither key opens them") || strings.Contains(output, "safe to remove") {
			t.Fatalf("a field no key opens must not read as a finished rotation: %q", output)
		}
		requireNoValues(t, output+err.Error(), elsewhere, stray, rotationCLISeed)
		if fixture.stored(t)[0] != stray {
			t.Fatal("the unreadable row was changed")
		}
	}
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeFailed, models.OperatorActionOutcomeRefused)
}

// A value copied from another account does open under a configured key, so the
// text may not say only that no key opens it.
func TestASVS_V11_2_2_ReencryptFieldsNamesACopiedValueAsACause(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	copied := sealCLIValue(t, rotatedCLIValue, rotationCLISeed, fmt.Sprintf("ovumcy.field.totp_secret:%d", fixture.owner.ID+1))
	storeTOTP(t, fixture.databasePath, fixture.owner.ID, copied)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)

	output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err == nil || !strings.Contains(err.Error(), "1 stored field(s) could not be rewritten") {
		t.Fatalf("run = %v, want the copied row reported", err)
	}
	for _, want := range []string{
		"1 left untouched (no configured key opens them, or they were copied or moved)",
		"1 stored field(s) were left as they are: neither key opens them, or they were copied or moved from another account or column",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("the output lacks %q: %q", want, output)
		}
	}
	requireNoValues(t, output+err.Error(), copied, rotationCLISeed)
	if fixture.stored(t)[0] != copied {
		t.Fatal("the copied row was changed")
	}
}

// unboundCLIValue is a two-factor secret as an early release stored it, with
// the key it was stored under.
func unboundCLIValue(t *testing.T) (value string, key string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "services", "testdata", "field_ciphertext_v2_5_0.json"))
	if err != nil {
		t.Fatalf("read the v2.5.0 fixture: %v", err)
	}
	var release struct {
		SecretKey string `json:"secret_key"`
		Entries   []struct {
			Column     string `json:"column"`
			Format     string `json:"format"`
			Ciphertext string `json:"ciphertext"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &release); err != nil {
		t.Fatalf("parse the fixture: %v", err)
	}
	legacy := ""
	for _, entry := range release.Entries {
		if entry.Column == models.FieldColumnTOTPSecret && entry.Format == "legacy" {
			legacy = entry.Ciphertext
		}
	}
	if legacy == "" {
		t.Fatal("the fixture holds no legacy two-factor value")
	}
	return legacy, release.SecretKey
}

// The start leaves an unbound value of the previous key; the command converts
// it, behind the check that the server runs with the new key.
func TestASVS_V11_2_2_ReencryptFieldsConvertsAnUnboundValueOfThePreviousKey(t *testing.T) {
	t.Parallel()

	legacy, oldKey := unboundCLIValue(t)
	fixture := seedRotationFixture(t, oldKey)
	storeTOTP(t, fixture.databasePath, fixture.owner.ID, legacy)

	if _, err := fixture.run(rotatedCLIValue, oldKey); err == nil || fixture.stored(t)[0] != legacy {
		t.Fatalf("before the server start: run = %v, want a refusal that writes nothing", err)
	}
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	output, err := fixture.run(rotatedCLIValue, oldKey)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(output, models.FieldColumnTOTPSecret+": 1 converted from the oldest format\n") || !strings.Contains(output, "safe to remove") {
		t.Fatalf("output: %q", output)
	}
	if !security.FieldOpensUnder(fixture.stored(t)[0], []byte(rotatedCLIValue), fmt.Appendf(nil, "ovumcy.field.totp_secret:%d", fixture.owner.ID)) {
		t.Fatal("the value does not open under the new key for its owner")
	}
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeRefused, models.OperatorActionOutcomeOK)
}

// An unbound value two accounts hold is refused, so the run tells the operator
// to keep the key.
func TestASVS_V11_2_2_ReencryptFieldsSaysToKeepAKeyStillNeeded(t *testing.T) {
	t.Parallel()

	legacy, oldKey := unboundCLIValue(t)
	fixture := seedRotationFixture(t, oldKey)
	other := createCLIWebhookOwner(t, fixture.databasePath, "copy@example.com")
	storeTOTP(t, fixture.databasePath, fixture.owner.ID, legacy)
	storeTOTP(t, fixture.databasePath, other.ID, legacy)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)

	output, err := fixture.run(rotatedCLIValue, oldKey)
	if err == nil {
		t.Fatal("a value left unconverted must end the run with an error")
	}
	if !strings.Contains(output, "Keep the previous key: 2 stored field(s) still need it.") || strings.Contains(output, "safe to remove") {
		t.Fatalf("output: %q", output)
	}
	if fixture.stored(t)[0] != legacy {
		t.Fatal("a copied value was converted")
	}
}

func TestReencryptFieldsJournalsAStorageFailureAsFailed(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	recordServerStart(t, fixture.databasePath, rotatedCLIValue)
	before := fixture.stored(t)
	withDatabase(t, fixture.databasePath, func(database *gorm.DB) {
		if err := database.Exec("CREATE TRIGGER refuse_address BEFORE UPDATE OF webhook_url ON users BEGIN SELECT RAISE(ABORT, 'refused by the test'); END").Error; err != nil {
			t.Fatalf("create the trigger: %v", err)
		}
	})

	output, err := fixture.run(rotatedCLIValue, testWebhookSecretKey)
	if err == nil || !strings.Contains(err.Error(), models.FieldColumnWebhookURL) {
		t.Fatalf("run = %v, want the storage failure", err)
	}
	if !strings.Contains(output, models.FieldColumnTOTPSecret+": 1 rewritten") || strings.Contains(output, "safe to remove") {
		t.Fatalf("output: %q", output)
	}
	if fixture.stored(t)[1] != before[1] {
		t.Fatal("the refused column changed")
	}
	requireOutcomes(t, fixture.journalOutcomes(t), models.OperatorActionOutcomeFailed)
}

// A count that fails must not read as "safe to remove".
func TestReencryptFieldsReportsACountItCouldNotMake(t *testing.T) {
	t.Parallel()

	fixture := seedRotationFixture(t, testWebhookSecretKey)
	var closed *db.Repositories
	withDatabase(t, fixture.databasePath, func(database *gorm.DB) { closed = db.NewRepositories(database) })

	var output bytes.Buffer
	if err := reportPreviousKeyNeed(context.Background(), closed, []byte(rotatedCLIValue), []byte(testWebhookSecretKey), 0, &output); err == nil {
		t.Fatal("a closed database must surface an error")
	}
	if output.Len() != 0 {
		t.Fatalf("a failed count still advised: %q", output.String())
	}
}

type epochStore struct {
	err   error
	epoch string
}

// Get answers with epoch, when it is set, and with err for every other key.
func (store epochStore) Get(_ context.Context, key string) (string, bool, error) {
	if store.epoch != "" && key == models.AppStateKeyCalendarFeedKeyEpoch {
		return store.epoch, true, nil
	}
	return "", false, store.err
}

func TestReencryptFieldsRefusesWhatItCannotRun(t *testing.T) {
	t.Parallel()

	unused := sqliteConfig(filepath.Join(t.TempDir(), "unused.db"))
	if err := RunReencryptFieldsCommand(unused, rotatedCLIValue, "", []string{"--force"}); err == nil || err.Error() != reencryptFieldsUsage {
		t.Fatalf("an argument = %v, want the usage error", err)
	}
	if _, err := os.Stat(unused.SQLitePath); err == nil {
		t.Fatal("a bad invocation opened the database")
	}
	if err := runReencryptFieldsCommand(sqliteConfig(t.TempDir()), "", rotatedCLIValue, "", nil, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "database init failed") {
		t.Fatalf("an unopenable database = %v", err)
	}
	broken := errors.New("unreadable")
	if err := confirmServerStartedWithKey(context.Background(), epochStore{err: broken}, []byte(rotatedCLIValue)); !errors.Is(err, broken) {
		t.Fatalf("a failed epoch read = %v", err)
	}
	epoch, err := security.CalendarFeedKeyEpoch([]byte(rotatedCLIValue))
	if err != nil {
		t.Fatalf("epoch: %v", err)
	}
	if err := confirmServerStartedWithKey(context.Background(), epochStore{err: broken, epoch: epoch}, []byte(rotatedCLIValue)); !errors.Is(err, broken) {
		t.Fatalf("a failed format read = %v", err)
	}
	if err := confirmServerStartedWithKey(context.Background(), epochStore{}, nil); err == nil {
		t.Fatal("an empty key has no epoch to compare")
	}
}

// Until the fields are re-encrypted, the webhook command and the notify pass
// read the address with the previous key.
func TestASVS_V11_2_2_OperatorCommandsReadAnAddressUnderThePreviousKey(t *testing.T) {
	fixture := seedRotationFixture(t, testWebhookSecretKey)
	before := fixture.stored(t)
	config := sqliteConfig(fixture.databasePath)

	show := func(previous ...PreviousSecretKey) string {
		t.Helper()
		var output bytes.Buffer
		if err := runWebhookCommandWithFence(config, rotatedCLIValue, fixture.fencePath, permissiveWebhookPolicy(),
			[]string{"show", fixture.owner.Email}, strings.NewReader(""), &output, previous...); err != nil {
			t.Fatalf("webhook show: %v", err)
		}
		return output.String()
	}
	if output := show(PreviousSecretKey(testWebhookSecretKey)); !strings.Contains(output, "ntfy.example") {
		t.Fatalf("show with the previous key names no host: %q", output)
	}
	if output := show(); strings.Contains(output, "ntfy.example") {
		t.Fatalf("show without it opened the address: %q", output)
	}

	notify := func(previous ...PreviousSecretKey) string {
		t.Helper()
		var logged bytes.Buffer
		writer := log.Writer()
		log.SetOutput(&logged)
		defer log.SetOutput(writer)
		var output bytes.Buffer
		if err := runNotifyOperatorCommand(config, fixture.fencePath, rotatedCLIValue, "en", time.UTC, false, permissiveWebhookPolicy(), false, []string{"--dry-run"}, &output, previous...); err != nil {
			t.Fatalf("notify: %v", err)
		}
		if !strings.Contains(output.String(), "owners scanned:     1") {
			t.Fatalf("notify did not reach the owner: %q", output.String())
		}
		return logged.String()
	}
	if logged := notify(PreviousSecretKey(testWebhookSecretKey)); strings.Contains(logged, "decrypt failed") {
		t.Fatalf("notify with the previous key skipped the owner: %q", logged)
	}
	if logged := notify(); !strings.Contains(logged, "decrypt failed") {
		t.Fatalf("notify without it opened the address: %q", logged)
	}
	if fixture.stored(t) != before {
		t.Fatal("reading under the previous key rewrote a field")
	}
}
