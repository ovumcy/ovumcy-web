package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

// Reading and rewriting stored fields across a key rotation. The "rotated
// from" key of the rebinder scenarios is the v2.5.0 fixture's own, so the
// unbound values that fixture holds are values the previous key sealed.

const (
	rotatedFrom = "rotated-from-this-one-tests-0001"
	rotatedTo   = "rotated-to-this-one-for-tests-0001"
	neverSet    = "configured-nowhere-in-tests-00001"
)

const rotationSeed = "JBSWY3DPEHPK3PXP"

func sealUnder(t *testing.T, key []byte, plaintext string, aad []byte) string {
	t.Helper()
	sealed, err := security.EncryptField(plaintext, key, aad)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	return sealed
}

func (fixture upgradeFixture) boundEntry(t *testing.T, column string, owner uint) (string, string) {
	t.Helper()
	for _, entry := range fixture.Entries {
		if entry.Column == column && entry.OwnerID == owner && entry.Format == "bound" {
			return entry.Ciphertext, entry.Plaintext
		}
	}
	t.Fatalf("no bound %s entry for owner %d in the fixture", column, owner)
	return "", ""
}

func requireUnderCurrentKey(t *testing.T, stored string, key []byte, aad []byte, want string) {
	t.Helper()
	if !security.FieldSealedUnder(stored, key) {
		t.Fatal("the stored value does not name the current key")
	}
	requireBound(t, key, stored, aad, want)
}

// A row the previous key sealed is an ordinary bound row to the boot pass. An
// unbound one it sealed is left as it is, and converted under the current key
// only by the pass `ovumcy reencrypt-fields` runs.
func TestASVS_V11_2_2_BootPassReadsRowsUnderThePreviousKey(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "rebind-previous")
	fixture := loadUpgradeFixture(t)
	previous, current := fixture.key(), []byte(rotatedTo)
	// The fixture's bound rows carry the binding of ids 1..3.
	for _, email := range []string{"prev-one@example.com", "prev-two@example.com", "prev-three@example.com"} {
		createTwoOwnerUser(t, database, email, nil)
	}
	legacies, plaintexts := fixture.legacyCiphertexts(t, models.FieldColumnTOTPSecret)
	olderBound, _ := fixture.boundEntry(t, models.FieldColumnTOTPSecret, 3)
	olderWebhook, _ := fixture.boundEntry(t, models.FieldColumnWebhookURL, 1)
	named := map[string]string{
		"totp":    sealUnder(t, previous, "KRSXG5CTMVRXEZLU", aadForTOTPSecret(2)),
		"webhook": sealUnder(t, previous, "https://ntfy.example/two", aadForWebhookURL(2)),
		"hint":    sealUnder(t, previous, "hint-of-owner-two", oidcLogoutIDTokenHintAAD(2)),
	}
	setUserCiphertext(t, database, 1, "totp_secret", legacies[0])
	setUserCiphertext(t, database, 2, "totp_secret", named["totp"])
	setUserCiphertext(t, database, 3, "totp_secret", olderBound)
	setUserCiphertext(t, database, 1, "webhook_url", olderWebhook)
	setUserCiphertext(t, database, 2, "webhook_url", named["webhook"])
	seedLogoutHint(t, database, "prev-session", 2, named["hint"])

	// Without the previous key the pass is what it was: nothing opens.
	alone := newRebinder(database, current)
	outcomes, err := alone.Run(context.Background())
	if err != nil {
		t.Fatalf("Run without the previous key: %v", err)
	}
	requireCounts(t, outcomes, models.FieldColumnTOTPSecret, 0, 0, 3)
	if got := outcomeFor(t, outcomes, models.FieldColumnWebhookURL); got.Refused != 2 || got.AlreadyBound != 0 || got.Rewritten != 0 {
		t.Fatalf("webhook without the previous key = %+v, want both refused", got)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint); got.Refused != 1 || got.AlreadyBound != 0 {
		t.Fatalf("hint without the previous key = %+v, want it refused", got)
	}
	if needing, err := alone.CountNeedingPreviousKey(context.Background()); err != nil || needing != 0 {
		t.Fatalf("count without a previous key = %d, %v", needing, err)
	}

	rebinder := newRebinder(database, current).WithPreviousSecretKey(previous)
	if needing, err := rebinder.CountNeedingPreviousKey(context.Background()); err != nil || needing != 6 {
		t.Fatalf("count before the pass = %d, %v; want 6", needing, err)
	}
	logged := captureRebindLog(t)
	outcomes, err = rebinder.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for column, want := range map[string]FieldRebindOutcome{
		models.FieldColumnTOTPSecret:            {AwaitingReencrypt: 1, AlreadyBound: 2},
		models.FieldColumnWebhookURL:            {AlreadyBound: 2},
		models.FieldColumnOIDCLogoutIDTokenHint: {AlreadyBound: 1},
	} {
		want.Column = column
		if got := outcomeFor(t, outcomes, column); got != want {
			t.Fatalf("%s: got %+v, want %+v", column, got, want)
		}
	}
	if logged.Len() != 0 {
		t.Fatalf("a row under the previous key was reported: %q", logged.String())
	}
	if readUserCiphertext(t, database, 1, "totp_secret") != legacies[0] {
		t.Fatal("the boot pass rewrote an unbound value only the previous key opens")
	}
	if needing, err := rebinder.CountNeedingPreviousKey(context.Background()); err != nil || needing != 6 {
		t.Fatalf("count after the boot pass = %d, %v; want 6", needing, err)
	}

	outcomes, err = newRebinder(database, current).WithPreviousSecretKey(previous).ConvertPreviousKeyValues().Run(context.Background())
	if err != nil {
		t.Fatalf("Run, converting: %v", err)
	}
	if got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got != (FieldRebindOutcome{Column: models.FieldColumnTOTPSecret, Rewritten: 1, AlreadyBound: 2}) {
		t.Fatalf("converting pass = %+v", got)
	}
	// The one conversion logs itself; a refusal says NOT converted.
	if strings.Contains(logged.String(), "NOT converted") || strings.Count(logged.String(), "field rebind:") != 1 {
		t.Fatalf("log of the converting pass: %q", logged.String())
	}
	requireUnderCurrentKey(t, readUserCiphertext(t, database, 1, "totp_secret"), current, aadForTOTPSecret(1), plaintexts[0])
	for name, pair := range map[string][2]string{
		"named totp":    {readUserCiphertext(t, database, 2, "totp_secret"), named["totp"]},
		"older totp":    {readUserCiphertext(t, database, 3, "totp_secret"), olderBound},
		"older webhook": {readUserCiphertext(t, database, 1, "webhook_url"), olderWebhook},
		"named webhook": {readUserCiphertext(t, database, 2, "webhook_url"), named["webhook"]},
		"named hint":    {readLogoutHint(t, database, "prev-session"), named["hint"]},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: the boot pass rewrote a bound row under the previous key", name)
		}
	}
	if needing, err := rebinder.CountNeedingPreviousKey(context.Background()); err != nil || needing != 5 {
		t.Fatalf("count after the pass = %d, %v; want 5", needing, err)
	}
}

// A start with a mistyped SECRET_KEY and the right previous key must not take
// the unbound rows over: once the typo is corrected and forgotten, nothing
// would open them. A row the current key opens is still converted at boot, with
// or without a previous key set.
func TestASVS_V11_2_2_AStartWithAMistypedKeyLeavesUnboundRowsRecoverable(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "rebind-mistyped")
	fixture := loadUpgradeFixture(t)
	legacies, plaintexts := fixture.legacyCiphertexts(t, models.FieldColumnTOTPSecret)
	user := createTwoOwnerUser(t, database, "mistyped-key@example.com", nil)
	setUserCiphertext(t, database, user.ID, "totp_secret", legacies[0])
	run := func(rebinder *FieldCiphertextRebinder) FieldRebindOutcome {
		t.Helper()
		outcomes, err := rebinder.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		return outcomeFor(t, outcomes, models.FieldColumnTOTPSecret)
	}

	got := run(newRebinder(database, []byte(neverSet)).WithPreviousSecretKey(fixture.key()))
	if got.AwaitingReencrypt != 1 || got.Rewritten != 0 || got.Pending() != 0 {
		t.Fatalf("mistyped key: %+v, want the row left for the command", got)
	}
	if readUserCiphertext(t, database, user.ID, "totp_secret") != legacies[0] {
		t.Fatal("a start under a mistyped key rewrote the row")
	}

	got = run(newRebinder(database, fixture.key()).WithPreviousSecretKey([]byte(neverSet)))
	if got.Rewritten != 1 || got.AwaitingReencrypt != 0 {
		t.Fatalf("the key that sealed the row: %+v, want it converted at boot", got)
	}
	requireUnderCurrentKey(t, readUserCiphertext(t, database, user.ID, "totp_secret"), fixture.key(), aadForTOTPSecret(user.ID), plaintexts[0])
}

// The count the start-up warning shows also holds an unbound value the previous
// key sealed, and not one the current key sealed.
func TestFieldCiphertextRebinderCountsAnUnboundValueOnlyUnderThePreviousKey(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "rebind-count-unbound")
	fixture := loadUpgradeFixture(t)
	user := createTwoOwnerUser(t, database, "count-unbound@example.com", nil)
	setUserCiphertext(t, database, user.ID, "totp_secret", fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret))
	seedLogoutHint(t, database, "count-session", user.ID, sealUnder(t, []byte(neverSet), "nobody", oidcLogoutIDTokenHintAAD(user.ID)))

	for name, testCase := range map[string]struct {
		current, previous []byte
		want              int
	}{
		"under the previous key": {[]byte(rotatedTo), fixture.key(), 1},
		"under the current key":  {fixture.key(), []byte(rotatedTo), 0},
		"under neither":          {[]byte(rotatedTo), []byte(rotatedFrom), 0},
	} {
		got, err := newRebinder(database, testCase.current).WithPreviousSecretKey(testCase.previous).CountNeedingPreviousKey(context.Background())
		if err != nil || got != testCase.want {
			t.Errorf("%s: count = %d, %v; want %d", name, got, err, testCase.want)
		}
	}

	failing := NewFieldCiphertextRebinder(&failingRowListStore{}, []byte(rotatedTo)).WithPreviousSecretKey(fixture.key())
	if _, err := failing.CountNeedingPreviousKey(context.Background()); err == nil {
		t.Fatal("a listing failure must end the count with an error")
	}
}

// A copied value is refused whichever of the two keys sealed the original or
// the copy.
func TestASVS_V11_2_2_ADuplicatedValueIsRefusedUnderEitherKey(t *testing.T) {
	fixture := loadUpgradeFixture(t)
	legacies, plaintexts := fixture.legacyCiphertexts(t, models.FieldColumnTOTPSecret)
	legacy, plaintext := legacies[0], plaintexts[0]
	sealedBy, other := fixture.key(), []byte(rotatedTo)

	for name, testCase := range map[string]struct {
		current, previous, holder []byte
	}{
		"holder current, copy previous":  {other, sealedBy, other},
		"holder previous, copy previous": {other, sealedBy, sealedBy},
		"holder previous, copy current":  {sealedBy, other, other},
	} {
		t.Run(name, func(t *testing.T) {
			database := newTwoOwnerIntegrationDatabase(t, "rebind-previous-dup")
			holder := createTwoOwnerUser(t, database, "dup-holder@example.com", nil)
			copied := createTwoOwnerUser(t, database, "dup-copy@example.com", nil)
			held := sealUnder(t, testCase.holder, plaintext, aadForTOTPSecret(holder.ID))
			setUserCiphertext(t, database, holder.ID, "totp_secret", held)
			setUserCiphertext(t, database, copied.ID, "totp_secret", legacy)

			for pass, rebinder := range map[string]*FieldCiphertextRebinder{
				"boot":    newRebinder(database, testCase.current).WithPreviousSecretKey(testCase.previous),
				"command": newRebinder(database, testCase.current).WithPreviousSecretKey(testCase.previous).ConvertPreviousKeyValues(),
			} {
				outcomes, err := rebinder.Run(context.Background())
				if err != nil {
					t.Fatalf("%s: Run: %v", pass, err)
				}
				got := outcomeFor(t, outcomes, models.FieldColumnTOTPSecret)
				if got.Duplicated != 1 || got.Rewritten != 0 || got.AlreadyBound != 1 {
					t.Fatalf("%s: outcome %+v, want the copy refused as duplicated", pass, got)
				}
				if readUserCiphertext(t, database, copied.ID, "totp_secret") != legacy || readUserCiphertext(t, database, holder.ID, "totp_secret") != held {
					t.Fatalf("%s: a duplicated value was rewritten", pass)
				}
			}
		})
	}
}

// A bound value moved to another account or another column is named as moved
// under either key, and stays where it was put.
func TestASVS_V11_2_2_AMovedValueIsNamedUnderEitherKey(t *testing.T) {
	for name, key := range map[string]string{"current": rotatedTo, "previous": rotatedFrom} {
		t.Run(name, func(t *testing.T) {
			database := newTwoOwnerIntegrationDatabase(t, "rebind-previous-moved")
			source := createTwoOwnerUser(t, database, "moved-source@example.com", nil)
			target := createTwoOwnerUser(t, database, "moved-target@example.com", nil)
			moved := sealUnder(t, []byte(key), rotationSeed, aadForTOTPSecret(source.ID))
			setUserCiphertext(t, database, target.ID, "totp_secret", moved)
			setUserCiphertext(t, database, target.ID, "webhook_url", moved)

			outcomes, err := newRebinder(database, []byte(rotatedTo)).WithPreviousSecretKey([]byte(rotatedFrom)).Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			for _, column := range []string{models.FieldColumnTOTPSecret, models.FieldColumnWebhookURL} {
				if got := outcomeFor(t, outcomes, column); got.Transplanted != 1 || got.Rewritten != 0 || got.AlreadyBound != 0 {
					t.Fatalf("%s: outcome %+v, want one moved row", column, got)
				}
			}
			if readUserCiphertext(t, database, target.ID, "totp_secret") != moved || readUserCiphertext(t, database, target.ID, "webhook_url") != moved {
				t.Fatal("a moved value was rewritten")
			}
		})
	}
}

// reencryptRows is one value per encrypted column, plus the two older shapes a
// rotation meets: a value without a key id and one already under the new key.
type reencryptRows struct {
	database                      *gorm.DB
	named, older, already         models.User
	namedTOTP, olderTOTP          string
	alreadyTOTP, webhook, hintRow string
}

func seedReencryptRows(t *testing.T, name string) reencryptRows {
	t.Helper()
	database := newTwoOwnerIntegrationDatabase(t, name)
	fixture := loadUpgradeFixture(t)
	rows := reencryptRows{database: database}
	rows.named = createTwoOwnerUser(t, database, "re-named@example.com", nil)
	rows.older = createTwoOwnerUser(t, database, "re-older@example.com", nil)
	rows.already = createTwoOwnerUser(t, database, "re-already@example.com", nil)
	previous := fixture.key()
	// The older shape is the named one with marker and id removed: the form
	// every release before key ids wrote.
	older := sealUnder(t, previous, "older", aadForTOTPSecret(rows.older.ID))
	rows.olderTOTP = older[strings.LastIndex(older, ".")+1:]
	rows.namedTOTP = sealUnder(t, previous, "named", aadForTOTPSecret(rows.named.ID))
	rows.alreadyTOTP = sealUnder(t, []byte(rotatedTo), "already", aadForTOTPSecret(rows.already.ID))
	rows.webhook = sealUnder(t, previous, "https://ntfy.example/re", aadForWebhookURL(rows.named.ID))
	rows.hintRow = sealUnder(t, previous, "hint-re", oidcLogoutIDTokenHintAAD(rows.named.ID))
	setUserCiphertext(t, database, rows.named.ID, "totp_secret", rows.namedTOTP)
	setUserCiphertext(t, database, rows.older.ID, "totp_secret", rows.olderTOTP)
	setUserCiphertext(t, database, rows.already.ID, "totp_secret", rows.alreadyTOTP)
	setUserCiphertext(t, database, rows.named.ID, "webhook_url", rows.webhook)
	seedLogoutHint(t, database, "re-session", rows.named.ID, rows.hintRow)
	return rows
}

func newReencryptor(store FieldCiphertextStore) *FieldCiphertextReencryptor {
	return NewFieldCiphertextReencryptor(store, []byte(rotatedTo)).WithPreviousSecretKey([]byte(rotatedFrom))
}

func reencryptOutcomeFor(t *testing.T, outcomes []FieldReencryptOutcome, column string) FieldReencryptOutcome {
	t.Helper()
	for _, outcome := range outcomes {
		if outcome.Column == column {
			return outcome
		}
	}
	t.Fatalf("no outcome for %s in %+v", column, outcomes)
	return FieldReencryptOutcome{}
}

func requireReencryptOutcomes(t *testing.T, outcomes []FieldReencryptOutcome, want ...FieldReencryptOutcome) {
	t.Helper()
	if len(outcomes) != len(want) {
		t.Fatalf("outcomes %+v, want %+v", outcomes, want)
	}
	for _, expected := range want {
		if got := reencryptOutcomeFor(t, outcomes, expected.Column); got != expected {
			t.Fatalf("%s: got %+v, want %+v", expected.Column, got, expected)
		}
	}
}

func TestASVS_V11_2_2_ReencryptionMovesEveryColumnToTheCurrentKey(t *testing.T) {
	rows := seedReencryptRows(t, "reencrypt-all")
	database := rows.database
	fixture := loadUpgradeFixture(t)
	current := []byte(rotatedTo)
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := database.Model(&models.User{}).Where("id = ?", rows.named.ID).UpdateColumn("auth_session_version", 7).Error; err != nil {
		t.Fatalf("set the session version: %v", err)
	}
	if err := database.Model(&models.OIDCLogoutState{}).Where("session_id = ?", "re-session").UpdateColumn("updated_at", past).Error; err != nil {
		t.Fatalf("age the logout row: %v", err)
	}

	store := &failingStore{FieldCiphertextStore: db.NewFieldCiphertextRepository(database)}
	outcomes, err := NewFieldCiphertextReencryptor(store, current).WithPreviousSecretKey(fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	requireReencryptOutcomes(t, outcomes,
		FieldReencryptOutcome{Column: models.FieldColumnTOTPSecret, Rewritten: 2, AlreadyCurrent: 1},
		FieldReencryptOutcome{Column: models.FieldColumnWebhookURL, Rewritten: 1},
		FieldReencryptOutcome{Column: models.FieldColumnOIDCLogoutIDTokenHint, Rewritten: 1},
	)
	requireUnderCurrentKey(t, readUserCiphertext(t, database, rows.named.ID, "totp_secret"), current, aadForTOTPSecret(rows.named.ID), "named")
	requireUnderCurrentKey(t, readUserCiphertext(t, database, rows.older.ID, "totp_secret"), current, aadForTOTPSecret(rows.older.ID), "older")
	requireUnderCurrentKey(t, readUserCiphertext(t, database, rows.named.ID, "webhook_url"), current, aadForWebhookURL(rows.named.ID), "https://ntfy.example/re")
	requireUnderCurrentKey(t, readLogoutHint(t, database, "re-session"), current, oidcLogoutIDTokenHintAAD(rows.named.ID), "hint-re")
	if readUserCiphertext(t, database, rows.already.ID, "totp_secret") != rows.alreadyTOTP {
		t.Fatal("a value already under the current key was rewritten")
	}

	var after models.User
	if err := database.First(&after, rows.named.ID).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if after.AuthSessionVersion != 7 {
		t.Fatalf("session version = %d, want it untouched", after.AuthSessionVersion)
	}
	var state models.OIDCLogoutState
	if err := database.Where("session_id = ?", "re-session").First(&state).Error; err != nil {
		t.Fatalf("reload the logout row: %v", err)
	}
	if !state.UpdatedAt.Equal(past) {
		t.Fatalf("updated_at = %s, want it untouched", state.UpdatedAt)
	}

	writes := store.replaced
	outcomes, err = NewFieldCiphertextReencryptor(store, current).WithPreviousSecretKey(fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	requireReencryptOutcomes(t, outcomes,
		FieldReencryptOutcome{Column: models.FieldColumnTOTPSecret, AlreadyCurrent: 3},
		FieldReencryptOutcome{Column: models.FieldColumnWebhookURL, AlreadyCurrent: 1},
		FieldReencryptOutcome{Column: models.FieldColumnOIDCLogoutIDTokenHint, AlreadyCurrent: 1},
	)
	if store.replaced != writes {
		t.Fatalf("a finished run wrote %d more times", store.replaced-writes)
	}
}

func TestASVS_V11_2_2_AnInterruptedReencryptionIsFinishedByRunningAgain(t *testing.T) {
	rows := seedReencryptRows(t, "reencrypt-interrupted")
	fixture := loadUpgradeFixture(t)
	store := &failingStore{FieldCiphertextStore: db.NewFieldCiphertextRepository(rows.database), failOnReplace: 2}
	reencryptor := NewFieldCiphertextReencryptor(store, []byte(rotatedTo)).WithPreviousSecretKey(fixture.key())
	reencryptor.batchSize = 1

	outcomes, err := reencryptor.Run(context.Background())
	if !errors.Is(err, errInterrupted) {
		t.Fatalf("Run = %v, want the interruption", err)
	}
	if got := reencryptOutcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Rewritten != 1 {
		t.Fatalf("rewritten before the interruption = %d, want 1", got.Rewritten)
	}

	store.failOnReplace = 0
	outcomes, err = reencryptor.Run(context.Background())
	if err != nil {
		t.Fatalf("resumed Run: %v", err)
	}
	requireReencryptOutcomes(t, outcomes,
		FieldReencryptOutcome{Column: models.FieldColumnTOTPSecret, Rewritten: 1, AlreadyCurrent: 2},
		FieldReencryptOutcome{Column: models.FieldColumnWebhookURL, Rewritten: 1},
		FieldReencryptOutcome{Column: models.FieldColumnOIDCLogoutIDTokenHint, Rewritten: 1},
	)
	requireUnderCurrentKey(t, readUserCiphertext(t, rows.database, rows.older.ID, "totp_secret"), []byte(rotatedTo), aadForTOTPSecret(rows.older.ID), "older")
}

func TestASVS_V11_2_2_AWriteDuringReencryptionWins(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "reencrypt-raced")
	user := createTwoOwnerUser(t, database, "re-raced@example.com", nil)
	setUserCiphertext(t, database, user.ID, "totp_secret", sealUnder(t, []byte(rotatedFrom), "read", aadForTOTPSecret(user.ID)))
	newer := sealUnder(t, []byte(rotatedTo), "written meanwhile", aadForTOTPSecret(user.ID))
	store := &failingStore{FieldCiphertextStore: db.NewFieldCiphertextRepository(database)}
	store.beforeReplace = func(string, models.FieldCiphertextRow) { setUserCiphertext(t, database, user.ID, "totp_secret", newer) }

	outcomes, err := newReencryptor(store).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := reencryptOutcomeFor(t, outcomes, models.FieldColumnTOTPSecret)
	if got.Raced != 1 || got.Rewritten != 0 || got.Pending() != 1 {
		t.Fatalf("outcome %+v, want one raced row", got)
	}
	if readUserCiphertext(t, database, user.ID, "totp_secret") != newer {
		t.Fatal("the run put a stale value over a concurrent write")
	}
}

func TestASVS_V11_2_2_ARowNeitherKeyOpensIsLeftAsItIs(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "reencrypt-unopened")
	fixture := loadUpgradeFixture(t)
	unknown := createTwoOwnerUser(t, database, "re-unknown@example.com", nil)
	moved := createTwoOwnerUser(t, database, "re-moved@example.com", nil)
	unbound := createTwoOwnerUser(t, database, "re-unbound@example.com", nil)
	values := map[uint]string{
		unknown.ID: sealUnder(t, []byte(neverSet), "unknown key", aadForTOTPSecret(unknown.ID)),
		moved.ID:   sealUnder(t, []byte(rotatedFrom), "moved", aadForTOTPSecret(unknown.ID)),
		// The unbound format is the boot pass's to open, never this run's.
		unbound.ID: fixture.legacyCiphertext(t, models.FieldColumnTOTPSecret),
	}
	for id, value := range values {
		setUserCiphertext(t, database, id, "totp_secret", value)
	}

	outcomes, err := NewFieldCiphertextReencryptor(db.NewFieldCiphertextRepository(database), []byte(rotatedTo)).
		WithPreviousSecretKey(fixture.key()).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := reencryptOutcomeFor(t, outcomes, models.FieldColumnTOTPSecret)
	if got.Unopened != 3 || got.Rewritten != 0 || got.Pending() != 3 {
		t.Fatalf("outcome %+v, want three rows left unopened", got)
	}
	for id, value := range values {
		if readUserCiphertext(t, database, id, "totp_secret") != value {
			t.Fatalf("the row of user %d was changed", id)
		}
	}
}

// Without a previous key a run still gives the key id to a value that has none.
func TestASVS_V11_2_2_ReencryptionAddsKeyIDsWithoutAPreviousKey(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "reencrypt-ids")
	user := createTwoOwnerUser(t, database, "re-ids@example.com", nil)
	named := sealUnder(t, []byte(rotatedTo), rotationSeed, aadForTOTPSecret(user.ID))
	setUserCiphertext(t, database, user.ID, "totp_secret", named[strings.LastIndex(named, ".")+1:])

	outcomes, err := NewFieldCiphertextReencryptor(db.NewFieldCiphertextRepository(database), []byte(rotatedTo)).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := reencryptOutcomeFor(t, outcomes, models.FieldColumnTOTPSecret); got.Rewritten != 1 || got.Pending() != 0 {
		t.Fatalf("outcome %+v, want the value rewritten", got)
	}
	requireUnderCurrentKey(t, readUserCiphertext(t, database, user.ID, "totp_secret"), []byte(rotatedTo), aadForTOTPSecret(user.ID), rotationSeed)
}

// ownerlessStore returns one row that names no owner but opens under the
// binding of owner 0.
type ownerlessStore struct {
	FieldCiphertextStore
	value string
}

func (store *ownerlessStore) ListFieldCiphertexts(_ context.Context, column string, afterKey string, _ int) ([]models.FieldCiphertextRow, error) {
	if column != models.FieldColumnOIDCLogoutIDTokenHint || afterKey != "" {
		return nil, nil
	}
	return []models.FieldCiphertextRow{{RowKey: "ownerless", Value: store.value}}, nil
}

func TestFieldCiphertextReencryptorRefusesWhatItCannotRun(t *testing.T) {
	ctx := context.Background()
	if _, err := (*FieldCiphertextReencryptor)(nil).Run(ctx); err == nil {
		t.Fatal("a nil reencryptor must refuse to run")
	}
	if _, err := NewFieldCiphertextReencryptor(nil, []byte(rotatedTo)).Run(ctx); err == nil {
		t.Fatal("a missing store must refuse to run")
	}
	if _, err := NewFieldCiphertextReencryptor(&contextBlindStore{}, nil).Run(ctx); err == nil {
		t.Fatal("an empty key must refuse to run")
	}
	if outcomes, err := newReencryptor(&failingRowListStore{}).Run(ctx); err == nil || len(outcomes) != 1 {
		t.Fatalf("a listing failure = %+v, %v; want the first column and an error", outcomes, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	database := newTwoOwnerIntegrationDatabase(t, "reencrypt-cancelled")
	user := createTwoOwnerUser(t, database, "re-cancel@example.com", nil)
	value := sealUnder(t, []byte(rotatedFrom), "kept", aadForTOTPSecret(user.ID))
	setUserCiphertext(t, database, user.ID, "totp_secret", value)
	rows := []models.FieldCiphertextRow{{RowKey: fmt.Sprint(user.ID), OwnerID: user.ID, Value: value}}
	if _, err := newReencryptor(&oneRowStore{rows: rows}).Run(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled run = %v, want context.Canceled", err)
	}

	store := &ownerlessStore{value: sealUnder(t, []byte(rotatedFrom), "nobody", oidcLogoutIDTokenHintAAD(0))}
	outcomes, err := newReencryptor(store).Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := reencryptOutcomeFor(t, outcomes, models.FieldColumnOIDCLogoutIDTokenHint); got.Unopened != 1 || got.Rewritten != 0 {
		t.Fatalf("outcome %+v, want the ownerless row left unopened", got)
	}
}

// oneRowStore lists rows without looking at the context and accepts no write.
type oneRowStore struct {
	FieldCiphertextStore
	rows []models.FieldCiphertextRow
}

func (store *oneRowStore) ListFieldCiphertexts(context.Context, string, string, int) ([]models.FieldCiphertextRow, error) {
	return store.rows, nil
}

// sealedAccount is one owner whose three fields the services themselves sealed
// under rotatedFrom.
type sealedAccount struct {
	database     *gorm.DB
	repositories *db.Repositories
	userID       uint
	totpStored   string
	urlStored    string
}

const (
	sealedSession  = "rotation-session"
	sealedURL      = "https://ntfy.example/rotation"
	sealedIDHint   = "provider-hint-value"
	sealedEndpoint = "https://id.example.test/logout"
)

func sealAccountUnderTheOldKey(t *testing.T, name string) sealedAccount {
	t.Helper()
	ctx := context.Background()
	database := newTwoOwnerIntegrationDatabase(t, name)
	user := createTwoOwnerUser(t, database, "rotation@example.com", nil)
	account := sealedAccount{database: database, repositories: db.NewRepositories(database), userID: user.ID}
	key := []byte(rotatedFrom)

	enrollment := TOTPEnrollmentStep{step: time.Now().Add(-time.Hour).Unix() / totpStepSeconds}
	if err := NewTOTPService(account.repositories.Users, key, NewAttemptLimiter()).EnableTOTP(ctx, user.ID, user.AuthSessionVersion, rotationSeed, enrollment); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	if err := NewWebhookSettingsService(account.repositories.Users, key).SaveWebhookSettings(ctx, user.ID, WebhookSettingsUpdate{Enabled: true, URL: sealedURL}); err != nil {
		t.Fatalf("SaveWebhookSettings: %v", err)
	}
	if err := NewOIDCLogoutStateService(account.repositories.OIDCLogout, key).Save(ctx, sealedSession, OIDCLogoutState{
		UserID: user.ID, EndSessionEndpoint: sealedEndpoint, IDTokenHint: sealedIDHint,
	}, time.Now()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	account.totpStored = readUserCiphertext(t, database, user.ID, "totp_secret")
	account.urlStored = readUserCiphertext(t, database, user.ID, "webhook_url")
	return account
}

// requireReadable reads all three fields through services built with these keys.
func (account sealedAccount) requireReadable(t *testing.T, current string, previous []byte) {
	t.Helper()
	ctx := context.Background()
	totpService := NewTOTPService(account.repositories.Users, []byte(current), NewAttemptLimiter())
	totpService.SetPreviousSecretKey(previous)
	webhooks := NewWebhookSettingsService(account.repositories.Users, []byte(current)).WithPreviousSecretKey(previous)
	logout := NewOIDCLogoutStateService(account.repositories.OIDCLogout, []byte(current)).WithPreviousSecretKey(previous)

	stored := readUserCiphertext(t, account.database, account.userID, "totp_secret")
	if !totpService.Verifiable(models.User{ID: account.userID, TOTPEnabled: true, TOTPSecret: stored}) {
		t.Fatal("the two-factor secret does not open")
	}
	code, err := totp.GenerateCode(rotationSeed, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	if ok, err := totpService.ValidateCode(ctx, account.userID, stored, code); err != nil || !ok {
		t.Fatalf("ValidateCode = %t, %v", ok, err)
	}
	url, err := webhooks.DecryptWebhookURL(account.userID, readUserCiphertext(t, account.database, account.userID, "webhook_url"))
	if err != nil || url != sealedURL {
		t.Fatalf("webhook address = %q, %v", url, err)
	}
	state, found, err := logout.Load(ctx, sealedSession, account.userID, time.Now())
	if err != nil || !found || state.IDTokenHint != sealedIDHint {
		t.Fatalf("logout state found=%t, %v", found, err)
	}
}

func TestASVS_V11_2_2_AKeyRotationKeepsStoredFieldsReadable(t *testing.T) {
	account := sealAccountUnderTheOldKey(t, "rotation-end-to-end")
	account.requireReadable(t, rotatedTo, []byte(rotatedFrom))

	outcomes, err := newReencryptor(account.repositories.FieldCiphertexts).Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, outcome := range outcomes {
		if outcome.Rewritten != 1 || outcome.Pending() != 0 {
			t.Fatalf("outcome %+v, want the one row rewritten", outcome)
		}
	}
	// The replay floor belongs to the step, not to the key: clear it so the
	// same current code can be presented again.
	if err := account.database.Model(&models.User{}).Where("id = ?", account.userID).UpdateColumn("totp_last_used_step", 0).Error; err != nil {
		t.Fatalf("clear the step: %v", err)
	}
	account.requireReadable(t, rotatedTo, nil)
}

// With the old key gone and nothing re-encrypted the three fields fail as they
// did before there was a previous key.
func TestASVS_V11_2_2_WithoutThePreviousKeyOldFieldsDoNotOpen(t *testing.T) {
	ctx := context.Background()
	account := sealAccountUnderTheOldKey(t, "rotation-old-key-gone")
	current := []byte(rotatedTo)

	totpService := NewTOTPService(account.repositories.Users, current, NewAttemptLimiter())
	if totpService.Verifiable(models.User{ID: account.userID, TOTPEnabled: true, TOTPSecret: account.totpStored}) {
		t.Fatal("the two-factor secret opened")
	}
	code, err := totp.GenerateCode(rotationSeed, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	if ok, err := totpService.ValidateCode(ctx, account.userID, account.totpStored, code); ok || err == nil {
		t.Fatalf("ValidateCode = %t, %v; want a refusal", ok, err)
	}
	if url, err := NewWebhookSettingsService(account.repositories.Users, current).DecryptWebhookURL(account.userID, account.urlStored); !errors.Is(err, security.ErrFieldKeyUnknown) || url != "" {
		t.Fatalf("webhook address = %q, %v", url, err)
	}
	_, found, err := NewOIDCLogoutStateService(account.repositories.OIDCLogout, current).Load(ctx, sealedSession, account.userID, time.Now())
	if err != nil || found {
		t.Fatalf("logout state found=%t, %v; want it dropped", found, err)
	}
}
