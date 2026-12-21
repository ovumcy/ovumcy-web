package cli

import (
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/crypto/bcrypt"
)

// TestRunResetPasswordCommandJudgesThePasswordItWillSubmit pins the property
// the pre-gate check exists for: the policy runs on the exact value the service
// will hash, before the fence gate spends its one-shot advance — burning a
// generation for every armed feed on the instance. A password is submitted as
// typed, edge whitespace included and counted, so "passwd1 " is eight
// characters with no upper-case letter and is refused. The refusal message is
// the same whichever side refuses, so the fence file is what this test has to
// look at.
func TestRunResetPasswordCommandJudgesThePasswordItWillSubmit(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-trailing-space@example.com", "StrongPass1")
	fencePath := armOperatorFence(t, databasePath)

	armed, err := os.ReadFile(fencePath)
	if err != nil {
		t.Fatalf("read the armed fence file: %v", err)
	}

	err = runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-trailing-space@example.com"},
		fencePath,
		func() ([]byte, error) { return []byte("passwd "), nil },
		io.Discard,
	)
	if err == nil || err.Error() != "password does not meet strength requirements (min 8 characters)" {
		t.Fatalf("expected the value as typed to be judged weak, got %v", err)
	}

	after, err := os.ReadFile(fencePath)
	if err != nil {
		t.Fatalf("read the fence file after the refusal: %v", err)
	}
	if string(after) != string(armed) {
		t.Fatal("a password the service would refuse must not spend the fence's one-shot advance first: the gate ran before the policy did")
	}
}

// ASVS V6.2.11: `--id` names no address on the command line, so the password is
// judged against the STORED one once the account is resolved, and still before
// the fence gate: a refusal arriving after it would have spent the advance and
// would read as a failed write.
func TestRunResetPasswordByIDRefusesTheAccountsOwnEmailBeforeTheFenceGate(t *testing.T) {
	t.Parallel()

	const email = "marigold@example.org"
	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, email, "StrongPass1")
	fencePath := armOperatorFence(t, databasePath)
	before := loadCLIResetUser(t, databasePath, email)

	armed, err := os.ReadFile(fencePath)
	if err != nil {
		t.Fatalf("read the armed fence file: %v", err)
	}

	err = runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"--id", strconv.FormatUint(uint64(before.ID), 10)},
		fencePath,
		func() ([]byte, error) { return []byte("xx-marigold-99"), nil },
		io.Discard,
	)
	const want = "password is too common: it is on the common-password list, or contains the app name, the account's email or the instance host; choose a less predictable one"
	if err == nil || err.Error() != want {
		t.Fatalf("expected the plain too-common refusal, got %v", err)
	}

	after, err := os.ReadFile(fencePath)
	if err != nil {
		t.Fatalf("read the fence file after the refusal: %v", err)
	}
	if string(after) != string(armed) {
		t.Fatal("the fence advanced for a password the policy refuses")
	}
	unchanged := loadCLIResetUser(t, databasePath, email)
	if unchanged.PasswordHash != before.PasswordHash || unchanged.AuthSessionVersion != before.AuthSessionVersion {
		t.Fatal("a refused reset must leave the credential and the session version untouched")
	}
}

// TestRunResetPasswordCommandCountsEdgeWhitespaceTowardTheByteLimit is the same
// agreement for the length rule: 71 characters followed by two spaces is 73 raw
// bytes, and the spaces are part of the password, so it is refused as over
// bcrypt's input limit — before the fence's one-shot advance is spent.
func TestRunResetPasswordCommandCountsEdgeWhitespaceTowardTheByteLimit(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-edge-length@example.com", "StrongPass1")
	fencePath := armOperatorFence(t, databasePath)
	armed, err := os.ReadFile(fencePath)
	if err != nil {
		t.Fatalf("read the armed fence file: %v", err)
	}

	core := "A1" + strings.Repeat("b", 69)
	if len(core) != 71 {
		t.Fatalf("the fixture must sit one byte under bcrypt's limit, got %d", len(core))
	}

	err = runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-edge-length@example.com"},
		fencePath,
		func() ([]byte, error) { return []byte(core + "  "), nil },
		io.Discard,
	)
	if err == nil || !strings.Contains(err.Error(), "longer than 72 bytes") {
		t.Fatalf("expected the padded 73-byte password to be refused as too long, got %v", err)
	}
	after, err := os.ReadFile(fencePath)
	if err != nil {
		t.Fatalf("read the fence file after the refusal: %v", err)
	}
	if string(after) != string(armed) {
		t.Fatal("a password the service would refuse must not spend the fence's one-shot advance first")
	}
}

// TestRunResetPasswordCommandStoresEdgeWhitespaceAsTyped pins that the reset
// hashes the password exactly as typed: the stored hash verifies the padded
// value and not its trimmed form.
func TestRunResetPasswordCommandStoresEdgeWhitespaceAsTyped(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-padded@example.com", "StrongPass1")
	fencePath := armOperatorFence(t, databasePath)

	if err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-padded@example.com"},
		fencePath,
		func() ([]byte, error) { return []byte(" Passwd1x "), nil },
		io.Discard,
	); err != nil {
		t.Fatalf("expected the padded password to be accepted, got %v", err)
	}

	updated := loadCLIResetUser(t, databasePath, "cli-reset-padded@example.com")
	if bcrypt.CompareHashAndPassword([]byte(updated.PasswordHash), []byte(" Passwd1x ")) != nil {
		t.Fatal("the stored hash must verify the password as typed, edge whitespace included")
	}
	if bcrypt.CompareHashAndPassword([]byte(updated.PasswordHash), []byte("Passwd1x")) == nil {
		t.Fatal("the stored hash must not verify the trimmed form: the reset trimmed what it hashed")
	}
}

// TestRunResetPasswordCommandRefusesADecoratedAddress pins that the command's
// own address check is the SAME rule the lookup resolves by. net/mail's
// ParseAddress — the check this replaced — accepts a display name, so
// `reset-password "Owner <owner@example.com>"` passed the CLI's own check,
// prompted for a password, and was then refused by an unmapped service
// sentinel that reached the operator as raw text.
func TestRunResetPasswordCommandRefusesADecoratedAddress(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-decorated@example.com", "StrongPass1")

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"Owner <cli-reset-decorated@example.com>"},
		"",
		func() ([]byte, error) {
			t.Fatal("the address must be refused before anything asks for a password")
			return nil, nil
		},
		io.Discard,
	)
	if err == nil || err.Error() != "invalid email address: pass the bare address, with no display name or angle brackets" {
		t.Fatalf("expected the shared address refusal, got %v", err)
	}
	if strings.Contains(err.Error(), "operator user email is invalid") {
		t.Fatalf("the raw service sentinel must not reach the operator, got %v", err)
	}
}

// TestRunResetPasswordCommandValidatesBeforeReadingStdin covers the exported
// entry point, which is otherwise reached only from main. It also pins the
// ordering that makes the piped form usable in a script: a blank address is
// rejected before anything reads stdin, so a typo does not leave the command
// blocked on input that will never be used. A whitespace-only positional
// argument is treated as absent by parseResetPasswordArgs, same as
// parseUsersDeleteArgs treats one, so this is the same usage refusal as no
// address at all.
func TestRunResetPasswordCommandValidatesBeforeReadingStdin(t *testing.T) {
	if err := RunResetPasswordCommand(db.Config{}, []string{"   "}); err == nil || err.Error() != resetUsage {
		t.Fatalf("expected usage error for a blank address, got %v", err)
	}
}

// TestResetPasswordReaderReadsPipedStdin pins the non-interactive path that
// makes the documented recovery step runnable against the shell-free runtime
// image: `docker exec -i ... reset-password <email>` with the password on
// stdin. Before it existed the command answered "secure password prompt
// requires an interactive terminal" and recovering several accounts after a
// SECRET_KEY rotation could not be scripted at all.
func TestResetPasswordReaderReadsPipedStdin(t *testing.T) {
	t.Parallel()

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() { _ = read.Close() })

	go func() {
		defer func() { _ = write.Close() }()
		_, _ = io.WriteString(write, "  StrongPass1  \n")
	}()

	password, err := resetPasswordReader(read)()
	if err != nil {
		t.Fatalf("resetPasswordReader on piped stdin: %v", err)
	}
	// Kept as typed, like the web reset form: only the line terminator goes.
	if string(password) != "  StrongPass1  " {
		t.Fatalf("password = %q, want %q (edge whitespace kept, terminator stripped)", password, "  StrongPass1  ")
	}
}

// TestResetPasswordReaderRejectsMissingStdin covers the typed-nil guard: a nil
// *os.File satisfies io.Reader, so without the explicit check it would reach
// bufio instead of returning an error.
func TestResetPasswordReaderRejectsMissingStdin(t *testing.T) {
	t.Parallel()

	if _, err := resetPasswordReader(nil)(); err == nil {
		t.Fatal("expected an error when stdin is missing")
	}
}

func TestRunResetPasswordCommandRejectsBlankEmail(t *testing.T) {
	t.Parallel()

	err := runResetPasswordCommand(db.Config{}, []string{"   "}, "", nil, io.Discard)
	if err == nil || err.Error() != resetUsage {
		t.Fatalf("expected usage error for a blank address, got %v", err)
	}
}

func TestRunResetPasswordCommandRejectsInvalidEmail(t *testing.T) {
	t.Parallel()

	err := runResetPasswordCommand(db.Config{}, []string{"not-an-email"}, "", nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "invalid email address") {
		t.Fatalf("expected invalid email error, got %v", err)
	}
}

// TestParseResetPasswordArgsRejectsNeitherAddress covers the "neither
// supplied" case: no positional email and no --id, mirroring
// parseUsersDeleteArgs's own refusal for the same shape of input.
func TestParseResetPasswordArgsRejectsNeitherAddress(t *testing.T) {
	t.Parallel()

	if _, err := parseResetPasswordArgs(nil); err == nil || err.Error() != resetUsage {
		t.Fatalf("expected usage error for no address, got %v", err)
	}
}

// TestParseResetPasswordArgsRejectsBothAddresses covers the "both supplied"
// case: a bare email and --id together are ambiguous about which one wins,
// so the command refuses rather than picking one silently.
func TestParseResetPasswordArgsRejectsBothAddresses(t *testing.T) {
	t.Parallel()

	if _, err := parseResetPasswordArgs([]string{"owner@example.com", "--id", "7"}); err == nil || err.Error() != resetUsage {
		t.Fatalf("expected usage error for both email and --id, got %v", err)
	}
}

// TestParseResetPasswordArgsRejectsMalformedInput covers the parser's other
// refusals — the command's whole contract with the operator, since a wrong
// parse here would silently reset the wrong account:
//   - an --id value parseUsersIDFlag itself rejects (missing or non-numeric)
//     propagates that error verbatim, not the generic usage string;
//   - --id given twice is ambiguous about which value wins;
//   - an unrecognized "--flag" is refused rather than silently ignored or
//     treated as a positional;
//   - a second positional argument (two bare addresses) is refused the same
//     way a second --id is.
func TestParseResetPasswordArgsRejectsMalformedInput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		args      []string
		wantUsage bool // true: exact resetUsage text; false: any non-nil error (parseUsersIDFlag's own wording)
	}{
		{name: "missing --id value", args: []string{"--id"}, wantUsage: false},
		{name: "non-numeric --id value", args: []string{"--id", "abc"}, wantUsage: false},
		{name: "duplicate --id", args: []string{"--id", "3", "--id", "4"}, wantUsage: true},
		{name: "unknown flag", args: []string{"--bogus"}, wantUsage: true},
		{name: "duplicate positional email", args: []string{"a@example.com", "b@example.com"}, wantUsage: true},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := parseResetPasswordArgs(testCase.args)
			if err == nil {
				t.Fatalf("parseResetPasswordArgs(%v): expected an error, got nil", testCase.args)
			}
			if testCase.wantUsage && err.Error() != resetUsage {
				t.Fatalf("parseResetPasswordArgs(%v) = %v, want the usage string %q", testCase.args, err, resetUsage)
			}
		})
	}
}

// TestParseResetPasswordArgsAcceptsID mirrors parseUsersDeleteArgs's --id
// parsing exactly: both "--id 7" and "--id=7" spellings, and the id must be a
// positive whole number.
func TestParseResetPasswordArgsAcceptsID(t *testing.T) {
	t.Parallel()

	opts, err := parseResetPasswordArgs([]string{"--id", "7"})
	if err != nil {
		t.Fatalf("parseResetPasswordArgs: %v", err)
	}
	if opts.userID != 7 || opts.email != "" {
		t.Fatalf("expected userID=7 and empty email, got %+v", opts)
	}

	opts, err = parseResetPasswordArgs([]string{"--id=7"})
	if err != nil {
		t.Fatalf("parseResetPasswordArgs: %v", err)
	}
	if opts.userID != 7 {
		t.Fatalf("expected userID=7 from --id=7, got %+v", opts)
	}
}

func TestRunResetPasswordCommandRequiresPasswordPrompt(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-nil-prompt@example.com", "StrongPass1")

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-nil-prompt@example.com"},
		"",
		nil,
		io.Discard,
	)
	if err == nil || err.Error() != "password prompt is required" {
		t.Fatalf("expected nil prompt error, got %v", err)
	}
}

func TestRunResetPasswordCommandRejectsEmptyPromptedPassword(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-empty-password@example.com", "StrongPass1")

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-empty-password@example.com"},
		"",
		func() ([]byte, error) { return []byte{}, nil },
		io.Discard,
	)
	if err == nil || err.Error() != "password is required" {
		t.Fatalf("expected empty password error, got %v", err)
	}
}

// TestRunResetPasswordCommandRejectsWeakPassword needs no fence armed: the
// password is validated before the fence gate now, so a weak password never
// reaches it at all.
func TestRunResetPasswordCommandRejectsWeakPassword(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-weak-password@example.com", "StrongPass1")

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-weak-password@example.com"},
		"",
		func() ([]byte, error) { return []byte("weak"), nil },
		io.Discard,
	)
	if err == nil || err.Error() != "password does not meet strength requirements (min 8 characters)" {
		t.Fatalf("expected weak password error, got %v", err)
	}
}

// TestRunResetPasswordCommandRejectsPasswordOverTheByteLimit is the CLI half of
// the too-long/weak split. Without its own arm this refusal falls through to the
// default branch and reaches the operator as the raw sentinel text, and the
// message itself would be untested — which is how a wrong string ships.
//
// The passphrase is the case the split exists for: 37 characters, so it looks
// far short of any limit, but 73 bytes, and it carries an uppercase letter, a
// lowercase letter and a digit, so length is the only rule it breaks. The
// message names bytes on purpose — unlike the owner-facing copy, an operator
// terminal is a place where a reader can count them.
func TestRunResetPasswordCommandRejectsPasswordOverTheByteLimit(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-long-password@example.com", "StrongPass1")

	passphrase := "Пароль1" + strings.Repeat("ы", 30)
	if runes, bytes := len([]rune(passphrase)), len(passphrase); runes > 72 || bytes <= 72 {
		t.Fatalf("test setup: passphrase is %d runes / %d bytes, want <= 72 runes and > 72 bytes", runes, bytes)
	}

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-long-password@example.com"},
		"",
		func() ([]byte, error) { return []byte(passphrase), nil },
		io.Discard,
	)
	if err == nil {
		t.Fatal("expected the over-limit passphrase to be refused")
	}
	if strings.HasPrefix(err.Error(), "password does not meet strength requirements") {
		t.Fatal("expected the byte-limit refusal, not the minimum-length one: the operator would be told to lengthen a password that is already too long")
	}
	if got := err.Error(); got != "password is longer than 72 bytes (bcrypt's input limit); note that non-ASCII characters take more than one byte each" {
		t.Fatalf("unexpected message for an over-limit password: %q", got)
	}

	// The account keeps its original password: a refused reset changes nothing.
	unchanged := loadCLIResetUser(t, databasePath, "cli-reset-long-password@example.com")
	if bcrypt.CompareHashAndPassword([]byte(unchanged.PasswordHash), []byte("StrongPass1")) != nil {
		t.Fatal("expected the stored password to be untouched after a refused reset")
	}
}

// TestRunResetPasswordCommandReportsMissingUser needs no fence armed: the
// target is resolved before the fence gate now, so an unknown address never
// reaches it at all.
func TestRunResetPasswordCommandReportsMissingUser(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"missing-reset-user@example.com"},
		"",
		func() ([]byte, error) { return []byte("StrongPass2"), nil },
		io.Discard,
	)
	if err == nil || !strings.Contains(err.Error(), "user missing-reset-user@example.com not found") {
		t.Fatalf("expected missing user error, got %v", err)
	}
}

// TestRunResetPasswordCommandAddressesAccountByID covers the id-addressing
// affordance this command gained to close finding DB-2: `users list`'s id is
// the only handle that reaches a legacy row an address-taking command cannot,
// so reset-password needs the same `--id` form `users delete` and
// `users set-email` already have.
func TestRunResetPasswordCommandAddressesAccountByID(t *testing.T) {
	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-by-id@example.com", "StrongPass1")
	userID := loadCLIResetUser(t, databasePath, "cli-reset-by-id@example.com").ID
	fencePath := armOperatorFence(t, databasePath)

	var output strings.Builder
	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"--id", strconv.FormatUint(uint64(userID), 10)},
		fencePath,
		func() ([]byte, error) { return []byte("EvenStronger2"), nil },
		&output,
	)
	if err != nil {
		t.Fatalf("runResetPasswordCommand by id: unexpected error: %v", err)
	}
	if !strings.Contains(output.String(), "Password reset successful") {
		t.Fatalf("expected success output, got %q", output.String())
	}

	updated := loadCLIResetUser(t, databasePath, "cli-reset-by-id@example.com")
	if bcrypt.CompareHashAndPassword([]byte(updated.PasswordHash), []byte("EvenStronger2")) != nil {
		t.Fatal("expected the id-addressed reset to update the account's password")
	}
}

// TestRunResetPasswordCommandRejectsUnknownID is the "id that does not exist"
// case: an id with no matching row must be refused by name, not treated as a
// no-op or matched against nothing. Needs no fence armed for the same reason
// TestRunResetPasswordCommandReportsMissingUser does not.
func TestRunResetPasswordCommandRejectsUnknownID(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"--id", "999"},
		"",
		func() ([]byte, error) { return []byte("EvenStronger2"), nil },
		io.Discard,
	)
	if err == nil || err.Error() != "no account carries id 999 (see ovumcy users list)" {
		t.Fatalf("expected unknown id error, got %v", err)
	}
}

// TestRunResetPasswordCommandRejectsEmailAndIDTogether is the "both supplied"
// case at the command entry point: parseResetPasswordArgs's refusal must
// actually be reached before any database work, prompt, or password policy
// check runs.
func TestRunResetPasswordCommandRejectsEmailAndIDTogether(t *testing.T) {
	t.Parallel()

	err := runResetPasswordCommand(db.Config{}, []string{"owner@example.com", "--id", "7"}, "", nil, io.Discard)
	if err == nil || err.Error() != resetUsage {
		t.Fatalf("expected usage error, got %v", err)
	}
}

// TestRunResetPasswordCommandRejectsNoAddress is the "neither supplied" case
// at the command entry point.
func TestRunResetPasswordCommandRejectsNoAddress(t *testing.T) {
	t.Parallel()

	err := runResetPasswordCommand(db.Config{}, nil, "", nil, io.Discard)
	if err == nil || err.Error() != resetUsage {
		t.Fatalf("expected usage error, got %v", err)
	}
}

// TestMapResetPasswordErrorMapsRemainingSentinels covers the arms
// mapResetPasswordError reaches only in shapes the CLI's own argument parsing
// and pre-checks otherwise avoid producing today (the default wrap is dead
// behind the switch's own exhaustive sentinels for every error the service can
// actually return) — exercised directly, so the wording is pinned regardless
// of whether today's call sites can reach it.
//
// The account-lookup arms are NOT here: they belong to
// mapOperatorUserLookupError, shared with the other account subcommands and
// covered by TestMapOperatorUserLookupErrorBranches. The one that stays is
// ErrAuthUserNotFound, which this command can produce only through
// ForceResetPasswordByID's own re-resolution of an id it already resolved —
// and it must read exactly like the resolve's own refusal, since the operator
// cannot tell which of the two fired.
func TestMapResetPasswordErrorMapsRemainingSentinels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		opts resetPasswordOptions
		want string
	}{
		{
			name: "a row deleted between the resolve and the write",
			err:  services.ErrAuthUserNotFound,
			opts: resetPasswordOptions{userID: 42},
			want: "no account carries id 42 (see ovumcy users list)",
		},
		{
			name: "reset invalid",
			err:  services.ErrAuthResetInvalid,
			want: "password is required",
		},
		{
			name: "common password",
			err:  services.ErrAuthPasswordTooCommon,
			want: "password is too common: it is on the common-password list, or contains the app name, the account's email or the instance host; choose a less predictable one",
		},
		{
			name: "unmapped error wraps with context",
			err:  errors.New("db exploded"),
			want: "reset password: db exploded",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := mapResetPasswordError(testCase.err, testCase.opts, "owner@example.com")
			if got == nil || got.Error() != testCase.want {
				t.Fatalf("mapResetPasswordError() = %v, want %q", got, testCase.want)
			}
		})
	}
}

func TestRunResetPasswordCommandWrapsPromptReadFailure(t *testing.T) {
	t.Parallel()

	databasePath := createCLIResetDatabase(t)
	createCLIResetUser(t, databasePath, "cli-reset-read-failure@example.com", "StrongPass1")

	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		[]string{"cli-reset-read-failure@example.com"},
		"",
		func() ([]byte, error) { return nil, errors.New("terminal unavailable") },
		io.Discard,
	)
	if err == nil || !strings.Contains(err.Error(), "read new password") {
		t.Fatalf("expected wrapped prompt error, got %v", err)
	}
}

// TestRunResetPasswordCommandReportsDatabaseInitFailure covers the operator
// UX when the configured database cannot be opened (e.g. a bad path/config):
// the command must surface a wrapped "database init failed" error rather than
// panic or leak a raw driver error. A directory path is an unopenable SQLite
// target on every platform.
func TestRunResetPasswordCommandReportsDatabaseInitFailure(t *testing.T) {
	err := runResetPasswordCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: t.TempDir()},
		[]string{"owner@example.com"},
		"",
		func() ([]byte, error) { return []byte("StrongPass1"), nil },
		io.Discard,
	)
	if err == nil {
		t.Fatal("expected an error when the database cannot be opened")
	}
	if !strings.Contains(err.Error(), "database init failed") {
		t.Fatalf("expected a wrapped database-init error, got %v", err)
	}
}
