package cli

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/crypto/bcrypt"
)

// testWebhookSecretKey is a syntactically valid SECRET_KEY (>= 32 chars) used to
// encrypt/decrypt the webhook URL in the CLI tests. It is a fake key for a fake
// endpoint; no real token is ever involved.
const testWebhookSecretKey = "0123456789abcdef0123456789abcdef"

// testWebhookURLWithToken is a fake ntfy-style endpoint whose PATH embeds a
// token-shaped secret. The headline security assertion is that this substring
// NEVER appears in any command output — only the host may be printed.
const testWebhookURLWithToken = "https://ntfy.example/topic-abc?token=tk_SECRETVALUE123"

// testWebhookTokenSubstring is the secret fragment that must never leak.
const testWebhookTokenSubstring = "tk_SECRETVALUE123"

func createCLIWebhookDatabase(t *testing.T) string {
	t.Helper()

	databasePath := filepath.Join(t.TempDir(), "cli-webhook-test.db")
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return databasePath
}

func createCLIWebhookOwner(t *testing.T, databasePath string, email string) models.User {
	t.Helper()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	passwordHash, err := bcrypt.GenerateFromPassword([]byte("StrongPass1"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}

	user := models.User{
		Email:                  strings.ToLower(strings.TrimSpace(email)),
		PasswordHash:           string(passwordHash),
		Role:                   models.RoleOwner,
		CycleLength:            models.DefaultCycleLength,
		PeriodLength:           models.DefaultPeriodLength,
		AutoPeriodFill:         true,
		WebhookNotifyPeriod:    true,
		WebhookNotifyOvulation: true,
		ReminderLeadDays:       models.DefaultReminderLeadDays,
		CreatedAt:              time.Now().UTC(),
	}
	if err := database.Create(&user).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}
	return user
}

// loadWebhookRow reads the raw persisted webhook columns for the owner so tests
// can assert ciphertext-at-rest (never plaintext) and the toggle/lead values.
func loadWebhookRow(t *testing.T, databasePath string, userID uint) models.User {
	t.Helper()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	var user models.User
	if err := database.First(&user, userID).Error; err != nil {
		t.Fatalf("load webhook row: %v", err)
	}
	return user
}

// webhookTestFences holds one armed fence per test database, because `webhook
// set` now confirms the restore fence before it writes (WEB-414). Arming a
// second fresh file over the same database would read as a restore.
var webhookTestFences sync.Map

func webhookTestFence(t *testing.T, databasePath string) string {
	t.Helper()
	if fencePath, ok := webhookTestFences.Load(databasePath); ok {
		return fencePath.(string)
	}
	fencePath := armOperatorFence(t, databasePath)
	webhookTestFences.Store(databasePath, fencePath)
	return fencePath
}

func sqliteConfig(databasePath string) db.Config {
	return db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
}

// TestRunWebhookCommandSetPersistsSettingsAndEncryptsURL is the core happy path:
// `webhook set` with the URL piped over stdin persists the toggles and lead days,
// stores the URL as CIPHERTEXT (never plaintext, never the token), and the stored
// ciphertext round-trips through DecryptWebhookURL back to the exact plaintext.
func TestRunWebhookCommandSetPersistsSettingsAndEncryptsURL(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--notify-period=false", "--reminder-lead-days=5", "--url-stdin"},
		strings.NewReader(testWebhookURLWithToken+"\n"),
		&output,
	)
	if err != nil {
		t.Fatalf("runWebhookCommand(set) returned error: %v", err)
	}

	rendered := output.String()
	if !strings.Contains(rendered, "webhook configured for owner@example.com") {
		t.Fatalf("expected success confirmation, got %q", rendered)
	}
	// Host-only in the confirmation; NEVER the token/scheme/path.
	if !strings.Contains(rendered, "ntfy.example") {
		t.Fatalf("expected host in confirmation, got %q", rendered)
	}
	assertNoSecretLeak(t, rendered)

	row := loadWebhookRow(t, databasePath, owner.ID)
	if !row.WebhookEnabled {
		t.Fatalf("expected webhook enabled persisted, got %+v", row)
	}
	if row.WebhookNotifyPeriod {
		t.Fatalf("expected notify-period=false persisted, got %+v", row)
	}
	if !row.WebhookNotifyOvulation {
		t.Fatalf("expected notify-ovulation to remain true (unspecified), got %+v", row)
	}
	if row.ReminderLeadDays != 5 {
		t.Fatalf("expected reminder_lead_days=5, got %d", row.ReminderLeadDays)
	}
	// The stored URL must be ciphertext: not the plaintext, not the token.
	if row.WebhookURL == "" {
		t.Fatal("expected an encrypted webhook_url to be stored")
	}
	if strings.Contains(row.WebhookURL, testWebhookTokenSubstring) || strings.Contains(row.WebhookURL, "ntfy.example") {
		t.Fatalf("stored webhook_url is not ciphertext (leaks plaintext): %q", row.WebhookURL)
	}
	// Round-trip: the ciphertext decrypts back to the exact plaintext endpoint.
	svc := services.NewWebhookSettingsService(nil, []byte(testWebhookSecretKey))
	plaintext, err := svc.DecryptWebhookURL(owner.ID, row.WebhookURL)
	if err != nil {
		t.Fatalf("DecryptWebhookURL: %v", err)
	}
	if plaintext != testWebhookURLWithToken {
		t.Fatalf("round-trip mismatch: got %q want %q", plaintext, testWebhookURLWithToken)
	}
}

// TestRunWebhookCommandShowPrintsHostOnlyNeverToken is the headline security
// assertion: `webhook show` prints the configured status and the destination
// HOST, and NEVER the full URL, path, query, or token.
func TestRunWebhookCommandShowPrintsHostOnlyNeverToken(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	// Arm the webhook first (piped URL).
	var armOut bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-stdin"},
		strings.NewReader(testWebhookURLWithToken+"\n"),
		&armOut,
	); err != nil {
		t.Fatalf("arm webhook: %v", err)
	}
	_ = owner

	var output bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"show", "owner@example.com"},
		strings.NewReader(""),
		&output,
	); err != nil {
		t.Fatalf("runWebhookCommand(show) returned error: %v", err)
	}

	rendered := output.String()
	if !strings.Contains(rendered, "webhook status for owner@example.com") {
		t.Fatalf("expected status header, got %q", rendered)
	}
	if !strings.Contains(rendered, "configured (host ntfy.example)") {
		t.Fatalf("expected host-only endpoint status, got %q", rendered)
	}
	if !strings.Contains(rendered, "enabled:") {
		t.Fatalf("expected enabled line, got %q", rendered)
	}
	// Headline: the token/path/query/scheme must be absent from show output.
	assertNoSecretLeak(t, rendered)
}

// TestRunWebhookCommandShowNotConfigured proves the status line for an owner with
// no endpoint reads "not configured" and leaks nothing.
func TestRunWebhookCommandShowNotConfigured(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	createCLIWebhookOwner(t, databasePath, "owner@example.com")

	var output bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"show", "owner@example.com"},
		strings.NewReader(""),
		&output,
	); err != nil {
		t.Fatalf("runWebhookCommand(show) returned error: %v", err)
	}
	if !strings.Contains(output.String(), "not configured") {
		t.Fatalf("expected 'not configured', got %q", output.String())
	}
}

// TestRunWebhookCommandShowReportsAnUnreadableEndpoint proves the third status
// this line can print. An endpoint sealed under key material this instance no
// longer holds is neither "not configured" nor "configured (host …)": both of
// those are claims about a value the process cannot read. It used to be
// unreachable here because the resolve path aborted the whole command, which
// hid the one row an operator has to act on and blocked the clear that would fix
// it. Nothing about the stored value may appear in the line.
func TestRunWebhookCommandShowReportsAnUnreadableEndpoint(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "unreadable@example.com")
	sealUnreadableWebhookEndpoint(t, databasePath, owner.ID, "https://ntfy.example.com/secret-topic?token=abc123")

	var output bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"show", "unreadable@example.com"},
		strings.NewReader(""),
		&output,
	); err != nil {
		t.Fatalf("runWebhookCommand(show) returned error: %v", err)
	}

	rendered := output.String()
	if !strings.Contains(rendered, "unreadable by this instance") {
		t.Fatalf("expected the unreadable status, got %q", rendered)
	}
	if strings.Contains(rendered, "not configured") {
		t.Fatal("an endpoint this instance cannot read must not be reported as absent")
	}
	if strings.Contains(rendered, "ntfy.example.com") {
		t.Fatal("no host may be named for a value the instance never opened")
	}
	assertNoSecretLeak(t, rendered)
}

// sealUnreadableWebhookEndpoint stores a ciphertext bound to a DIFFERENT owner
// id, which is what a rotated SECRET_KEY leaves behind from this instance's
// point of view: a value that is present and will not open.
func sealUnreadableWebhookEndpoint(t *testing.T, databasePath string, userID uint, plaintextURL string) {
	t.Helper()

	ciphertext, err := security.EncryptField(plaintextURL, []byte(testWebhookSecretKey), []byte(fmt.Sprintf("ovumcy.field.webhook_url:%d", userID+1)))
	if err != nil {
		t.Fatalf("seal the unreadable endpoint: %v", err)
	}

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	if err := database.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
		"webhook_url":     ciphertext,
		"webhook_enabled": true,
	}).Error; err != nil {
		t.Fatalf("store the unreadable endpoint: %v", err)
	}
}

// TestRunWebhookCommandSetRejectsInvalidScheme proves a non-http(s) URL is
// rejected by the reused service validator and NOTHING is persisted.
func TestRunWebhookCommandSetRejectsInvalidScheme(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-stdin"},
		strings.NewReader("ftp://evil.example/hook\n"),
		&output,
	)
	if err == nil || !strings.Contains(err.Error(), "webhook url invalid") {
		t.Fatalf("expected invalid-url error, got %v", err)
	}

	row := loadWebhookRow(t, databasePath, owner.ID)
	if row.WebhookEnabled || row.WebhookURL != "" {
		t.Fatalf("expected nothing persisted on invalid URL, got %+v", row)
	}
}

// TestRunWebhookCommandUnknownEmail proves an unmatched owner returns an error
// (and never a panic).
func TestRunWebhookCommandUnknownEmail(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)

	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"show", "ghost@example.com"},
		strings.NewReader(""),
		&output,
	)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

// TestRunWebhookCommandDryRunWritesNothing proves --dry-run validates and prints
// the would-be change but persists nothing.
func TestRunWebhookCommandDryRunWritesNothing(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--reminder-lead-days=9", "--url-stdin", "--dry-run"},
		strings.NewReader(testWebhookURLWithToken+"\n"),
		&output,
	)
	if err != nil {
		t.Fatalf("runWebhookCommand(set --dry-run) returned error: %v", err)
	}

	rendered := output.String()
	if !strings.Contains(rendered, "[dry-run] no changes written") {
		t.Fatalf("expected dry-run notice, got %q", rendered)
	}
	// The dry-run preview must still be host-only.
	if !strings.Contains(rendered, "ntfy.example") {
		t.Fatalf("expected host in dry-run preview, got %q", rendered)
	}
	assertNoSecretLeak(t, rendered)

	row := loadWebhookRow(t, databasePath, owner.ID)
	if row.WebhookEnabled || row.WebhookURL != "" || row.ReminderLeadDays != models.DefaultReminderLeadDays {
		t.Fatalf("dry-run must not persist anything, got %+v", row)
	}
}

// TestRunWebhookCommandLeadDaysClampedAboveMax proves an out-of-range lead-days
// value is CLAMPED (not rejected) by the reused service.
func TestRunWebhookCommandLeadDaysClampedAboveMax(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--reminder-lead-days=99"},
		strings.NewReader(""),
		&output,
	)
	if err != nil {
		t.Fatalf("runWebhookCommand(set lead-days) returned error: %v", err)
	}

	row := loadWebhookRow(t, databasePath, owner.ID)
	if row.ReminderLeadDays != services.MaxReminderLeadDays {
		t.Fatalf("expected lead days clamped to %d, got %d", services.MaxReminderLeadDays, row.ReminderLeadDays)
	}
}

// TestRunWebhookCommandClearURLDisablesEndpoint proves --clear-url removes the
// stored ciphertext.
func TestRunWebhookCommandClearURLDisablesEndpoint(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	// Arm, then clear.
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-stdin"},
		strings.NewReader(testWebhookURLWithToken+"\n"),
		&bytes.Buffer{},
	); err != nil {
		t.Fatalf("arm webhook: %v", err)
	}

	var output bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=false", "--clear-url"},
		strings.NewReader(""),
		&output,
	); err != nil {
		t.Fatalf("runWebhookCommand(clear) returned error: %v", err)
	}

	row := loadWebhookRow(t, databasePath, owner.ID)
	if row.WebhookURL != "" {
		t.Fatalf("expected endpoint cleared, got %q", row.WebhookURL)
	}
	if row.WebhookEnabled {
		t.Fatalf("expected webhook disabled after clear, got enabled")
	}
}

// TestRunWebhookCommandURLFromEnv proves the endpoint can be supplied via the
// OVUMCY_WEBHOOK_URL env var named by --url-env (never argv) and is stored as
// ciphertext.
func TestRunWebhookCommandURLFromEnv(t *testing.T) {
	// Not parallel: mutates process env.
	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	t.Setenv(webhookURLEnv, testWebhookURLWithToken)

	var output bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-env"},
		strings.NewReader(""),
		&output,
	); err != nil {
		t.Fatalf("runWebhookCommand(set env url) returned error: %v", err)
	}
	assertNoSecretLeak(t, output.String())

	row := loadWebhookRow(t, databasePath, owner.ID)
	svc := services.NewWebhookSettingsService(nil, []byte(testWebhookSecretKey))
	plaintext, err := svc.DecryptWebhookURL(owner.ID, row.WebhookURL)
	if err != nil {
		t.Fatalf("DecryptWebhookURL: %v", err)
	}
	if plaintext != testWebhookURLWithToken {
		t.Fatalf("env URL round-trip mismatch: got %q", plaintext)
	}
}

// testWebhookURLFromStdin is a second fake endpoint, distinct from the env-var
// fixture, so a test can tell which of the two sources a save actually used.
const testWebhookURLFromStdin = "https://gotify.example/message?token=tk_STDINVALUE456"

// TestRunWebhookCommandAmbientEnvIsIgnoredWithoutURLEnv is the L8 guard: an
// exported OVUMCY_WEBHOOK_URL (an operator profile, a prior invocation, a
// compose env_file inherited by `docker compose run`) must not re-point an
// owner's reminders on a flag-only edit. The variable is read only when
// --url-env names it as the source.
func TestRunWebhookCommandAmbientEnvIsIgnoredWithoutURLEnv(t *testing.T) {
	// Not parallel: mutates process env.
	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	t.Setenv(webhookURLEnv, "")
	var armed bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-stdin"},
		strings.NewReader(testWebhookURLFromStdin+"\n"),
		&armed,
	); err != nil {
		t.Fatalf("runWebhookCommand(arm via stdin) returned error: %v", err)
	}

	t.Setenv(webhookURLEnv, testWebhookURLWithToken)
	var edited bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--notify-ovulation=true"},
		strings.NewReader(""),
		&edited,
	); err != nil {
		t.Fatalf("runWebhookCommand(flag-only edit) returned error: %v", err)
	}

	row := loadWebhookRow(t, databasePath, owner.ID)
	svc := services.NewWebhookSettingsService(nil, []byte(testWebhookSecretKey))
	plaintext, err := svc.DecryptWebhookURL(owner.ID, row.WebhookURL)
	if err != nil {
		t.Fatalf("DecryptWebhookURL: %v", err)
	}
	if plaintext != testWebhookURLFromStdin {
		t.Fatal("a flag-only edit re-pointed the endpoint at an ambient environment variable")
	}
}

// TestRunWebhookCommandURLEnvRefusesAnEmptyVariable keeps --url-env from
// meaning "clear" or "keep" when the variable it names is unset.
func TestRunWebhookCommandURLEnvRefusesAnEmptyVariable(t *testing.T) {
	// Not parallel: mutates process env.
	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	t.Setenv(webhookURLEnv, "  ")
	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-env"},
		strings.NewReader(""),
		&output,
	)
	if err == nil || !strings.Contains(err.Error(), webhookURLEnv) {
		t.Fatalf("expected --url-env with an empty %s refused naming it, got %v", webhookURLEnv, err)
	}
	if row := loadWebhookRow(t, databasePath, owner.ID); row.WebhookURL != "" || row.WebhookEnabled {
		t.Fatal("a refused --url-env wrote settings")
	}
}

// TestRunWebhookCommandEnvAndStdinRejected: naming two URL sources is refused
// before the database is opened, so neither URL is persisted.
func TestRunWebhookCommandEnvAndStdinRejected(t *testing.T) {
	// Not parallel: mutates process env.
	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	t.Setenv(webhookURLEnv, testWebhookURLWithToken)

	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-env", "--url-stdin"},
		strings.NewReader(testWebhookURLFromStdin+"\n"),
		&output,
	)
	if err == nil {
		t.Fatal("naming both --url-env and --url-stdin must be refused")
	}
	// The refusal names both sources so the operator knows what to remove.
	for _, want := range []string{"--url-env", "--url-stdin"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("ambiguity error should name %q, got %q", want, err.Error())
		}
	}
	// Neither endpoint may be echoed back, by the error or the output.
	assertNoSecretLeak(t, err.Error())
	assertNoSecretLeak(t, output.String())

	// Nothing was written: no endpoint stored, delivery still off.
	row := loadWebhookRow(t, databasePath, owner.ID)
	if row.WebhookURL != "" {
		t.Fatalf("an ambiguous invocation must persist no endpoint, got %q", row.WebhookURL)
	}
	if row.WebhookEnabled {
		t.Fatal("an ambiguous invocation must not enable delivery")
	}
}

// TestRunWebhookCommandStdinAloneStillReadsStdin is the counterpart to the guard
// above: with no OVUMCY_WEBHOOK_URL in the environment, --url-stdin still reads
// the piped endpoint and stores exactly it. It pins that the ambiguity check did
// not turn into an unconditional refusal of --url-stdin.
func TestRunWebhookCommandStdinAloneStillReadsStdin(t *testing.T) {
	// Not parallel: mutates process env (clearing it for this test).
	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	t.Setenv(webhookURLEnv, "")

	var output bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-stdin"},
		strings.NewReader(testWebhookURLFromStdin+"\n"),
		&output,
	); err != nil {
		t.Fatalf("runWebhookCommand(set stdin url) returned error: %v", err)
	}
	assertNoSecretLeak(t, output.String())

	row := loadWebhookRow(t, databasePath, owner.ID)
	svc := services.NewWebhookSettingsService(nil, []byte(testWebhookSecretKey))
	plaintext, err := svc.DecryptWebhookURL(owner.ID, row.WebhookURL)
	if err != nil {
		t.Fatalf("DecryptWebhookURL: %v", err)
	}
	if plaintext != testWebhookURLFromStdin {
		t.Fatalf("stdin URL round-trip mismatch: got %q", plaintext)
	}
}

// TestRunWebhookCommandClearURLDisarmsInOneStep: --clear-url on an armed owner
// is a revocation and must not need a separate --enabled=false first, nor be
// blocked by an exported OVUMCY_WEBHOOK_URL.
func TestRunWebhookCommandClearURLDisarmsInOneStep(t *testing.T) {
	// Not parallel: mutates process env.
	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	t.Setenv(webhookURLEnv, testWebhookURLWithToken)

	var armed bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-env"},
		strings.NewReader(""),
		&armed,
	); err != nil {
		t.Fatalf("runWebhookCommand(arm) returned error: %v", err)
	}
	if row := loadWebhookRow(t, databasePath, owner.ID); row.WebhookURL == "" || !row.WebhookEnabled {
		t.Fatal("setup failed: expected an armed endpoint before the clear")
	}

	var cleared bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--clear-url"},
		strings.NewReader(""),
		&cleared,
	); err != nil {
		t.Fatalf("runWebhookCommand(clear while enabled) returned error: %v", err)
	}

	row := loadWebhookRow(t, databasePath, owner.ID)
	if row.WebhookURL != "" {
		t.Fatalf("--clear-url left the endpoint stored: %q", row.WebhookURL)
	}
	if row.WebhookEnabled {
		t.Fatal("--clear-url left delivery armed with no endpoint")
	}
}

// TestRunWebhookCommandClearURLWithExplicitEnableIsRefused: an operator asking
// to clear the endpoint AND arm delivery has asked for a webhook with no
// target; that stays refused and writes nothing.
func TestRunWebhookCommandClearURLWithExplicitEnableIsRefused(t *testing.T) {
	// Not parallel: mutates process env.
	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")

	t.Setenv(webhookURLEnv, testWebhookURLWithToken)
	var armed bytes.Buffer
	if err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-env"},
		strings.NewReader(""),
		&armed,
	); err != nil {
		t.Fatalf("runWebhookCommand(arm) returned error: %v", err)
	}

	var output bytes.Buffer
	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--clear-url"},
		strings.NewReader(""),
		&output,
	)
	if err == nil {
		t.Fatal("--clear-url with --enabled=true must be refused")
	}
	if loadWebhookRow(t, databasePath, owner.ID).WebhookURL == "" {
		t.Fatal("a refused clear still removed the endpoint")
	}
}

// TestRunWebhookCommandUsageErrors proves argument validation returns the usage
// string and never touches the DB (bad subcommand, missing email, unknown flag,
// malformed bool). These run before any DB open.
func TestRunWebhookCommandUsageErrors(t *testing.T) {
	t.Parallel()

	config := sqliteConfig(filepath.Join(t.TempDir(), "unused.db"))
	cases := [][]string{
		nil,
		{"bogus", "owner@example.com"},
		{"set"},
		{"show"},
		{"set", "owner@example.com", "--nope"},
		{"set", "owner@example.com", "--enabled=maybe"},
		{"set", "owner@example.com", "--reminder-lead-days=abc"},
		{"show", "owner@example.com", "--flag"},
		{"set", "a@example.com", "b@example.com"},
	}
	for _, args := range cases {
		err := runWebhookCommand(config, testWebhookSecretKey, permissiveWebhookPolicy(), args, strings.NewReader(""), &bytes.Buffer{})
		if err == nil {
			t.Fatalf("expected an error for args %v", args)
		}
	}
}

// TestRunWebhookCommandEnableWithoutEndpointRejected proves enabling delivery
// with no stored endpoint and no supplied URL is rejected by the reused
// validator (a webhook cannot be armed without a deliverable target).
func TestRunWebhookCommandEnableWithoutEndpointRejected(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	createCLIWebhookOwner(t, databasePath, "owner@example.com")

	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true"},
		strings.NewReader(""),
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "webhook url invalid") {
		t.Fatalf("expected invalid-url error when enabling without an endpoint, got %v", err)
	}
}

// TestRunWebhookCommandClearURLAndStdinMutuallyExclusive proves the guard against
// combining --clear-url with --url-stdin.
func TestRunWebhookCommandClearURLAndStdinMutuallyExclusive(t *testing.T) {
	t.Parallel()

	config := sqliteConfig(filepath.Join(t.TempDir(), "unused.db"))
	err := runWebhookCommand(
		config,
		testWebhookSecretKey,
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--clear-url", "--url-stdin"},
		strings.NewReader("https://ntfy.example/topic\n"),
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("expected mutual-exclusion error, got %v", err)
	}
}

// TestRunWebhookCommandStdinRequiresURL proves --url-stdin with empty stdin is a
// clear error, not a silent empty-URL save.
func TestRunWebhookCommandStdinRequiresURL(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	createCLIWebhookOwner(t, databasePath, "owner@example.com")

	err := runWebhookCommandWithFence(
		sqliteConfig(databasePath),
		testWebhookSecretKey,
		webhookTestFence(t, databasePath),
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--enabled=true", "--url-stdin"},
		strings.NewReader(""),
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "webhook url is required") {
		t.Fatalf("expected 'webhook url is required', got %v", err)
	}
}

// TestRunWebhookCommandExportedEntryPoint drives the exported RunWebhookCommand
// against a real migrated SQLite DB to cover the os.Stdin/os.Stdout wiring and
// the DB-open path. An unknown owner returns an error without a panic.
func TestRunWebhookCommandExportedEntryPoint(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	if err := RunWebhookCommand(sqliteConfig(databasePath), testWebhookSecretKey, permissiveWebhookPolicy(), []string{"show", "ghost@example.com"}); err == nil {
		t.Fatal("expected a not-found error from the exported entry point")
	}
}

// TestRunWebhookCommandDatabaseInitFailure proves a bad DB config surfaces as an
// error (the "database init failed" branch), not a panic.
func TestRunWebhookCommandDatabaseInitFailure(t *testing.T) {
	t.Parallel()

	err := runWebhookCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: ""},
		testWebhookSecretKey,
		permissiveWebhookPolicy(),
		[]string{"show", "owner@example.com"},
		strings.NewReader(""),
		&bytes.Buffer{},
	)
	if err == nil {
		t.Fatal("expected a database init failure, got nil")
	}
}

// TestRunWebhookCommandSetDatabaseInitFailure covers the set-path DB-open error
// branch (distinct from the show path): a bad DB config surfaces as an error
// after the patch is built, and never panics.
func TestRunWebhookCommandSetDatabaseInitFailure(t *testing.T) {
	t.Parallel()

	err := runWebhookCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: ""},
		testWebhookSecretKey,
		permissiveWebhookPolicy(),
		[]string{"set", "owner@example.com", "--reminder-lead-days=4"},
		strings.NewReader(""),
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "database init failed") {
		t.Fatalf("expected a database init failure from the set path, got %v", err)
	}
}

// TestRunWebhookShowNilOutputDefaultsToStdout proves runWebhookShow tolerates a
// nil writer (falling back to os.Stdout) instead of panicking, mirroring the
// notify nil-output guard. It builds a real service against a migrated DB.
func TestRunWebhookShowNilOutputDefaultsToStdout(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	createCLIWebhookOwner(t, databasePath, "owner@example.com")

	service, _, cleanup, err := openWebhookCLIService(sqliteConfig(databasePath), testWebhookSecretKey, "", permissiveWebhookPolicy())
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	defer cleanup()

	if err := runWebhookShow(service, "owner@example.com", nil); err != nil {
		t.Fatalf("nil output should default to stdout, got %v", err)
	}
}

// TestRunWebhookSetNilOutputDefaultsToStdout proves runWebhookSet tolerates a nil
// writer (falling back to os.Stdout) on both the dry-run and the real-write
// header branches.
func TestRunWebhookSetNilOutputDefaultsToStdout(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	createCLIWebhookOwner(t, databasePath, "owner@example.com")

	fencePath := webhookTestFence(t, databasePath)
	service, fence, cleanup, err := openWebhookCLIService(sqliteConfig(databasePath), testWebhookSecretKey, fencePath, permissiveWebhookPolicy())
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	defer cleanup()

	lead := 5
	// Real write, nil output.
	if err := runWebhookSet(service, fencePath, fence, webhookSetOptions{email: "owner@example.com", reminderLeadDays: &lead}, services.WebhookSettingsPatch{ReminderLeadDays: &lead}, nil); err != nil {
		t.Fatalf("nil output (real write) should default to stdout, got %v", err)
	}
	// Dry-run, nil output.
	if err := runWebhookSet(service, fencePath, fence, webhookSetOptions{email: "owner@example.com", dryRun: true, reminderLeadDays: &lead}, services.WebhookSettingsPatch{ReminderLeadDays: &lead}, nil); err != nil {
		t.Fatalf("nil output (dry-run) should default to stdout, got %v", err)
	}
}

// TestParseWebhookShowArgs covers the show arg-parser branches directly: a blank
// arg is skipped, a flag before the email is rejected, and a second positional
// is rejected.
func TestParseWebhookShowArgs(t *testing.T) {
	t.Parallel()

	email, err := parseWebhookShowArgs([]string{"", "owner@example.com"})
	if err != nil || email != "owner@example.com" {
		t.Fatalf("blank arg should be skipped, got %q err=%v", email, err)
	}
	if _, err := parseWebhookShowArgs([]string{"--flag", "owner@example.com"}); err == nil {
		t.Fatal("expected a flag on show to be rejected")
	}
	if _, err := parseWebhookShowArgs([]string{"a@example.com", "b@example.com"}); err == nil {
		t.Fatal("expected a second positional to be rejected")
	}
	if _, err := parseWebhookShowArgs(nil); err == nil {
		t.Fatal("expected missing email to be rejected")
	}
}

// TestParseWebhookSetArgs covers the set arg-parser branches directly: a blank
// arg is skipped; every boolean flag parses; a malformed value for each boolean
// flag is rejected; a non-numeric lead-days is rejected; the mutual-exclusion and
// missing-email guards fire.
func TestParseWebhookSetArgs(t *testing.T) {
	t.Parallel()

	opts, err := parseWebhookSetArgs([]string{"", "owner@example.com", "--enabled=true", "--notify-period=false", "--notify-ovulation=true", "--reminder-lead-days=7"})
	if err != nil {
		t.Fatalf("well-formed set args should parse, got %v", err)
	}
	if opts.email != "owner@example.com" || opts.enabled == nil || !*opts.enabled ||
		opts.notifyPeriod == nil || *opts.notifyPeriod || opts.notifyOvulation == nil || !*opts.notifyOvulation ||
		opts.reminderLeadDays == nil || *opts.reminderLeadDays != 7 {
		t.Fatalf("parsed options mismatch: %+v", opts)
	}

	badCases := [][]string{
		{"owner@example.com", "--enabled=maybe"},
		{"owner@example.com", "--notify-period=maybe"},
		{"owner@example.com", "--notify-ovulation=maybe"},
		{"owner@example.com", "--reminder-lead-days=abc"},
		{"owner@example.com", "--unknown"},
		{"a@example.com", "b@example.com"},
		nil,
	}
	for _, args := range badCases {
		if _, err := parseWebhookSetArgs(args); err == nil {
			t.Fatalf("expected error for set args %v", args)
		}
	}
}

// TestMapWebhookError covers every branch of the error mapper, proving each
// service error maps to a stable operator message and the default wraps unknown
// errors (never embedding a URL/token).
func TestMapWebhookError(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"not found", services.ErrWebhookOwnerNotFound, "not found"},
		{"email required", services.ErrOperatorUserEmailRequired, "email is required"},
		{"email invalid", services.ErrOperatorUserEmailInvalid, "invalid email address"},
		{"url invalid", services.ErrWebhookURLInvalid, "webhook url invalid"},
		{"settings moved on", services.ErrWebhookConfigVersionChanged, "nothing was written, run it again"},
		// webhook show|set has no --id form, so an ambiguous address (two rows
		// on one mailbox) falls through to the default wrap rather than a
		// dedicated case: services.AmbiguousEmailError.Error() already names
		// every matching id, and this command has no flag to point at instead.
		{"ambiguous address", &services.AmbiguousEmailError{Email: "owner@example.com", IDs: []uint{5, 18}}, "matches more than one account (ids 5, 18)"},
		{"default wraps", errors.New("some other failure"), "configure webhook"},
	}
	for _, tc := range cases {
		got := mapWebhookError(tc.err, "owner@example.com")
		if got == nil || !strings.Contains(got.Error(), tc.want) {
			t.Fatalf("%s: expected %q in %v", tc.name, tc.want, got)
		}
	}
}

// TestReadWebhookURLLineReadError proves a non-EOF, non-"required" read error is
// wrapped as a read-url error (not silently swallowed) and never echoes input.
func TestReadWebhookURLLineReadError(t *testing.T) {
	t.Parallel()

	_, err := readWebhookURLLine(errReader{err: errors.New("disk gone")})
	if err == nil || !strings.Contains(err.Error(), "read webhook url") {
		t.Fatalf("expected a wrapped read error, got %v", err)
	}
}

// errReader is an io.Reader that always fails, to drive the read-error branch.
type errReader struct{ err error }

func (r errReader) Read(_ []byte) (int, error) { return 0, r.err }

// assertNoSecretLeak fails if the rendered output contains any secret-shaped
// substring: the token, the URL scheme, the path, or the query. Only the host
// may appear.
func assertNoSecretLeak(t *testing.T, rendered string) {
	t.Helper()
	for _, banned := range []string{testWebhookTokenSubstring, "https://", "http://", "token=", "/topic"} {
		if strings.Contains(rendered, banned) {
			t.Fatalf("output leaked secret-shaped substring %q: %q", banned, rendered)
		}
	}
}
