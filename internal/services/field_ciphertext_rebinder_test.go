package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/testdb"
	"gorm.io/gorm"
)

// The boot-time conversion of unbound field ciphertext to bound ciphertext,
// driven against the real repository on SQLite and Postgres.

// upgradeFixture is testdata/field_ciphertext_v2_5_0.json: ciphertexts written
// by the v2.5.0 tag's own encryption code under a synthetic key (the file
// records how). "legacy" entries are the unbound format; "bound" entries carry
// the aad of the owner id in the entry.
type upgradeFixture struct {
	SecretKey string `json:"secret_key"`
	Entries   []struct {
		Name       string `json:"name"`
		Column     string `json:"column"`
		OwnerID    uint   `json:"owner_id"`
		Format     string `json:"format"`
		Plaintext  string `json:"plaintext"`
		Ciphertext string `json:"ciphertext"`
	} `json:"entries"`
}

func loadUpgradeFixture(t *testing.T) upgradeFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "field_ciphertext_v2_5_0.json"))
	if err != nil {
		t.Fatalf("read the v2.5.0 fixture: %v", err)
	}
	var fixture upgradeFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse the v2.5.0 fixture: %v", err)
	}
	return fixture
}

func (fixture upgradeFixture) key() []byte { return []byte(fixture.SecretKey) }

func (fixture upgradeFixture) legacyCiphertext(t *testing.T, column string) string {
	t.Helper()
	for _, entry := range fixture.Entries {
		if entry.Column == column && (entry.Format == "legacy" || entry.Format == "unbound-probe") {
			return entry.Ciphertext
		}
	}
	t.Fatalf("no legacy %s entry in the fixture", column)
	return ""
}

// legacyCiphertexts returns every distinct legacy entry of the column: a pass
// refuses a legacy value held by two rows, so a scenario with several legacy
// rows needs values that differ.
func (fixture upgradeFixture) legacyCiphertexts(t *testing.T, column string) ([]string, []string) {
	t.Helper()
	var values, plaintexts []string
	for _, entry := range fixture.Entries {
		if entry.Column == column && entry.Format == "legacy" {
			values = append(values, entry.Ciphertext)
			plaintexts = append(plaintexts, entry.Plaintext)
		}
	}
	if len(values) != 2 {
		t.Fatalf("want exactly two legacy %s entries in the fixture, have %d", column, len(values))
	}
	return values, plaintexts
}

// rebinderDatabase is the database of the driver TestFieldCiphertextRebinder is
// running its scenarios on: one container per driver for the whole set, because
// a Postgres start costs more than the scenarios do. Not parallel.
var rebinderDatabase *gorm.DB

func forEachRebinderDriver(t *testing.T, run func(t *testing.T, database *gorm.DB)) {
	t.Helper()
	run(t, rebinderDatabase)
}

// TestFieldCiphertextRebinder runs every scenario on SQLite and on Postgres.
// The v2.5.0 upgrade runs first on each fresh database: its bound fixture rows
// carry the aad of ids 1..3.
func TestFieldCiphertextRebinder(t *testing.T) {
	scenarios := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"upgrades a v2.5.0 database", scenarioUpgradesTheV250Format},
		{"resumes after an interruption", scenarioResumesAfterAnInterruption},
		{"leaves a wrong-key row byte for byte untouched", scenarioLeavesAWrongKeyRowByteForByteUntouched},
		{"converts a legacy row restored after an earlier run", scenarioConvertsALegacyRowRestoredAfterAnEarlierRun},
		{"refuses a swap after the conversion", scenarioSwapsAreRefusedAfterTheConversion},
		{"never clobbers a concurrent write", scenarioNeverClobbersAConcurrentWrite},
	}
	drivers := []struct {
		name string
		open func(t *testing.T) *gorm.DB
	}{
		{"sqlite", func(t *testing.T) *gorm.DB { return newTwoOwnerIntegrationDatabase(t, "field-rebind") }},
		{"postgres", func(t *testing.T) *gorm.DB {
			return newTwoOwnerIntegrationDatabaseWithConfig(t, db.Config{
				Driver:      db.DriverPostgres,
				PostgresURL: testdb.StartPostgresDSN(t, "ovumcy_field_rebind_test"),
			})
		}},
	}
	for _, driver := range drivers {
		t.Run(driver.name, func(t *testing.T) {
			rebinderDatabase = driver.open(t)
			t.Cleanup(func() { rebinderDatabase = nil })
			for _, scenario := range scenarios {
				t.Run(scenario.name, scenario.run)
			}
		})
	}
}

func setUserCiphertext(t *testing.T, database *gorm.DB, userID uint, column string, value string) {
	t.Helper()
	if err := database.Model(&models.User{}).Where("id = ?", userID).Update(column, value).Error; err != nil {
		t.Fatalf("store %s for user %d: %v", column, userID, err)
	}
}

func readUserCiphertext(t *testing.T, database *gorm.DB, userID uint, column string) string {
	t.Helper()
	var value string
	if err := database.Model(&models.User{}).Where("id = ?", userID).Select(column).Scan(&value).Error; err != nil {
		t.Fatalf("read %s of user %d: %v", column, userID, err)
	}
	return value
}

func seedLogoutHint(t *testing.T, database *gorm.DB, sessionID string, ownerID uint, hint string) {
	t.Helper()
	now := time.Now().UTC()
	state := models.OIDCLogoutState{
		SessionID: sessionID, UserID: ownerID, EndSessionEndpoint: "https://id.example.test/logout",
		IDTokenHint: hint, PostLogoutRedirectURL: "https://app.example.test/", ExpiresAt: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
	}
	if err := database.Create(&state).Error; err != nil {
		t.Fatalf("seed logout state %s: %v", sessionID, err)
	}
}

func readLogoutHint(t *testing.T, database *gorm.DB, sessionID string) string {
	t.Helper()
	var state models.OIDCLogoutState
	if err := database.Where("session_id = ?", sessionID).First(&state).Error; err != nil {
		t.Fatalf("read logout state %s: %v", sessionID, err)
	}
	return state.IDTokenHint
}

// clearEncryptedRows empties every table the rebinder walks, so a scenario
// counts only its own rows. Ids keep counting; the scenarios use the ids their
// own owners were given.
func clearEncryptedRows(t *testing.T, database *gorm.DB) {
	t.Helper()
	if err := database.Where("1 = 1").Delete(&models.OIDCLogoutState{}).Error; err != nil {
		t.Fatalf("clear logout states: %v", err)
	}
	if err := database.Where("1 = 1").Delete(&models.User{}).Error; err != nil {
		t.Fatalf("clear users: %v", err)
	}
}

func newRebinder(database *gorm.DB, key []byte) *FieldCiphertextRebinder {
	return NewFieldCiphertextRebinder(db.NewFieldCiphertextRepository(database), key)
}

func outcomeFor(t *testing.T, outcomes []FieldRebindOutcome, column string) FieldRebindOutcome {
	t.Helper()
	for _, outcome := range outcomes {
		if outcome.Column == column {
			return outcome
		}
	}
	t.Fatalf("no outcome for %s in %+v", column, outcomes)
	return FieldRebindOutcome{}
}

func requireCounts(t *testing.T, outcomes []FieldRebindOutcome, column string, rewritten, already, unreadable int) {
	t.Helper()
	got := outcomeFor(t, outcomes, column)
	if got.Rewritten != rewritten || got.AlreadyBound != already || got.Unreadable != unreadable || got.Raced != 0 {
		t.Fatalf("%s: got %+v, want rewritten=%d alreadyBound=%d unreadable=%d raced=0", column, got, rewritten, already, unreadable)
	}
}

func requireBound(t *testing.T, key []byte, ciphertext string, aad []byte, want string) {
	t.Helper()
	got, err := security.DecryptField(ciphertext, key, aad)
	if err != nil {
		t.Fatalf("the stored value does not open under its binding: %v", err)
	}
	if got != want {
		t.Fatalf("the stored value opened to the wrong plaintext (len %d, want len %d)", len(got), len(want))
	}
}

// TestFieldCiphertextRebinderUpgradesTheV250Format starts from data written by
// the v2.5.0 tag (legacy and bound rows mixed, in every encrypted column) and
// asserts that every field reads back through the normal path, bound, and that
// a second run changes nothing. It runs first per driver: the bound fixture
// rows carry the aad of ids 1..3.
func scenarioUpgradesTheV250Format(t *testing.T) {
	fixture := loadUpgradeFixture(t)
	forEachRebinderDriver(t, func(t *testing.T, database *gorm.DB) {
		for _, email := range []string{"v250-one@example.com", "v250-two@example.com", "v250-three@example.com"} {
			createTwoOwnerUser(t, database, email, nil)
		}
		logoutSessions := map[uint]string{1: "v250-session-1", 2: "v250-session-2"}
		for _, entry := range fixture.Entries {
			if entry.Format == "unbound-probe" {
				continue
			}
			switch entry.Column {
			case models.FieldColumnTOTPSecret:
				setUserCiphertext(t, database, entry.OwnerID, "totp_secret", entry.Ciphertext)
			case models.FieldColumnWebhookURL:
				setUserCiphertext(t, database, entry.OwnerID, "webhook_url", entry.Ciphertext)
			case models.FieldColumnOIDCLogoutIDTokenHint:
				seedLogoutHint(t, database, logoutSessions[entry.OwnerID], entry.OwnerID, entry.Ciphertext)
			}
		}

		// Before the pass the normal path refuses every legacy row.
		for _, entry := range fixture.Entries {
			if entry.Format != "legacy" {
				continue
			}
			if _, err := security.DecryptField(entry.Ciphertext, fixture.key(), aadForTOTPSecret(entry.OwnerID)); err == nil {
				t.Fatalf("%s: the normal read path opened a legacy ciphertext", entry.Name)
			}
		}

		rebinder := newRebinder(database, fixture.key())
		var logged bytes.Buffer
		log.SetOutput(&logged)
		outcomes, err := rebinder.Run(context.Background())
		log.SetOutput(os.Stderr)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		// Each rebound row names its owner, so a rebind is distinguishable from
		// a routine boot, and only rebound rows do.
		wantLines := 0
		for _, entry := range fixture.Entries {
			if entry.Format != "legacy" || entry.Column == models.FieldColumnOIDCLogoutIDTokenHint {
				continue
			}
			wantLines++
			if want := fmt.Sprintf("%s rebound to its owner, owner id=%d", entry.Column, entry.OwnerID); !strings.Contains(logged.String(), want) {
				t.Fatalf("the rebind log must contain %q, got %q", want, logged.String())
			}
		}
		if got := strings.Count(logged.String(), "owner id="); got != wantLines || got != 2 {
			t.Fatalf("expected exactly %d owner lines, got %d: %q", wantLines, got, logged.String())
		}
		requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 2, 1, 0)
		requireCounts(t, outcomes, models.FieldColumnWebhookURL, 0, 2, 0)
		requireCounts(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint, 0, 1, 0)
		if got := outcomeFor(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint); got.Refused != 1 {
			t.Fatalf("an unbound logout hint must be refused, not converted: %+v", got)
		}

		snapshot := map[string]string{}
		for _, entry := range fixture.Entries {
			if entry.Format == "unbound-probe" {
				continue
			}
			var stored string
			var aad []byte
			switch entry.Column {
			case models.FieldColumnTOTPSecret:
				stored, aad = readUserCiphertext(t, database, entry.OwnerID, "totp_secret"), aadForTOTPSecret(entry.OwnerID)
			case models.FieldColumnWebhookURL:
				stored, aad = readUserCiphertext(t, database, entry.OwnerID, "webhook_url"), aadForWebhookURL(entry.OwnerID)
			default:
				stored, aad = readLogoutHint(t, database, logoutSessions[entry.OwnerID]), oidcLogoutIDTokenHintAAD(entry.OwnerID)
				if entry.Format == "legacy" {
					// No release wrote this column unbound: the row stays for the reader to refuse.
					if stored != entry.Ciphertext {
						t.Fatalf("%s: an unbound logout hint was rewritten", entry.Name)
					}
					continue
				}
			}
			requireBound(t, fixture.key(), stored, aad, entry.Plaintext)
			if _, err := security.OpenLegacyUnboundField(stored, fixture.key()); err == nil {
				t.Fatalf("%s: the stored value still opens in the unbound format", entry.Name)
			}
			if entry.Format == "bound" && stored != entry.Ciphertext {
				t.Fatalf("%s: an already bound row was rewritten", entry.Name)
			}
			snapshot[entry.Name] = stored
		}

		// The services read them back through the normal path.
		webhooks := &WebhookSettingsService{secretKey: fixture.key()}
		if got, err := webhooks.DecryptWebhookURL(1, readUserCiphertext(t, database, 1, "webhook_url")); err != nil || got != "https://ntfy.example.test/owner-one" {
			t.Fatalf("DecryptWebhookURL after the pass: %q, %v", got, err)
		}
		totpService := NewTOTPService(db.NewUserRepository(database), fixture.key(), nil)
		if !totpService.Verifiable(readTwoOwnerUser(t, database, 1)) {
			// owner 1 is not totp_enabled in this fixture; Verifiable reads false then.
			enabled := readTwoOwnerUser(t, database, 1)
			enabled.TOTPEnabled = true
			if !totpService.Verifiable(enabled) {
				t.Fatal("the converted TOTP secret is not verifiable")
			}
		}

		// Run again: nothing left to do, nothing moves.
		outcomes, err = rebinder.Run(context.Background())
		if err != nil {
			t.Fatalf("second Run: %v", err)
		}
		requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 0, 3, 0)
		requireCounts(t, outcomes, models.FieldColumnWebhookURL, 0, 2, 0)
		requireCounts(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint, 0, 1, 0)
		if again := readUserCiphertext(t, database, 1, "totp_secret"); again != snapshot["owner1 totp"] {
			t.Fatal("a second run rewrote a bound row")
		}
	})
}

// failingStore wraps the real store with hooks: failOnReplace fails the Nth
// replacement (an interrupted pass); beforeReplace runs just before each one,
// where a test can land a competing write.
type failingStore struct {
	FieldCiphertextStore
	failOnReplace int
	replaced      int
	beforeReplace func(column string, row models.FieldCiphertextRow)
}

var errInterrupted = errors.New("interrupted")

func (store *failingStore) ReplaceFieldCiphertextCAS(ctx context.Context, column string, row models.FieldCiphertextRow, newValue string) (bool, error) {
	store.replaced++
	if store.failOnReplace > 0 && store.replaced == store.failOnReplace {
		return false, errInterrupted
	}
	if store.beforeReplace != nil {
		store.beforeReplace(column, row)
	}
	return store.FieldCiphertextStore.ReplaceFieldCiphertextCAS(ctx, column, row, newValue)
}

func scenarioResumesAfterAnInterruption(t *testing.T) {
	fixture := loadUpgradeFixture(t)
	legacies, plaintexts := fixture.legacyCiphertexts(t, models.FieldColumnTOTPSecret)
	forEachRebinderDriver(t, func(t *testing.T, database *gorm.DB) {
		clearEncryptedRows(t, database)
		var ids []uint
		for index, legacy := range legacies {
			user := createTwoOwnerUser(t, database, fmt.Sprintf("resume-%d@example.com", index), nil)
			setUserCiphertext(t, database, user.ID, "totp_secret", legacy)
			ids = append(ids, user.ID)
		}

		store := &failingStore{FieldCiphertextStore: db.NewFieldCiphertextRepository(database), failOnReplace: 2}
		rebinder := NewFieldCiphertextRebinder(store, fixture.key())
		rebinder.batchSize = 1
		outcomes, err := rebinder.Run(context.Background())
		if !errors.Is(err, errInterrupted) {
			t.Fatalf("Run = %v, want the interruption", err)
		}
		if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Rewritten != 1 {
			t.Fatalf("rewritten before the interruption = %d, want 1", got.Rewritten)
		}
		boundNow := 0
		for index, id := range ids {
			stored := readUserCiphertext(t, database, id, "totp_secret")
			if _, err := security.DecryptField(stored, fixture.key(), aadForTOTPSecret(id)); err == nil {
				boundNow++
			} else if stored != legacies[index] {
				t.Fatalf("an interrupted pass left user %d neither bound nor untouched", id)
			}
		}
		if boundNow != 1 {
			t.Fatalf("%d rows bound after the interruption, want 1", boundNow)
		}

		store.failOnReplace = 0
		outcomes, err = rebinder.Run(context.Background())
		if err != nil {
			t.Fatalf("resumed Run: %v", err)
		}
		requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 1, 1, 0)
		for index, id := range ids {
			requireBound(t, fixture.key(), readUserCiphertext(t, database, id, "totp_secret"), aadForTOTPSecret(id), plaintexts[index])
		}
	})
}

func TestFieldCiphertextRebinderStopsOnACancelledContext(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-cancel")
	fixture := loadUpgradeFixture(t)
	user := createTwoOwnerUser(t, database, "cancel@example.com", nil)
	setUserCiphertext(t, database, user.ID, "totp_secret", fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newRebinder(database, fixture.key()).Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run on a cancelled context = %v, want context.Canceled", err)
	}
}

// contextBlindStore lists one row whatever the context says, so a cancellation
// reaches the rebinder's own per-row check rather than the store's query.
type contextBlindStore struct{ listed bool }

func (store *contextBlindStore) ListFieldCiphertexts(context.Context, string, string, int) ([]models.FieldCiphertextRow, error) {
	if store.listed {
		return nil, nil
	}
	store.listed = true
	return []models.FieldCiphertextRow{{RowKey: "1", OwnerID: 1, Value: "sealed"}}, nil
}

func (store *contextBlindStore) ListUserIDs(context.Context, uint, int) ([]uint, error) {
	return nil, nil
}

// A failing account listing ends the pass: the search for a foreign binding
// cannot be skipped silently.
type failingUserListStore struct{ contextBlindStore }

func (store *failingUserListStore) ListUserIDs(context.Context, uint, int) ([]uint, error) {
	return nil, errors.New("accounts unavailable")
}

type failingRowListStore struct{ contextBlindStore }

func (store *failingRowListStore) ListFieldCiphertexts(context.Context, string, string, int) ([]models.FieldCiphertextRow, error) {
	return nil, errors.New("rows unavailable")
}

func TestFieldCiphertextRebinderEndsThePassWhenTheRowListingFails(t *testing.T) {
	if _, err := NewFieldCiphertextRebinder(&failingRowListStore{}, []byte("a-secret-key-of-at-least-32-bytes!!")).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "rows unavailable") {
		t.Fatalf("Run = %v, want the row listing error", err)
	}
}

func TestFieldCiphertextRebinderEndsThePassWhenTheAccountListingFails(t *testing.T) {
	if _, err := NewFieldCiphertextRebinder(&failingUserListStore{}, []byte("a-secret-key-of-at-least-32-bytes!!")).Run(context.Background()); err == nil || !strings.Contains(err.Error(), "accounts unavailable") {
		t.Fatalf("Run = %v, want the account listing error", err)
	}
}

func (store *contextBlindStore) ReplaceFieldCiphertextCAS(context.Context, string, models.FieldCiphertextRow, string) (bool, error) {
	return false, errors.New("a cancelled pass must not write")
}

func TestFieldCiphertextRebinderChecksTheContextBeforeEachRow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outcomes, err := NewFieldCiphertextRebinder(&contextBlindStore{}, []byte("0123456789abcdef0123456789abcdef")).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run on a cancelled context = %v, want context.Canceled", err)
	}
	if len(outcomes) != 1 || outcomes[0].Rewritten+outcomes[0].AlreadyBound+outcomes[0].Pending() != 0 {
		t.Fatalf("a cancelled pass touched rows: %+v", outcomes)
	}
}

// webhookOnlyStore lists one row, in the webhook column alone: that column is
// never scanned, so the cancellation reaches the rewrite pass's own check.
type webhookOnlyStore struct{ contextBlindStore }

func (store *webhookOnlyStore) ListFieldCiphertexts(ctx context.Context, column string, afterKey string, limit int) ([]models.FieldCiphertextRow, error) {
	if column != models.FieldColumnWebhookURL {
		return nil, nil
	}
	return store.contextBlindStore.ListFieldCiphertexts(ctx, column, afterKey, limit)
}

func TestFieldCiphertextRebinderChecksTheContextBeforeEachRewrittenRow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewFieldCiphertextRebinder(&webhookOnlyStore{}, []byte("0123456789abcdef0123456789abcdef")).Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run on a cancelled context = %v, want context.Canceled", err)
	}
}

func scenarioLeavesAWrongKeyRowByteForByteUntouched(t *testing.T) {
	fixture := loadUpgradeFixture(t)
	legacy := fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret)
	forEachRebinderDriver(t, func(t *testing.T, database *gorm.DB) {
		clearEncryptedRows(t, database)
		legacyOwner := createTwoOwnerUser(t, database, "wrongkey-legacy@example.com", nil)
		boundOwner := createTwoOwnerUser(t, database, "wrongkey-bound@example.com", nil)
		setUserCiphertext(t, database, legacyOwner.ID, "totp_secret", legacy)
		bound, err := security.EncryptField("KRSXG5DSNFXGOIDB", fixture.key(), aadForTOTPSecret(boundOwner.ID))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		setUserCiphertext(t, database, boundOwner.ID, "totp_secret", bound)
		setUserCiphertext(t, database, boundOwner.ID, "webhook_url", "not-even-base64!")
		seedLogoutHint(t, database, "wrongkey-session", legacyOwner.ID, legacy)

		outcomes, err := newRebinder(database, []byte("a-different-secret-key-after-rotation")).Run(context.Background())
		if err != nil {
			t.Fatalf("a wrong key must not fail the pass: %v", err)
		}
		requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 0, 0, 2)
		// A column with no legacy opener never tries the unbound format.
		requireCounts(t, outcomes, models.FieldColumnWebhookURL, 0, 0, 0)
		if got := outcomeFor(t, outcomes, models.FieldColumnWebhookURL); got.Refused != 1 {
			t.Fatalf("an undecodable webhook value must be refused: %+v", got)
		}
		requireCounts(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint, 0, 0, 0)
		if got := outcomeFor(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint); got.Refused != 1 {
			t.Fatalf("an unbound logout hint is never opened: %+v", got)
		}

		if got := readUserCiphertext(t, database, legacyOwner.ID, "totp_secret"); got != legacy {
			t.Fatal("a wrong-key legacy row was modified")
		}
		if got := readUserCiphertext(t, database, boundOwner.ID, "totp_secret"); got != bound {
			t.Fatal("a wrong-key bound row was modified")
		}
		if got := readUserCiphertext(t, database, boundOwner.ID, "webhook_url"); got != "not-even-base64!" {
			t.Fatal("an undecodable value was modified")
		}
		if got := readLogoutHint(t, database, "wrongkey-session"); got != legacy {
			t.Fatal("a wrong-key logout hint was modified")
		}

		// With the right key the same rows convert: nothing was lost.
		outcomes, err = newRebinder(database, fixture.key()).Run(context.Background())
		if err != nil {
			t.Fatalf("Run with the right key: %v", err)
		}
		requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 1, 1, 0)
	})
}

// A restore brings back whatever the backup held. The pass is keyed on the
// data, so a legacy row that reappears after a completed run converts on the
// next one, and until then the normal path refuses it.
func scenarioConvertsALegacyRowRestoredAfterAnEarlierRun(t *testing.T) {
	fixture := loadUpgradeFixture(t)
	legacy := fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret)
	forEachRebinderDriver(t, func(t *testing.T, database *gorm.DB) {
		clearEncryptedRows(t, database)
		user := createTwoOwnerUser(t, database, "restore@example.com", nil)
		setUserCiphertext(t, database, user.ID, "totp_secret", legacy)
		rebinder := newRebinder(database, fixture.key())
		if _, err := rebinder.Run(context.Background()); err != nil {
			t.Fatalf("first Run: %v", err)
		}

		setUserCiphertext(t, database, user.ID, "totp_secret", legacy) // the restore
		if _, err := security.DecryptField(readUserCiphertext(t, database, user.ID, "totp_secret"), fixture.key(), aadForTOTPSecret(user.ID)); err == nil {
			t.Fatal("the normal path opened the restored legacy row")
		}

		outcomes, err := rebinder.Run(context.Background())
		if err != nil {
			t.Fatalf("Run after the restore: %v", err)
		}
		requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 1, 0, 0)
		requireBound(t, fixture.key(), readUserCiphertext(t, database, user.ID, "totp_secret"), aadForTOTPSecret(user.ID), "JBSWY3DPEHPK3PXP")
	})
}

// After the pass a bound ciphertext cannot be carried to another account or
// another field, and the pass does not "repair" such a row either.
func scenarioSwapsAreRefusedAfterTheConversion(t *testing.T) {
	fixture := loadUpgradeFixture(t)
	forEachRebinderDriver(t, func(t *testing.T, database *gorm.DB) {
		clearEncryptedRows(t, database)
		first := createTwoOwnerUser(t, database, "swap-first@example.com", nil)
		second := createTwoOwnerUser(t, database, "swap-second@example.com", nil)
		setUserCiphertext(t, database, first.ID, "totp_secret", fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret))
		boundWebhook, err := security.EncryptField("https://ntfy.example.test/owner-one", fixture.key(), aadForWebhookURL(first.ID))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		setUserCiphertext(t, database, first.ID, "webhook_url", boundWebhook)
		rebinder := newRebinder(database, fixture.key())
		if _, err := rebinder.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}

		firstTOTP := readUserCiphertext(t, database, first.ID, "totp_secret")
		firstWebhook := readUserCiphertext(t, database, first.ID, "webhook_url")
		// Across accounts.
		setUserCiphertext(t, database, second.ID, "totp_secret", firstTOTP)
		if _, err := security.DecryptField(firstTOTP, fixture.key(), aadForTOTPSecret(second.ID)); err == nil {
			t.Fatal("a TOTP ciphertext opened for another account")
		}
		// Across fields of one account.
		setUserCiphertext(t, database, first.ID, "webhook_url", firstTOTP)
		webhooks := &WebhookSettingsService{secretKey: fixture.key()}
		if _, err := webhooks.DecryptWebhookURL(first.ID, firstTOTP); err == nil {
			t.Fatal("a TOTP ciphertext opened as a webhook endpoint")
		}
		if _, err := security.DecryptField(firstWebhook, fixture.key(), aadForTOTPSecret(first.ID)); err == nil {
			t.Fatal("a webhook ciphertext opened as a TOTP secret")
		}

		outcomes, err := rebinder.Run(context.Background())
		if err != nil {
			t.Fatalf("Run over the swapped rows: %v", err)
		}
		requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 0, 1, 0)
		if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Transplanted != 1 {
			t.Fatalf("a TOTP value bound to another account must be reported as moved, not unreadable: %+v", got)
		}
		requireCounts(t, outcomes, models.FieldColumnWebhookURL, 0, 0, 0)
		if got := outcomeFor(t, outcomes, models.FieldColumnWebhookURL); got.Transplanted != 1 {
			t.Fatalf("a TOTP value moved into the webhook column must be reported as moved: %+v", got)
		}
		if readUserCiphertext(t, database, second.ID, "totp_secret") != firstTOTP || readUserCiphertext(t, database, first.ID, "webhook_url") != firstTOTP {
			t.Fatal("the pass rewrote a swapped row")
		}
	})
}

// A write landing between the pass's read and its write wins: the stale
// replacement is dropped, never put over the newer value.
func scenarioNeverClobbersAConcurrentWrite(t *testing.T) {
	fixture := loadUpgradeFixture(t)
	legacy := fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret)
	forEachRebinderDriver(t, func(t *testing.T, database *gorm.DB) {
		clearEncryptedRows(t, database)
		user := createTwoOwnerUser(t, database, "race@example.com", nil)
		setUserCiphertext(t, database, user.ID, "totp_secret", legacy)
		newer, err := security.EncryptField("KRSXG5CTMVRXEZLU", fixture.key(), aadForTOTPSecret(user.ID))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		store := &failingStore{FieldCiphertextStore: db.NewFieldCiphertextRepository(database)}
		store.beforeReplace = func(string, models.FieldCiphertextRow) { setUserCiphertext(t, database, user.ID, "totp_secret", newer) }

		outcomes, err := NewFieldCiphertextRebinder(store, fixture.key()).Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Raced != 1 || got.Rewritten != 0 || got.Pending() != 1 {
			t.Fatalf("TOTP outcome %+v, want one raced row", got)
		}
		if got := readUserCiphertext(t, database, user.ID, "totp_secret"); got != newer {
			t.Fatal("the pass put a stale ciphertext over a concurrent write")
		}
	})
}

func TestFieldCiphertextRebinderLeavesUnboundLogoutHintsForTheReader(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-unattributed")
	fixture := loadUpgradeFixture(t)
	legacy := fixture.legacyCiphertext(t, models.FieldColumnOIDCLogoutIDTokenHint)
	user := createTwoOwnerUser(t, database, "unattributed@example.com", nil)
	seedLogoutHint(t, database, "owned-session", user.ID, legacy)
	// FK enforcement is a runtime pragma; a row without an owner is the shape a
	// pre-031 backup can carry.
	if err := database.Exec("PRAGMA foreign_keys = OFF").Error; err == nil {
		seedLogoutHint(t, database, "orphan-session", 0, legacy)
	}

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := outcomeFor(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint)
	if got.Rewritten != 0 || got.Refused == 0 || got.Refused != got.Pending() {
		t.Fatalf("logout outcome %+v, want every unbound hint refused and none converted", got)
	}
	if readLogoutHint(t, database, "owned-session") != legacy {
		t.Fatal("an unbound logout hint was rewritten")
	}
}

// An unbound ciphertext names no field, so one moved into another column must
// not come out sealed as that column's own value: a TOTP seed in a logout hint
// would otherwise be sent to the provider on sign-out, and a webhook endpoint
// in a TOTP column would become a second factor.
func TestFieldCiphertextRebinderRefusesAnUnboundValueMovedFromAnotherColumn(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-moved")
	fixture := loadUpgradeFixture(t)
	legacyTOTP := fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret)
	legacyWebhook := fixture.legacyCiphertext(t, models.FieldColumnWebhookURL)
	owner := createTwoOwnerUser(t, database, "moved-owner@example.com", nil)
	setUserCiphertext(t, database, owner.ID, "totp_secret", legacyWebhook)
	setUserCiphertext(t, database, owner.ID, "webhook_url", legacyTOTP)
	seedLogoutHint(t, database, "moved-session", owner.ID, legacyTOTP)

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, column := range []string{models.FieldColumnTOTPSecret, models.FieldColumnWebhookURL, models.FieldColumnOIDCLogoutIDTokenHint} {
		if got := outcomeFor(t, outcomes, column); got.Rewritten != 0 || got.Refused != 1 {
			t.Fatalf("%s: outcome %+v, want the moved value refused", column, got)
		}
	}
	if readUserCiphertext(t, database, owner.ID, "totp_secret") != legacyWebhook ||
		readUserCiphertext(t, database, owner.ID, "webhook_url") != legacyTOTP ||
		readLogoutHint(t, database, "moved-session") != legacyTOTP {
		t.Fatal("a moved unbound value was rewritten")
	}
}

// A legacy ciphertext copied into a second account's row is bound to neither:
// the unbound format cannot say which copy is the owner's, so sealing either
// would launder the transplant into a valid binding.
func TestFieldCiphertextRebinderRefusesALegacyValueHeldByTwoAccounts(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-dup")
	fixture := loadUpgradeFixture(t)
	legacy := fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret)
	first := createTwoOwnerUser(t, database, "dup-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "dup-second@example.com", nil)
	setUserCiphertext(t, database, first.ID, "totp_secret", legacy)
	setUserCiphertext(t, database, second.ID, "totp_secret", legacy)

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Rewritten != 0 || got.Duplicated != 2 || got.Pending() != 2 {
		t.Fatalf("outcome %+v, want both copies refused as duplicated and none rewritten", got)
	}
	if readUserCiphertext(t, database, first.ID, "totp_secret") != legacy || readUserCiphertext(t, database, second.ID, "totp_secret") != legacy {
		t.Fatal("a duplicated legacy value was rewritten")
	}

	// The same value held once converts: the refusal is the duplicate, not the value.
	setUserCiphertext(t, database, second.ID, "totp_secret", "")
	outcomes, err = newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run after removing the copy: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Rewritten != 1 || got.Duplicated != 0 {
		t.Fatalf("outcome %+v, want the single legacy value converted", got)
	}
}

// A bound value moved to another account is told apart from a key problem:
// the key opens it under its real owner's binding. A value no account's
// binding opens stays unreadable, and the probe budget bounds the search.
func TestFieldCiphertextRebinderNamesABoundValueMovedToAnotherAccount(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-moved-bound")
	fixture := loadUpgradeFixture(t)
	key := fixture.key()
	first := createTwoOwnerUser(t, database, "mb-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "mb-second@example.com", nil)
	third := createTwoOwnerUser(t, database, "mb-third@example.com", nil)
	seal := func(owner uint, plaintext string) string {
		sealed, err := security.EncryptField(plaintext, key, aadForTOTPSecret(owner))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		return sealed
	}
	firstSealed := seal(first.ID, "JBSWY3DPEHPK3PXP")
	setUserCiphertext(t, database, first.ID, "totp_secret", firstSealed)
	setUserCiphertext(t, database, second.ID, "totp_secret", firstSealed)
	otherKey, err := security.EncryptField("JBSWY3DPEHPK3PXP", []byte("another-secret-key-of-32-bytes!!"), aadForTOTPSecret(third.ID))
	if err != nil {
		t.Fatalf("seal under another key: %v", err)
	}
	setUserCiphertext(t, database, third.ID, "totp_secret", otherKey)

	outcomes, err := newRebinder(database, key).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret)
	if got.AlreadyBound != 1 || got.Transplanted != 1 || got.Unreadable != 1 || got.Rewritten != 0 {
		t.Fatalf("outcome %+v, want one bound, one moved to another account, one unreadable", got)
	}
	if readUserCiphertext(t, database, second.ID, "totp_secret") != firstSealed {
		t.Fatal("a moved value was rewritten")
	}

	budgeted := newRebinder(database, key)
	budgeted.probeBudget = 1
	outcomes, err = budgeted.Run(context.Background())
	if err != nil {
		t.Fatalf("Run with a spent probe budget: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Transplanted+got.Unreadable != 2 || got.Unreadable < 1 {
		t.Fatalf("a spent probe budget must leave values unclassified, not drop them: %+v", got)
	}
}

// A real move: the source row is emptied, so no non-empty row names its owner.
// The account is still found among the instance's accounts.
func TestFieldCiphertextRebinderNamesAMovedValueWhoseSourceRowIsEmpty(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-moved-empty-source")
	fixture := loadUpgradeFixture(t)
	first := createTwoOwnerUser(t, database, "me-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "me-second@example.com", nil)
	sealed, err := security.EncryptField("JBSWY3DPEHPK3PXP", fixture.key(), aadForTOTPSecret(first.ID))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	setUserCiphertext(t, database, first.ID, "totp_secret", "")
	setUserCiphertext(t, database, second.ID, "totp_secret", sealed)

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Transplanted != 1 || got.Unreadable != 0 || got.ProbesExhausted != 0 {
		t.Fatalf("outcome %+v, want the moved value named as a transplant", got)
	}
}

// A bound value moved into ANOTHER column (the webhook column here, of the same
// or another account) opens under the aad of the column it came from.
func TestFieldCiphertextRebinderNamesAValueMovedFromAnotherColumn(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-moved-column")
	fixture := loadUpgradeFixture(t)
	first := createTwoOwnerUser(t, database, "mc-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "mc-second@example.com", nil)
	sealed, err := security.EncryptField("JBSWY3DPEHPK3PXP", fixture.key(), aadForTOTPSecret(first.ID))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	setUserCiphertext(t, database, first.ID, "totp_secret", "")
	setUserCiphertext(t, database, second.ID, "webhook_url", sealed)

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnWebhookURL); got.Transplanted != 1 || got.Refused != 0 {
		t.Fatalf("outcome %+v, want the cross-column value named as a transplant", got)
	}
}

// The duplicate is judged on the plaintext: a legacy copy planted beside an
// already converted original, and a legacy copy whose base64 carries a newline
// (the decoder ignores it), are both refused.
func TestFieldCiphertextRebinderRefusesALegacyCopyOfAConvertedOrReencodedValue(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-dup-plaintext")
	fixture := loadUpgradeFixture(t)
	legacy := fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret)
	plaintext, err := security.OpenLegacyUnboundField(legacy, fixture.key())
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	first := createTwoOwnerUser(t, database, "dp-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "dp-second@example.com", nil)
	converted, err := security.EncryptField(plaintext, fixture.key(), aadForTOTPSecret(first.ID))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	setUserCiphertext(t, database, first.ID, "totp_secret", converted)
	setUserCiphertext(t, database, second.ID, "totp_secret", legacy)

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.AlreadyBound != 1 || got.Duplicated != 1 || got.Rewritten != 0 {
		t.Fatalf("outcome %+v, want the legacy copy refused beside the converted original", got)
	}
	if readUserCiphertext(t, database, second.ID, "totp_secret") != legacy {
		t.Fatal("a legacy copy of a converted value was rewritten")
	}

	setUserCiphertext(t, database, first.ID, "totp_secret", legacy)
	setUserCiphertext(t, database, second.ID, "totp_secret", legacy[:10]+"\n"+legacy[10:])
	outcomes, err = newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run with a re-encoded copy: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Duplicated != 2 || got.Rewritten != 0 {
		t.Fatalf("outcome %+v, want both encodings of one value refused", got)
	}
}

// captureRebindLog returns what the log package prints until the test ends.
func captureRebindLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &buffer
}

// The bound holder of a duplicated secret is named beside the legacy copy:
// the operator clears both, and the legacy row alone is not the whole set.
func TestFieldCiphertextRebinderNamesTheBoundHolderOfADuplicatedSecret(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-dup-bound-holder")
	fixture := loadUpgradeFixture(t)
	legacy := fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret)
	plaintext, err := security.OpenLegacyUnboundField(legacy, fixture.key())
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	holder := createTwoOwnerUser(t, database, "bh-holder@example.com", nil)
	copied := createTwoOwnerUser(t, database, "bh-copy@example.com", nil)
	converted, err := security.EncryptField(plaintext, fixture.key(), aadForTOTPSecret(holder.ID))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	setUserCiphertext(t, database, holder.ID, "totp_secret", converted)
	setUserCiphertext(t, database, copied.ID, "totp_secret", legacy)
	output := captureRebindLog(t)

	if _, err := newRebinder(database, fixture.key()).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, want := range []string{
		fmt.Sprintf("users.totp_secret value also held by another row, owner id=%d", holder.ID),
		fmt.Sprintf("users.totp_secret NOT converted, legacy value shared by several accounts, owner id=%d", copied.ID),
	} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("log is missing %q:\n%s", want, output.String())
		}
	}
	if strings.Contains(output.String(), plaintext) {
		t.Fatal("the log carries a plaintext")
	}
}

// A row whose search for a foreign binding stopped at the budget names its
// owner, so the operator can find what the summary count refers to.
func TestFieldCiphertextRebinderNamesEachRowItCouldNotFullySearch(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-exhausted-owner")
	fixture := loadUpgradeFixture(t)
	first := createTwoOwnerUser(t, database, "xo-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "xo-second@example.com", nil)
	foreign, err := security.EncryptField("JBSWY3DPEHPK3PXP", []byte("another-secret-key-of-32-bytes!!"), aadForTOTPSecret(first.ID))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	setUserCiphertext(t, database, second.ID, "totp_secret", foreign)
	output := captureRebindLog(t)
	budgeted := newRebinder(database, fixture.key())
	budgeted.probeBudget = 1
	if _, err := budgeted.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := fmt.Sprintf("users.totp_secret row not fully searched for another account's binding (probe budget spent), owner id=%d", second.ID)
	if !strings.Contains(output.String(), want) {
		t.Fatalf("log is missing %q:\n%s", want, output.String())
	}
}

// countingStore records how often a pass lists accounts and each column's rows.
type countingStore struct {
	FieldCiphertextStore
	userLists int
	rowLists  map[string]int
}

func (store *countingStore) ListUserIDs(ctx context.Context, afterID uint, limit int) ([]uint, error) {
	store.userLists++
	return store.FieldCiphertextStore.ListUserIDs(ctx, afterID, limit)
}

func (store *countingStore) ListFieldCiphertexts(ctx context.Context, column string, afterKey string, limit int) ([]models.FieldCiphertextRow, error) {
	store.rowLists[column]++
	return store.FieldCiphertextStore.ListFieldCiphertexts(ctx, column, afterKey, limit)
}

// Accounts are listed once per pass (one page plus the empty page that ends
// it), and a column with no legacy opener is walked once, by the rewrite pass,
// never by a duplicate scan as well.
func TestFieldCiphertextRebinderListsAccountsOnceAndSkipsTheScanWithoutALegacyOpener(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-list-once")
	fixture := loadUpgradeFixture(t)
	createTwoOwnerUser(t, database, "lo-first@example.com", nil)
	store := &countingStore{FieldCiphertextStore: db.NewFieldCiphertextRepository(database), rowLists: map[string]int{}}
	if _, err := NewFieldCiphertextRebinder(store, fixture.key()).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if store.userLists != 2 {
		t.Fatalf("accounts listed %d times, want one page and the empty page that ends the walk", store.userLists)
	}
	if got := store.rowLists[models.FieldColumnWebhookURL]; got != 1 {
		t.Fatalf("a column with no legacy opener was listed %d times, want 1 (no scan walk)", got)
	}
	if got := store.rowLists[models.FieldColumnTOTPSecret]; got != 2 {
		t.Fatalf("the legacy column was listed %d times, want 2 (scan and rewrite)", got)
	}
}

// A search cut short by the probe budget is counted, not silent.
func TestFieldCiphertextRebinderCountsProbesCutShortByTheBudget(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-probes-exhausted")
	fixture := loadUpgradeFixture(t)
	first := createTwoOwnerUser(t, database, "pe-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "pe-second@example.com", nil)
	foreign, err := security.EncryptField("JBSWY3DPEHPK3PXP", []byte("another-secret-key-of-32-bytes!!"), aadForTOTPSecret(first.ID))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	setUserCiphertext(t, database, second.ID, "totp_secret", foreign)
	budgeted := newRebinder(database, fixture.key())
	budgeted.probeBudget = 1
	outcomes, err := budgeted.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Unreadable != 1 || got.ProbesExhausted != 1 {
		t.Fatalf("outcome %+v, want one unreadable row with its exhausted search counted", got)
	}
	outcomes, err = newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Unreadable != 1 || got.ProbesExhausted != 0 {
		t.Fatalf("outcome %+v, want a full search with nothing exhausted", got)
	}
}

// The same holds for a column with no legacy opener: a webhook endpoint bound
// to the first account and found in the second's row is a transplant.
func TestFieldCiphertextRebinderNamesABoundWebhookMovedToAnotherAccount(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-moved-webhook")
	fixture := loadUpgradeFixture(t)
	first := createTwoOwnerUser(t, database, "mw-first@example.com", nil)
	second := createTwoOwnerUser(t, database, "mw-second@example.com", nil)
	sealed, err := security.EncryptField("https://ntfy.example.test/first", fixture.key(), aadForWebhookURL(first.ID))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	setUserCiphertext(t, database, first.ID, "webhook_url", sealed)
	setUserCiphertext(t, database, second.ID, "webhook_url", sealed)

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnWebhookURL); got.AlreadyBound != 1 || got.Transplanted != 1 || got.Refused != 0 {
		t.Fatalf("outcome %+v, want one bound and one moved to another account", got)
	}
}

func TestLegacyPlaintextShapes(t *testing.T) {
	for value, want := range map[string]bool{
		"JBSWY3DPEHPK3PXP":                true,
		"JBSWY3DPEHPK3PXP====":            true,
		"JBSWY3DP":                        false,
		"https://ntfy.example.test/owner": false,
		"not base32!":                     false,
	} {
		if got := legacyTOTPSecretShape(value); got != want {
			t.Fatalf("legacyTOTPSecretShape(%q) = %v, want %v", value, got, want)
		}
	}
}

// No release wrote users.webhook_url unbound, so the column has no legacy
// opener: an unbound value in it, URL-shaped or not, is refused and the row is
// left as it was.
func TestFieldCiphertextRebinderRefusesAnUnboundWebhookValue(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-webhook-unbound")
	fixture := loadUpgradeFixture(t)
	unbound := fixture.legacyCiphertext(t, models.FieldColumnWebhookURL)
	owner := createTwoOwnerUser(t, database, "webhook-unbound@example.com", nil)
	setUserCiphertext(t, database, owner.ID, "webhook_url", unbound)

	outcomes, err := newRebinder(database, fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnWebhookURL); got.Rewritten != 0 || got.Refused != 1 || got.AlreadyBound != 0 {
		t.Fatalf("webhook outcome %+v, want the unbound URL refused and none rewritten", got)
	}
	if readUserCiphertext(t, database, owner.ID, "webhook_url") != unbound {
		t.Fatal("an unbound webhook value was rewritten")
	}
}

func TestFieldCiphertextRebinderValidatesItsInputs(t *testing.T) {
	if _, err := (*FieldCiphertextRebinder)(nil).Run(context.Background()); err == nil {
		t.Fatal("a nil rebinder must refuse to run")
	}
	database := newTwoOwnerIntegrationDatabase(t, "field-rebind-inputs")
	if _, err := newRebinder(database, nil).Run(context.Background()); err == nil {
		t.Fatal("an empty secret key must refuse to run")
	}
	repo := db.NewFieldCiphertextRepository(database)
	if _, err := repo.ListFieldCiphertexts(context.Background(), "nope.nope", "", 10); !errors.Is(err, db.ErrFieldCiphertextColumnUnknown) {
		t.Fatalf("ListFieldCiphertexts on an unknown column = %v", err)
	}
	if _, err := repo.ListFieldCiphertexts(context.Background(), models.FieldColumnTOTPSecret, "not-a-number", 10); err == nil {
		t.Fatal("a malformed cursor must be refused")
	}
	if _, err := repo.ReplaceFieldCiphertextCAS(context.Background(), "nope.nope", models.FieldCiphertextRow{}, "x"); !errors.Is(err, db.ErrFieldCiphertextColumnUnknown) {
		t.Fatalf("ReplaceFieldCiphertextCAS on an unknown column = %v", err)
	}
	if _, err := repo.ReplaceFieldCiphertextCAS(context.Background(), models.FieldColumnOIDCLogoutIDTokenHint, models.FieldCiphertextRow{RowKey: "s"}, "x"); err == nil {
		t.Fatal("a logout row with no owner must be refused")
	}
	if rows, err := repo.ListFieldCiphertexts(context.Background(), models.FieldColumnWebhookURL, "", 0); err != nil || len(rows) != 0 {
		t.Fatalf("ListFieldCiphertexts on an empty table = %v, %v", rows, err)
	}
	if ids, err := repo.ListUserIDs(context.Background(), 0, 0); err != nil || len(ids) != 0 {
		t.Fatalf("ListUserIDs on an empty table = %v, %v", ids, err)
	}
}

var encryptFieldCall = regexp.MustCompile(`security\.EncryptField\(`)
var encryptFieldBoundCall = regexp.MustCompile(`security\.EncryptField\([^,]+,[^,]+,\s*([A-Za-z_]\w*)\(`)

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func nonTestGoFiles(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(filepath.Join(repositoryRoot(t), root), func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			relative, _ := filepath.Rel(repositoryRoot(t), path)
			files[filepath.ToSlash(relative)] = string(content)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	return files
}

// Every place the application seals a field names its aad function at the
// call; the rebinder must know each one. The set is read from the source, so a
// column added later without a rebinder entry fails here.
func TestEveryEncryptFieldCallSiteIsCoveredByTheRebinder(t *testing.T) {
	sealed := map[string]bool{}
	calls := 0
	for _, content := range nonTestGoFiles(t, "internal", "cmd") {
		calls += len(encryptFieldCall.FindAllString(content, -1))
		for _, match := range encryptFieldBoundCall.FindAllStringSubmatch(content, -1) {
			sealed[match[1]] = true
		}
	}
	if calls == 0 || len(sealed) == 0 {
		t.Fatalf("the scan found %d EncryptField call sites and %d aad functions; it measures nothing", calls, len(sealed))
	}

	covered := map[string]bool{}
	for _, column := range FieldCiphertextColumns() {
		name := runtime.FuncForPC(reflect.ValueOf(column.AAD).Pointer()).Name()
		covered[name[strings.LastIndex(name, ".")+1:]] = true
	}
	var missing, extra []string
	for name := range sealed {
		if !covered[name] {
			missing = append(missing, name)
		}
	}
	for name := range covered {
		if !sealed[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("EncryptField seals under %v that the rebinder does not cover, and the rebinder covers %v that nothing seals: add or remove the column in FieldCiphertextColumns", missing, extra)
	}
}

// The unbound format is opened by the migration alone: no other non-test file
// may reference the door, and the normal read path keeps no fallback.
func TestOnlyTheRebinderOpensTheLegacyUnboundFormat(t *testing.T) {
	allowed := map[string]bool{
		"internal/security/field_crypto_legacy.go":       true,
		"internal/services/field_ciphertext_rebinder.go": true,
	}
	var users []string
	for path, content := range nonTestGoFiles(t, "internal", "cmd") {
		if strings.Contains(content, "OpenLegacyUnboundField") && !allowed[path] {
			users = append(users, path)
		}
	}
	if len(users) > 0 {
		t.Fatalf("these files open the unbound ciphertext format outside the migration: %v", users)
	}
	core := nonTestGoFiles(t, "internal/security")["internal/security/field_crypto.go"]
	if strings.Contains(core, "nil)") {
		t.Fatal("field_crypto.go opens a payload with a nil aad: the unbound fallback is back in the normal read path")
	}
}
