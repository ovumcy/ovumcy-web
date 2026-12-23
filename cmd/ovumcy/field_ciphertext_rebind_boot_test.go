package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestMustRebindFieldCiphertextsConvertsAV250DatabaseOnStart drives the real
// boot wrapper over a migrated database holding a TOTP secret written by the
// v2.5.0 encryption code (the services testdata fixture): the secret is bound
// to its owner afterwards, the startup line carries counts only, and a second
// start prints nothing. Not parallel: it captures the process-wide log output.
func TestMustRebindFieldCiphertextsConvertsAV250DatabaseOnStart(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "services", "testdata", "field_ciphertext_v2_5_0.json"))
	if err != nil {
		t.Fatalf("read the v2.5.0 fixture: %v", err)
	}
	var fixture struct {
		SecretKey string `json:"secret_key"`
		Entries   []struct {
			Column     string `json:"column"`
			Format     string `json:"format"`
			Plaintext  string `json:"plaintext"`
			Ciphertext string `json:"ciphertext"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse the fixture: %v", err)
	}
	var legacy, plaintext string
	for _, entry := range fixture.Entries {
		if entry.Column == models.FieldColumnTOTPSecret && entry.Format == "legacy" {
			legacy, plaintext = entry.Ciphertext, entry.Plaintext
			break
		}
	}
	if legacy == "" {
		t.Fatal("the fixture holds no legacy TOTP secret")
	}

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "field-rebind-boot.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories := db.NewRepositories(database)
	owner := models.User{Email: "rebind-boot@example.com", PasswordHash: "hash", RecoveryCodeHash: "recovery", Role: models.RoleOwner, LocalAuthEnabled: true, OnboardingCompleted: true, CycleLength: 28, PeriodLength: 5}
	if err := repositories.Users.Create(context.Background(), &owner); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if err := database.Model(&models.User{}).Where("id = ?", owner.ID).Update("totp_secret", legacy).Error; err != nil {
		t.Fatalf("seed legacy secret: %v", err)
	}

	var output bytes.Buffer
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	key := []byte(fixture.SecretKey)
	mustRebindFieldCiphertexts(repositories, key)

	stored, err := repositories.Users.FindByID(context.Background(), owner.ID)
	if err != nil {
		t.Fatalf("reload owner: %v", err)
	}
	opened, err := security.DecryptField(stored.TOTPSecret, key, []byte("ovumcy.field.totp_secret:"+strconv.FormatUint(uint64(owner.ID), 10)))
	if err != nil || opened != plaintext {
		t.Fatalf("the stored secret is not bound to its owner after the start (err=%v)", err)
	}
	line := output.String()
	if !strings.Contains(line, "users.totp_secret: 1 row(s) rebound") {
		t.Fatalf("the start must say what it converted, got %q", line)
	}
	for _, secret := range []string{fixture.SecretKey, legacy, stored.TOTPSecret, plaintext} {
		if strings.Contains(line, secret) {
			t.Fatal("the startup line carries key material, ciphertext or plaintext")
		}
	}

	output.Reset()
	mustRebindFieldCiphertexts(repositories, key)
	if output.Len() != 0 {
		t.Fatalf("a second start with nothing to convert must stay silent, got %q", output.String())
	}

	// The same row, sealed by the key now given as the previous one: left, and
	// said.
	if err := database.Model(&models.User{}).Where("id = ?", owner.ID).Update("totp_secret", legacy).Error; err != nil {
		t.Fatalf("seed legacy secret: %v", err)
	}
	mustRebindFieldCiphertexts(repositories, []byte(strongTestKey), key)
	stored, err = repositories.Users.FindByID(context.Background(), owner.ID)
	if err != nil || stored.TOTPSecret != legacy {
		t.Fatalf("a start rewrote a value only the previous key opens (err=%v)", err)
	}
	for _, want := range []string{"1 row(s) in the oldest format, sealed with the previous key, wait for `ovumcy reencrypt-fields`", "1 stored field(s) still need it"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("the start lacks %q: %q", want, output.String())
		}
	}
}

// Every start records the form and key it reads, over what an earlier one
// recorded.
func TestASVS_V11_2_2_AStartRecordsTheFieldFormatItReads(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "field-format.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories := db.NewRepositories(database)
	for _, key := range []string{leftBehind, strongTestKey} {
		mustRecordFieldFormat(repositories, []byte(key))
		want, err := security.FieldFormatMarker([]byte(key))
		if err != nil {
			t.Fatalf("marker: %v", err)
		}
		got, found, err := repositories.AppState.Get(context.Background(), models.AppStateKeyFieldCiphertextFormat)
		if err != nil || !found || got != want {
			t.Fatalf("recorded %q (found=%t, err=%v), want %q", got, found, err, want)
		}
	}
}

// TestFieldCiphertextRebindStartupMessages pins the operator-facing lines:
// silent for columns that were already bound, counts only otherwise, and the
// unreadable case names the recovery pointer, never a key or a row.
func TestFieldCiphertextRebindStartupMessages(t *testing.T) {
	if got := fieldCiphertextRebindStartupMessages([]services.FieldRebindOutcome{{Column: models.FieldColumnWebhookURL, AlreadyBound: 4}}); len(got) != 0 {
		t.Fatalf("an all-bound column must stay silent, got %v", got)
	}
	got := fieldCiphertextRebindStartupMessages([]services.FieldRebindOutcome{
		{Column: models.FieldColumnOIDCLogoutIDTokenHint, Rewritten: 0, AlreadyBound: 3},
		{Column: models.FieldColumnTOTPSecret, Rewritten: 1, Unreadable: 2, Raced: 1, Refused: 1, Transplanted: 3, Duplicated: 2},
		{Column: models.FieldColumnWebhookURL, Raced: 1, Refused: 2, Transplanted: 1},
	})
	if len(got) != 2 {
		t.Fatalf("want one line per changed or pending column, got %v", got)
	}
	for _, want := range []string{"users.totp_secret", "1 row(s) rebound", "9 row(s) NOT converted", "2 unreadable", "1 changed during the pass", "1 not a value this column holds", "3 bound to another account or column (possible transplant)", "2 legacy value(s) shared by several accounts", "Upgrade notes"} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("the TOTP line is missing %q: %q", want, got[0])
		}
	}
	// The webhook column never opens the unbound format: its line names
	// another SECRET_KEY as a cause and prints no unreadable count.
	for _, want := range []string{"users.webhook_url", "4 row(s) NOT converted", "1 changed during the pass", "2 not bound to this column and account: moved here, damaged, or sealed with another SECRET_KEY", "1 bound to another account or column (possible transplant)"} {
		if !strings.Contains(got[1], want) {
			t.Fatalf("the webhook line is missing %q: %q", want, got[1])
		}
	}
	if strings.Contains(got[1], "unreadable") {
		t.Fatalf("a column with no legacy opener must not print an unreadable count: %q", got[1])
	}
	if strings.Contains(got[0], "probe budget") {
		t.Fatalf("a search that finished must not print the exhausted note: %q", got[0])
	}
	exhausted := fieldCiphertextRebindStartupMessages([]services.FieldRebindOutcome{{Column: models.FieldColumnTOTPSecret, Unreadable: 5, ProbesExhausted: 4}})
	if len(exhausted) != 1 || !strings.Contains(exhausted[0], "4 unclassified row(s) were not fully searched") || !strings.Contains(exhausted[0], "probe budget spent") {
		t.Fatalf("an exhausted search must be named on the summary line: %v", exhausted)
	}
}
