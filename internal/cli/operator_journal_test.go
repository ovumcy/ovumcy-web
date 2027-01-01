package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// readOperatorJournal returns every row of the journal in a database, through a
// handle of its own so the command under test has already closed its own.
func readOperatorJournal(t *testing.T, databasePath string) []models.OperatorAction {
	t.Helper()

	// Without migrations: a database a migration refuses (the repair case) must
	// stay readable here, and a migrated one is read exactly the same.
	database, err := db.OpenDatabaseWithoutMigrations(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	rows, _, err := db.NewOperatorActionRepository(database).ListUnreported(context.Background(), 1<<30, 1000)
	if err != nil {
		t.Fatalf("read the operator journal: %v", err)
	}
	return rows
}

// onlyJournalRow fails unless the journal holds exactly one row, and returns it.
func onlyJournalRow(t *testing.T, databasePath string) models.OperatorAction {
	t.Helper()

	rows := readOperatorJournal(t, databasePath)
	if len(rows) != 1 {
		t.Fatalf("want exactly one journal row, got %d: %+v", len(rows), rows)
	}
	return rows[0]
}

func assertJournalRow(t *testing.T, row models.OperatorAction, command string, target uint, outcome string, flags string) {
	t.Helper()

	if row.Command != command || row.Outcome != outcome || row.Flags != flags {
		t.Fatalf("journal row = {command %q, outcome %q, flags %q}, want {%q, %q, %q}", row.Command, row.Outcome, row.Flags, command, outcome, flags)
	}
	switch {
	case target == 0 && row.TargetUserID != nil:
		t.Fatalf("journal row names target %d, want none", *row.TargetUserID)
	case target != 0 && (row.TargetUserID == nil || *row.TargetUserID != target):
		t.Fatalf("journal row target = %v, want %d", row.TargetUserID, target)
	}
	if row.OccurredAt.IsZero() || time.Since(row.OccurredAt) > time.Minute {
		t.Fatalf("journal row carries no recent time: %v", row.OccurredAt)
	}
}

// assertJournalHoldsNone fails when any column of any row contains one of the
// values the operator typed or the command handled.
func assertJournalHoldsNone(t *testing.T, databasePath string, values ...string) {
	t.Helper()

	for _, row := range readOperatorJournal(t, databasePath) {
		rendered := fmt.Sprintf("%s|%s|%s|%s", row.Command, row.Outcome, row.Flags, strconv.Itoa(int(row.ID)))
		for _, value := range values {
			if value != "" && strings.Contains(rendered, value) {
				t.Fatalf("the journal row %q holds %q", rendered, value)
			}
		}
	}
}

func TestUsersCreateJournalsTheCreatedAccountAndNoAddress(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	fencePath := armOperatorFence(t, databasePath)

	err := runUsersCommand(sqliteConfig(databasePath), []string{"create", "journal-create@example.com", "--skip-if-exists"}, fencePath, strings.NewReader("StrongPass1\n"), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("users create: %v", err)
	}

	users, err := mustCLIUsersService(t, databasePath).ListUsers(context.Background())
	if err != nil || len(users) != 1 {
		t.Fatalf("list users: %v, %d rows", err, len(users))
	}
	assertJournalRow(t, onlyJournalRow(t, databasePath), "users create", users[0].ID, models.OperatorActionOutcomeOK, "--skip-if-exists")
	assertJournalHoldsNone(t, databasePath, "journal-create", "example.com", "StrongPass1")
}

func TestUsersDeleteJournalsTheErasedAccountThatTheRowOutlives(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	fencePath := armOperatorFence(t, databasePath)
	user := createCLIUsersUser(t, databasePath, "journal-delete@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())

	if err := runUsersCommand(sqliteConfig(databasePath), []string{"delete", "journal-delete@example.com", "--yes"}, fencePath, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("users delete: %v", err)
	}

	// The erasure clears the erased owner's id from the journal, so the ok row
	// the command writes afterwards must not put it back.
	row := onlyJournalRow(t, databasePath)
	assertJournalRow(t, row, "users delete", 0, models.OperatorActionOutcomeOK, "--yes")
	if row.TargetUserID != nil {
		t.Fatalf("the journal still names the erased account %d", user.ID)
	}
	assertJournalHoldsNone(t, databasePath, "journal-delete", "example.com")
}

// A command that finds nothing to change is not an operator action: no row.
func TestNoOpOperatorCommandsWriteNoJournalRow(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	fencePath := armOperatorFence(t, databasePath)
	user := createCLIUsersUser(t, databasePath, "journal-noop@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())

	var created bytes.Buffer
	if err := runUsersCommand(sqliteConfig(databasePath), []string{"create", "journal-noop@example.com", "--skip-if-exists"}, fencePath, strings.NewReader("StrongPass1\n"), &created); err != nil {
		t.Fatalf("users create --skip-if-exists on an existing account: %v", err)
	}
	if !strings.Contains(created.String(), "already exists") {
		t.Fatalf("the create did not take the skip path: %q", created.String())
	}

	var renamed bytes.Buffer
	if err := runUsersCommand(sqliteConfig(databasePath), []string{"set-email", "--id", strconv.Itoa(int(user.ID)), "journal-noop@example.com"}, fencePath, strings.NewReader(""), &renamed); err != nil {
		t.Fatalf("users set-email to the same address: %v", err)
	}
	if !strings.Contains(renamed.String(), "nothing was changed") {
		t.Fatalf("the set-email did not take the no-op path: %q", renamed.String())
	}

	if rows := readOperatorJournal(t, databasePath); len(rows) != 0 {
		t.Fatalf("a no-op wrote journal rows: %+v", rows)
	}
}

func TestUsersDeleteJournalsARefusalAndACancellation(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	fencePath := armOperatorFence(t, databasePath)
	user := createCLIUsersUser(t, databasePath, "journal-refused@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())

	// An id that names no account.
	if err := runUsersCommand(sqliteConfig(databasePath), []string{"delete", "--id", "9999", "--yes"}, fencePath, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("deleting an unknown id succeeded")
	}
	// An operator who does not type DELETE.
	if err := runUsersCommand(sqliteConfig(databasePath), []string{"delete", "journal-refused@example.com"}, fencePath, strings.NewReader("no\n"), &bytes.Buffer{}); err == nil {
		t.Fatal("a cancelled deletion succeeded")
	}
	// A shell that cannot see the server's fence.
	if err := runUsersCommand(sqliteConfig(databasePath), []string{"delete", "journal-refused@example.com", "--yes"}, "", strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("a deletion without a fence succeeded")
	}

	rows := readOperatorJournal(t, databasePath)
	if len(rows) != 3 {
		t.Fatalf("want one row per refused attempt, got %d: %+v", len(rows), rows)
	}
	assertJournalRow(t, rows[0], "users delete", 0, models.OperatorActionOutcomeRefused, "--id --yes")
	assertJournalRow(t, rows[1], "users delete", user.ID, models.OperatorActionOutcomeRefused, "")
	assertJournalRow(t, rows[2], "users delete", user.ID, models.OperatorActionOutcomeRefused, "--yes")
	if _, err := mustCLIUsersService(t, databasePath).GetUserByID(context.Background(), user.ID); err != nil {
		t.Fatalf("a refused deletion removed the account: %v", err)
	}
}

// readerFunc runs when a command reads the operator's answer, the moment an
// owner can act on the web.
type readerFunc func(p []byte) (int, error)

func (read readerFunc) Read(p []byte) (int, error) { return read(p) }

// An owner who deletes their account while a command waits for the operator
// has their id cleared from the journal; the row the command writes afterwards
// must not bring it back.
func TestACommandThatOutlivesItsAccountJournalsNoTarget(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name    string
		command string
		flags   string
		run     func(databasePath string, fencePath string, erase func()) error
	}{
		{"a cancelled deletion", "users delete", "", func(databasePath string, fencePath string, erase func()) error {
			answer := strings.NewReader("no\n")
			input := readerFunc(func(p []byte) (int, error) {
				erase()
				return answer.Read(p)
			})
			return runUsersCommand(sqliteConfig(databasePath), []string{"delete", "journal-gone@example.com"}, fencePath, input, &bytes.Buffer{})
		}},
		{"a password reset", "reset-password", "", func(databasePath string, fencePath string, erase func()) error {
			prompt := func() ([]byte, error) {
				erase()
				return []byte("StrongPass1"), nil
			}
			return runResetPasswordCommand(sqliteConfig(databasePath), []string{"journal-gone@example.com"}, fencePath, prompt, &bytes.Buffer{})
		}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			databasePath := createCLIUsersDatabase(t)
			fencePath := armOperatorFence(t, databasePath)
			user := createCLIUsersUser(t, databasePath, "journal-gone@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())
			erased := false
			erase := func() {
				if erased {
					return
				}
				erased = true
				accounts := mustCLIUsersService(t, databasePath)
				shown, err := accounts.GetUserByID(context.Background(), user.ID)
				if err == nil {
					err = accounts.DeleteShownUser(context.Background(), shown)
				}
				if err != nil {
					t.Errorf("the owner's own deletion: %v", err)
				}
			}

			if err := testCase.run(databasePath, fencePath, erase); err == nil {
				t.Fatal("the command succeeded on an account that is gone")
			}
			if !erased {
				t.Fatal("the command never read the operator's answer")
			}
			assertJournalRow(t, onlyJournalRow(t, databasePath), testCase.command, 0, models.OperatorActionOutcomeRefused, testCase.flags)
		})
	}
}

func TestUsersSetEmailJournalsTheAccountNotTheAddress(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	fencePath := armOperatorFence(t, databasePath)
	user := createCLIUsersUser(t, databasePath, "journal-old@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())

	if err := runUsersCommand(sqliteConfig(databasePath), []string{"set-email", "--id", strconv.Itoa(int(user.ID)), "journal-new@example.com"}, fencePath, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("users set-email: %v", err)
	}

	assertJournalRow(t, onlyJournalRow(t, databasePath), "users set-email", user.ID, models.OperatorActionOutcomeOK, "--id")
	assertJournalHoldsNone(t, databasePath, "journal-old", "journal-new", "example.com")
}

func TestResetPasswordJournalsOkAndFailedWithTheOptionNamesOnly(t *testing.T) {
	t.Parallel()

	prompt := func() ([]byte, error) { return []byte("EvenStronger2"), nil }

	okPath := createCLIUsersDatabase(t)
	okUser := createCLIUsersUser(t, okPath, "journal-reset@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())
	if err := runResetPasswordCommand(sqliteConfig(okPath), []string{"journal-reset@example.com", "--full"}, armOperatorFence(t, okPath), prompt, &bytes.Buffer{}); err != nil {
		t.Fatalf("reset-password: %v", err)
	}
	assertJournalRow(t, onlyJournalRow(t, okPath), "reset-password", okUser.ID, models.OperatorActionOutcomeOK, "--full")
	assertJournalHoldsNone(t, okPath, "journal-reset", "example.com", "EvenStronger2")

	failedPath := createCLIUsersDatabase(t)
	failedUser := createCLIUsersUser(t, failedPath, "journal-failed@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())
	fencePath := armOperatorFence(t, failedPath)
	refuseCLIPasswordHashWrites(t, failedPath)
	err := runResetPasswordCommand(sqliteConfig(failedPath), []string{"--id", strconv.Itoa(int(failedUser.ID))}, fencePath, prompt, &bytes.Buffer{})
	if !errors.Is(err, services.ErrAuthPasswordUpdate) {
		t.Fatalf("expected the refused write, got %v", err)
	}
	assertJournalRow(t, onlyJournalRow(t, failedPath), "reset-password", failedUser.ID, models.OperatorActionOutcomeFailed, "--id")

	// A password the policy refuses stops before any write: refused, not failed.
	refusedPath := createCLIUsersDatabase(t)
	createCLIUsersUser(t, refusedPath, "journal-weak@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())
	weak := func() ([]byte, error) { return []byte("x"), nil }
	if err := runResetPasswordCommand(sqliteConfig(refusedPath), []string{"journal-weak@example.com"}, armOperatorFence(t, refusedPath), weak, &bytes.Buffer{}); err == nil {
		t.Fatal("a weak password was accepted")
	}
	if row := onlyJournalRow(t, refusedPath); row.Outcome != models.OperatorActionOutcomeRefused {
		t.Fatalf("a refused reset journaled outcome %q", row.Outcome)
	}
}

func TestWebhookSetJournalsTheOptionNamesButNeverTheEndpointOrAddress(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "journal-hook@example.com")
	fencePath := webhookTestFence(t, databasePath)

	// show and --dry-run change nothing and leave nothing.
	for _, args := range [][]string{
		{"show", "journal-hook@example.com"},
		{"set", "journal-hook@example.com", "--enabled=true", "--notify-period=false", "--url-stdin", "--dry-run"},
	} {
		if err := runWebhookCommandWithFence(sqliteConfig(databasePath), testWebhookSecretKey, fencePath, permissiveWebhookPolicy(), args, strings.NewReader(testWebhookURLWithToken+"\n"), &bytes.Buffer{}); err != nil {
			t.Fatalf("webhook %v: %v", args, err)
		}
	}
	if rows := readOperatorJournal(t, databasePath); len(rows) != 0 {
		t.Fatalf("a read-only or dry-run webhook command journaled %+v", rows)
	}

	err := runWebhookCommandWithFence(sqliteConfig(databasePath), testWebhookSecretKey, fencePath, permissiveWebhookPolicy(),
		[]string{"set", "journal-hook@example.com", "--enabled=true", "--reminder-lead-days=5", "--url-stdin"},
		strings.NewReader(testWebhookURLWithToken+"\n"), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("webhook set: %v", err)
	}
	assertJournalRow(t, onlyJournalRow(t, databasePath), "webhook set", owner.ID, models.OperatorActionOutcomeOK, "--enabled --reminder-lead-days --url-stdin")
	assertJournalHoldsNone(t, databasePath, "ntfy", "tk_SECRETVALUE123", "topic-abc", "https", "journal-hook", "example.com", "=5", "=true")
}

func TestLinkOIDCIdentityJournalsTheAccountNotTheIdentity(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-journal.db")
	user := createCLILinkOIDCUser(t, databasePath, "journal-link@example.com")

	err := runLinkOIDCIdentityCommand(sqliteConfig(databasePath), validLinkOIDCIdentityConfig(), armOperatorFence(t, databasePath),
		[]string{"--id", strconv.Itoa(int(user.ID)), "--issuer", "https://idp.example.com", "--subject", "journal-subject-7731"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("link-oidc-identity: %v", err)
	}
	assertJournalRow(t, onlyJournalRow(t, databasePath), "link-oidc-identity", user.ID, models.OperatorActionOutcomeOK, "--id --issuer --subject")
	assertJournalHoldsNone(t, databasePath, "journal-subject-7731", "idp.example.com", "https", "journal-link", "example.com")
}

func TestReadOnlyUsersListWritesNoJournalRow(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	createCLIUsersUser(t, databasePath, "journal-list@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())

	if err := runUsersCommand(sqliteConfig(databasePath), []string{"list"}, "", strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("users list: %v", err)
	}
	if rows := readOperatorJournal(t, databasePath); len(rows) != 0 {
		t.Fatalf("a read-only command journaled %+v", rows)
	}
}

func TestRepairJournalsAnAppliedRepairAndNotAnInspection(t *testing.T) {
	t.Parallel()

	config := sqliteConfig(filepath.Join(t.TempDir(), "journal-repair.db"))
	seedRefusedSymptomNameUpgrade(t, config)

	var inspected bytes.Buffer
	if err := runRepairCommand(config, []string{"symptom-names"}, &inspected); !errors.Is(err, errSymptomNameDuplicatesRemain) {
		t.Fatalf("inspection: %v", err)
	}
	if rows := readOperatorJournal(t, config.SQLitePath); len(rows) != 0 {
		t.Fatalf("an inspection changes nothing and must leave no row: %+v", rows)
	}

	var applied bytes.Buffer
	if err := runRepairCommand(config, []string{"symptom-names", "--apply"}, &applied); err != nil {
		t.Fatalf("repair --apply: %v", err)
	}
	if strings.Contains(applied.String(), "Operator journal: not written") {
		t.Fatalf("a database with the journal table was reported as unrecorded: %q", applied.String())
	}
	assertJournalRow(t, onlyJournalRow(t, config.SQLitePath), "repair symptom-names", 0, models.OperatorActionOutcomeOK, "--apply")

	// A second apply has nothing left to merge: it is a no-op and adds no row.
	var repeated bytes.Buffer
	if err := runRepairCommand(config, []string{"symptom-names", "--apply"}, &repeated); err != nil {
		t.Fatalf("repeated repair --apply: %v", err)
	}
	if !strings.Contains(repeated.String(), "Nothing to merge") {
		t.Fatalf("the repeat did not take the nothing-to-merge path: %q", repeated.String())
	}
	if rows := readOperatorJournal(t, config.SQLitePath); len(rows) != 1 {
		t.Fatalf("a repair with nothing to merge wrote a row: %+v", rows)
	}
}

func TestRepairJournalsAFailedApplyAsFailed(t *testing.T) {
	t.Parallel()

	config := sqliteConfig(filepath.Join(t.TempDir(), "journal-repair-failed.db"))
	seedRefusedSymptomNameUpgrade(t, config)
	database, err := db.OpenDatabaseWithoutMigrations(config)
	if err != nil {
		t.Fatalf("open the refused database: %v", err)
	}
	if err := database.Exec(`CREATE TRIGGER refuse_symptom_delete BEFORE DELETE ON symptom_types BEGIN SELECT RAISE(ABORT, 'refused by this test'); END`).Error; err != nil {
		t.Fatalf("arm the refusal: %v", err)
	}
	closeDatabase(t, database)

	var applied bytes.Buffer
	if err := runRepairCommand(config, []string{"symptom-names", "--apply"}, &applied); err == nil {
		t.Fatal("a repair whose write is refused succeeded")
	}
	assertJournalRow(t, onlyJournalRow(t, config.SQLitePath), "repair symptom-names", 0, models.OperatorActionOutcomeFailed, "--apply")
}

// The repair exists for a database a migration refuses, which has not reached
// 054: with no journal table it still runs, and says it recorded nothing.
func TestRepairStillRunsOnADatabaseWithoutTheJournalTable(t *testing.T) {
	t.Parallel()

	config := sqliteConfig(filepath.Join(t.TempDir(), "journal-repair-absent.db"))
	seedRefusedSymptomNameUpgrade(t, config)
	database, err := db.OpenDatabaseWithoutMigrations(config)
	if err != nil {
		t.Fatalf("open the refused database: %v", err)
	}
	if err := database.Exec(`DROP TABLE operator_actions`).Error; err != nil {
		t.Fatalf("drop the journal: %v", err)
	}
	closeDatabase(t, database)

	var applied bytes.Buffer
	if err := runRepairCommand(config, []string{"symptom-names", "--apply"}, &applied); err != nil {
		t.Fatalf("repair --apply on a database without the journal: %v", err)
	}
	if !strings.Contains(applied.String(), "Operator journal: not written") || !strings.Contains(applied.String(), "Merged 1 group(s)") {
		t.Fatalf("the repair must run and say it recorded nothing: %q", applied.String())
	}
}

// A journal that cannot be written ends the command non-zero, after the command
// has said what it did.
func TestAJournalWriteFailureFailsTheCommandAfterItReportsItsResult(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	fencePath := armOperatorFence(t, databasePath)
	database, err := db.OpenDatabase(sqliteConfig(databasePath))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := database.Exec(`DROP TABLE operator_actions`).Error; err != nil {
		t.Fatalf("drop the journal: %v", err)
	}
	sqlDB, _ := database.DB()
	_ = sqlDB.Close()

	var output bytes.Buffer
	err = runUsersCommand(sqliteConfig(databasePath), []string{"create", "journal-lost@example.com"}, fencePath, strings.NewReader("StrongPass1\n"), &output)
	if err == nil || !strings.Contains(err.Error(), "operator journal could not be written") {
		t.Fatalf("a lost journal write must fail the command, got %v", err)
	}
	if !strings.Contains(output.String(), "Created owner account") {
		t.Fatalf("the command must report what it did before failing: %q", output.String())
	}
}

func TestAMarkedWriteFailureReadsAndUnwrapsAsTheErrorItWraps(t *testing.T) {
	t.Parallel()

	cause := errors.New("update refused")
	marked := markOperatorWriteFailed(fmt.Errorf("reset password: %w", cause))
	if marked.Error() != "reset password: update refused" || !errors.Is(marked, cause) {
		t.Fatalf("a marked failure must read and unwrap as the error it wraps, got %q", marked)
	}
	if markOperatorWriteFailed(nil) != nil {
		t.Fatal("marking no error must stay no error")
	}
	if operatorOutcomeForError(marked) != models.OperatorActionOutcomeFailed || operatorOutcomeForError(cause) != models.OperatorActionOutcomeRefused || operatorOutcomeForError(nil) != models.OperatorActionOutcomeOK {
		t.Fatal("the outcome must follow the marker: failed when marked, refused when not, ok on success")
	}
}

func TestJoinJournalErrorKeepsTheCommandResultFirst(t *testing.T) {
	t.Parallel()

	commandErr := errors.New("account deletion cancelled")
	journalErr := errors.New("disk full")
	if got := joinJournalError(commandErr, nil); !errors.Is(got, commandErr) || got.Error() != commandErr.Error() {
		t.Fatalf("a recorded command must return its own error untouched, got %v", got)
	}
	if got := joinJournalError(nil, nil); got != nil {
		t.Fatalf("a recorded success must stay a success, got %v", got)
	}
	both := joinJournalError(commandErr, journalErr)
	if !errors.Is(both, commandErr) || !strings.HasPrefix(both.Error(), commandErr.Error()) || !strings.Contains(both.Error(), "disk full") {
		t.Fatalf("both failures must be named, command first: %v", both)
	}
	if only := joinJournalError(nil, journalErr); only == nil || !errors.Is(only, journalErr) {
		t.Fatalf("a lost journal write after a success must fail the command: %v", only)
	}
}

func TestRecordNotifyPassJournalsOnlyWhatDeliveredOrFailed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		report  services.NotifyReport
		failed  bool
		runErr  error
		opts    notifyOptions
		want    string
		flags   string
		written bool
	}{
		{name: "nothing due", report: services.NotifyReport{OwnersScanned: 3}},
		{name: "delivered", report: services.NotifyReport{Sent: 2}, want: models.OperatorActionOutcomeOK, written: true},
		{name: "one delivery failed", report: services.NotifyReport{Sent: 1, Failed: 1}, want: models.OperatorActionOutcomeFailed, written: true},
		{name: "strict run", report: services.NotifyReport{Failed: 1}, runErr: errors.New("1 webhook deliveries failed"), opts: notifyOptions{failOnDeliveryError: true}, want: models.OperatorActionOutcomeFailed, flags: "--fail-on-delivery-error", written: true},
		{name: "owner unreadable", report: services.NotifyReport{OwnerIDsUnreadable: []uint{3}}, want: models.OperatorActionOutcomeFailed, written: true},
		{name: "not confirmed", report: services.NotifyReport{Unconfirmed: 1}, want: models.OperatorActionOutcomeOK, written: true},
		{name: "pass failed", failed: true, runErr: errors.New("notify pass failed"), want: models.OperatorActionOutcomeFailed, written: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			databasePath := createCLIUsersDatabase(t)
			database, err := db.OpenDatabase(sqliteConfig(databasePath))
			if err != nil {
				t.Fatalf("open sqlite: %v", err)
			}
			sqlDB, _ := database.DB()
			defer func() { _ = sqlDB.Close() }()

			recorder := &notifyReportRecorder{report: tc.report, passFailed: tc.failed}
			err = recordNotifyPass(db.NewOperatorActionRepository(database), tc.opts, recorder, tc.runErr)
			if !errors.Is(err, tc.runErr) {
				t.Fatalf("the pass's own result must come back unchanged, got %v", err)
			}
			rows, _, listErr := db.NewOperatorActionRepository(database).ListUnreported(context.Background(), 1<<30, 10)
			if listErr != nil {
				t.Fatalf("list: %v", listErr)
			}
			if !tc.written {
				if len(rows) != 0 {
					t.Fatalf("an idle pass journaled %+v", rows)
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("want one row, got %+v", rows)
			}
			assertJournalRow(t, rows[0], "notify", 0, tc.want, tc.flags)
		})
	}
}

func TestNotifyReportRecorderKeepsWhatThePassReported(t *testing.T) {
	t.Parallel()

	inner := journalNotifyRunner{report: services.NotifyReport{Sent: 4}}
	recorder := &notifyReportRecorder{inner: inner}
	if _, err := recorder.RunOnce(context.Background(), time.Now(), time.UTC, false); err != nil || recorder.report.Sent != 4 || recorder.passFailed {
		t.Fatalf("recorder after a pass: %+v, %v", recorder, err)
	}
	failing := &notifyReportRecorder{inner: journalNotifyRunner{err: errors.New("boom")}}
	if _, err := failing.RunOnce(context.Background(), time.Now(), time.UTC, false); err == nil || !failing.passFailed {
		t.Fatalf("recorder after a failed pass: %+v, %v", failing, err)
	}
}

type journalNotifyRunner struct {
	report services.NotifyReport
	err    error
}

func (stub journalNotifyRunner) RunOnce(context.Context, time.Time, *time.Location, bool) (services.NotifyReport, error) {
	return stub.report, stub.err
}
