package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func validLinkOIDCIdentityConfig() security.OIDCConfig {
	return security.OIDCConfig{
		Enabled:      true,
		IssuerURL:    "https://idp.example.com",
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		RedirectURL:  "https://app.example.com/auth/oidc/callback",
	}
}

func createCLILinkOIDCUser(t *testing.T, databasePath string, email string) models.User {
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

	user := models.User{
		Email:               strings.ToLower(strings.TrimSpace(email)),
		LocalAuthEnabled:    true,
		Role:                models.RoleOwner,
		OnboardingCompleted: true,
		CycleLength:         28,
		PeriodLength:        5,
		AutoPeriodFill:      true,
		CreatedAt:           time.Now().UTC(),
	}
	if err := database.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func loadCLILinkedOIDCIdentity(t *testing.T, databasePath string, userID uint) (models.OIDCIdentity, bool) {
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

	var identity models.OIDCIdentity
	result := database.Where("user_id = ?", userID).First(&identity)
	if result.Error != nil {
		return models.OIDCIdentity{}, false
	}
	return identity, true
}

// TestRunLinkOIDCIdentityCommandLinksByID pins (d)'s positive half: the CLI
// command addresses the account by --id (the same addressing reset-password
// gained in PR #699) and persists exactly the (issuer, subject) binding the
// settings step-up and the (now closed) public route would have created.
func TestRunLinkOIDCIdentityCommandLinksByID(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-id.db")
	user := createCLILinkOIDCUser(t, databasePath, "cli-link-by-id@example.com")

	var output bytes.Buffer
	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		validLinkOIDCIdentityConfig(), armOperatorFence(t, databasePath),
		[]string{"--id", strconv.FormatUint(uint64(user.ID), 10), "--issuer", "https://idp.example.com", "--subject", "cli-linked-subject"},
		&output,
	)
	if err != nil {
		t.Fatalf("runLinkOIDCIdentityCommand returned error: %v", err)
	}
	if !strings.Contains(output.String(), "Linked OIDC identity") {
		t.Fatalf("expected confirmation output, got %q", output.String())
	}

	identity, found := loadCLILinkedOIDCIdentity(t, databasePath, user.ID)
	if !found {
		t.Fatal("expected an oidc_identities row for the account")
	}
	if identity.Issuer != "https://idp.example.com" || identity.Subject != "cli-linked-subject" {
		t.Fatalf("unexpected persisted identity: %+v", identity)
	}

	// A link is an identity change: the command revokes every session the
	// account had open, and says so.
	if got := loadCLIAuthSessionVersion(t, databasePath, user.ID); got != user.AuthSessionVersion+1 {
		t.Fatalf("expected the link to bump the session version from %d to %d, got %d", user.AuthSessionVersion, user.AuthSessionVersion+1, got)
	}
	if !strings.Contains(output.String(), "signs out every session") {
		t.Fatalf("expected the output to say existing sessions were signed out, got %q", output.String())
	}
}

func loadCLIAuthSessionVersion(t *testing.T, databasePath string, userID uint) int {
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
		t.Fatalf("load user %d: %v", userID, err)
	}
	return user.AuthSessionVersion
}

// TestRunLinkOIDCIdentityCommandRefusesUnknownID pins (d)'s negative half: an
// id that names no account is refused with a message pointing at `users list`,
// never a silent no-op.
func TestRunLinkOIDCIdentityCommandRefusesUnknownID(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-bad-id.db")
	// Force migrations without creating any account.
	createCLILinkOIDCDatabase(t, databasePath)

	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		validLinkOIDCIdentityConfig(), "",
		[]string{"--id", "999999", "--issuer", "https://idp.example.com", "--subject", "cli-linked-subject"},
		nil,
	)
	if err == nil {
		t.Fatal("expected an error for an unknown account id")
	}
	if !strings.Contains(err.Error(), "999999") {
		t.Fatalf("expected the error to name the unresolved id, got %v", err)
	}
}

func createCLILinkOIDCDatabase(t *testing.T, databasePath string) {
	t.Helper()
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	_ = sqlDB.Close()
}

// TestRunLinkOIDCIdentityCommandRefusesWhenOIDCDisabled pins that the command
// cannot mint a binding a real sign-in could never reach: with OIDC disabled
// on the resolved config, it refuses before ever touching the database.
func TestRunLinkOIDCIdentityCommandRefusesWhenOIDCDisabled(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-disabled.db")
	user := createCLILinkOIDCUser(t, databasePath, "cli-link-disabled@example.com")

	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		security.OIDCConfig{Enabled: false}, "",
		[]string{"--id", strconv.FormatUint(uint64(user.ID), 10), "--issuer", "https://idp.example.com", "--subject", "cli-linked-subject"},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "OIDC is not enabled") {
		t.Fatalf("expected an OIDC-disabled refusal, got %v", err)
	}
	if _, found := loadCLILinkedOIDCIdentity(t, databasePath, user.ID); found {
		t.Fatal("did not expect any identity to be persisted while OIDC is disabled")
	}
}

// TestRunLinkOIDCIdentityCommandRefusesAnIssuerMismatch guards the likeliest
// operator typo: an issuer that does not match OIDC_ISSUER_URL would create a
// row no future sign-in could ever match (the login path resolves by the
// EXACT issuer string the ID token carries).
func TestRunLinkOIDCIdentityCommandRefusesAnIssuerMismatch(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-issuer-mismatch.db")
	user := createCLILinkOIDCUser(t, databasePath, "cli-link-mismatch@example.com")

	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		validLinkOIDCIdentityConfig(), "",
		[]string{"--id", strconv.FormatUint(uint64(user.ID), 10), "--issuer", "https://not-the-configured-issuer.example", "--subject", "cli-linked-subject"},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "does not match the configured OIDC_ISSUER_URL") {
		t.Fatalf("expected an issuer-mismatch refusal, got %v", err)
	}
	if _, found := loadCLILinkedOIDCIdentity(t, databasePath, user.ID); found {
		t.Fatal("did not expect any identity to be persisted on an issuer mismatch")
	}
}

func TestParseLinkOIDCIdentityArgsUsageErrors(t *testing.T) {
	t.Parallel()

	cases := [][]string{
		nil,                   // no address at all
		{"owner@example.com"}, // missing --issuer/--subject
		{"owner@example.com", "--issuer", "https://idp.example.com"},                                  // missing --subject
		{"--id", "1", "owner@example.com", "--issuer", "https://idp.example.com", "--subject", "sub"}, // both address forms
		{"--issuer", "https://idp.example.com", "--subject", "sub"},                                   // no address at all
		{"--id", "1", "--id", "2", "--issuer", "https://idp.example.com", "--subject", "sub"},         // duplicate --id
		{"--id", "abc", "--issuer", "https://idp.example.com", "--subject", "sub"},                    // non-numeric --id
		{"owner@example.com", "--issuer", "a", "--issuer", "b", "--subject", "sub"},                   // duplicate --issuer
		{"owner@example.com", "--issuer", "a", "--subject", "b", "--subject", "c"},                    // duplicate --subject
		{"owner@example.com", "--issuer", "https://idp.example.com", "--subject"},                     // --subject missing its value
		{"owner@example.com", "--issuer", "https://idp.example.com", "--subject", ""},                 // --subject blank value
		{"owner@example.com", "--issuer="},                                                            // --issuer= with nothing after it
		{"owner@example.com", "--bogus-flag"},                                                         // unknown flag
		{"owner@example.com", "second@example.com", "--issuer", "a", "--subject", "b"},                // two positional addresses
	}
	for _, args := range cases {
		if _, err := parseLinkOIDCIdentityArgs(args); err == nil {
			t.Fatalf("expected a usage error for args %#v", args)
		}
	}
}

// TestParseLinkOIDCIdentityArgsSkipsBlankArgsAndAcceptsBothFlagForms pins the
// two things TestParseLinkOIDCIdentityArgsUsageErrors cannot: that a stray
// blank argument (a shell-quoting artifact) is skipped rather than treated as
// an empty positional address, and that `--name=value` and `--name value` are
// both accepted for --issuer and --subject.
func TestParseLinkOIDCIdentityArgsSkipsBlankArgsAndAcceptsBothFlagForms(t *testing.T) {
	t.Parallel()

	opts, err := parseLinkOIDCIdentityArgs([]string{"", "owner@example.com", "--issuer=https://idp.example.com", "", "--subject", "sub-1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.email != "owner@example.com" || opts.issuer != "https://idp.example.com" || opts.subject != "sub-1" {
		t.Fatalf("unexpected parsed options: %+v", opts)
	}
}

func TestParseLinkOIDCIdentityStringFlagBranches(t *testing.T) {
	t.Parallel()

	if _, _, err := parseLinkOIDCIdentityStringFlag([]string{"--issuer"}, 0, "--issuer", linkOIDCIdentityUsage); err == nil {
		t.Fatal("expected an error when the space-separated form has no following value")
	}
	if _, _, err := parseLinkOIDCIdentityStringFlag([]string{"--issuer", ""}, 0, "--issuer", linkOIDCIdentityUsage); err == nil {
		t.Fatal("expected an error when the space-separated value is blank")
	}
	if _, _, err := parseLinkOIDCIdentityStringFlag([]string{"--issuer="}, 0, "--issuer", linkOIDCIdentityUsage); err == nil {
		t.Fatal("expected an error when the --name= form carries nothing after the equals sign")
	}
	value, consumed, err := parseLinkOIDCIdentityStringFlag([]string{"--issuer=https://idp.example.com"}, 0, "--issuer", linkOIDCIdentityUsage)
	if err != nil || value != "https://idp.example.com" || consumed != 0 {
		t.Fatalf("unexpected --name=value result: value=%q consumed=%d err=%v", value, consumed, err)
	}
}

// TestMapLinkOIDCIdentityLinkErrorBranches is the ConfirmAndLinkIdentity-side
// counterpart of the lookup-error test above.
func TestMapLinkOIDCIdentityLinkErrorBranches(t *testing.T) {
	t.Parallel()

	if err := mapLinkOIDCIdentityLinkError(services.ErrOIDCDisabled); err == nil || !strings.Contains(err.Error(), "OIDC is not enabled") {
		t.Fatalf("expected an OIDC-disabled refusal, got %v", err)
	}
	if err := mapLinkOIDCIdentityLinkError(services.ErrOIDCLinkFailed); err == nil || !strings.Contains(err.Error(), "already linked to a different account") {
		t.Fatalf("expected a cross-user-claim refusal, got %v", err)
	}
	if err := mapLinkOIDCIdentityLinkError(services.ErrOIDCAccountUnavailable); err == nil || !strings.Contains(err.Error(), "unsupported role") {
		t.Fatalf("expected a cross-user-claim refusal naming the unsupported holder, got %v", err)
	}
	if err := mapLinkOIDCIdentityLinkError(services.ErrAuthSessionVersionChanged); err == nil || !strings.Contains(err.Error(), "nothing was linked") {
		t.Fatalf("expected a retry refusal for a concurrent revocation, got %v", err)
	}
	if err := mapLinkOIDCIdentityLinkError(services.ErrOIDCIdentityResolveFailed); err == nil || !strings.Contains(err.Error(), "link oidc identity") {
		t.Fatalf("expected the generic fallback for a storage failure, got %v", err)
	}
}

// TestRunLinkOIDCIdentityCommandLinksByEmail is the email-addressed sibling of
// TestRunLinkOIDCIdentityCommandLinksByID: both addressing forms reach
// ConfirmAndLinkIdentity through resolveOperatorUser.
func TestRunLinkOIDCIdentityCommandLinksByEmail(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-email.db")
	createCLILinkOIDCUser(t, databasePath, "cli-link-by-email@example.com")

	var output bytes.Buffer
	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		validLinkOIDCIdentityConfig(), armOperatorFence(t, databasePath),
		[]string{"cli-link-by-email@example.com", "--issuer", "https://idp.example.com", "--subject", "cli-linked-by-email"},
		&output,
	)
	if err != nil {
		t.Fatalf("runLinkOIDCIdentityCommand returned error: %v", err)
	}
	if !strings.Contains(output.String(), "cli-link-by-email@example.com") {
		t.Fatalf("expected confirmation output naming the account, got %q", output.String())
	}
}

// TestRunLinkOIDCIdentityCommandRefusesAMalformedEmail exercises the
// mail.ParseAddress guard directly: a positional argument that is not a valid
// address is refused before anything touches the database.
func TestRunLinkOIDCIdentityCommandRefusesAMalformedEmail(t *testing.T) {
	t.Parallel()

	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "unused.db")},
		validLinkOIDCIdentityConfig(), "",
		[]string{"not-an-email-address", "--issuer", "https://idp.example.com", "--subject", "sub"},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "invalid email address") {
		t.Fatalf("expected an invalid-email refusal, got %v", err)
	}
}

// TestRunLinkOIDCIdentityCommandRefusesInvalidDatabaseConfig covers the first
// db.OpenDatabase failure arm.
func TestRunLinkOIDCIdentityCommandRefusesInvalidDatabaseConfig(t *testing.T) {
	t.Parallel()

	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: "bogus"},
		validLinkOIDCIdentityConfig(), "",
		[]string{"--id", "1", "--issuer", "https://idp.example.com", "--subject", "sub"},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "database init failed") {
		t.Fatalf("expected a database-init refusal, got %v", err)
	}
}

// failingLinkOIDCUserRepository fails the one read the id lookup performs and
// panics on any other, so the test also proves the command stops there. The
// embedded nil interface is deliberate: a call the test did not expect is a
// nil dereference, not a silent pass.
type failingLinkOIDCUserRepository struct {
	linkOIDCUserRepository
	err error
}

func (repo failingLinkOIDCUserRepository) FindByIDOptional(context.Context, uint) (models.User, bool, error) {
	return models.User{}, false, repo.err
}

// TestLinkOIDCIdentityReportsAGenericLookupFailure drives a storage error —
// injected through a failing user repository — through
// mapOperatorUserLookupError's default arm: the id lookup fails for reasons
// that are not "not found", and the command must say so rather than misreport
// it as an unknown id.
func TestLinkOIDCIdentityReportsAGenericLookupFailure(t *testing.T) {
	t.Parallel()

	storageErr := errors.New("storage unavailable")
	opts, err := parseLinkOIDCIdentityArgs([]string{"--id", "7", "--issuer", "https://idp.example.com", "--subject", "sub"})
	if err != nil {
		t.Fatalf("parse args: %v", err)
	}

	err = linkOIDCIdentity(
		linkOIDCRepositories{Users: failingLinkOIDCUserRepository{err: storageErr}},
		security.NewOIDCClient(validLinkOIDCIdentityConfig()),
		"", nil, opts, "", "https://idp.example.com", nil,
	)
	if err == nil || !strings.Contains(err.Error(), "look up account") {
		t.Fatalf("expected the generic lookup-failure wording, got %v", err)
	}
	if !errors.Is(err, services.ErrOperatorUserLookupFailed) {
		t.Fatalf("expected the refusal to wrap the lookup-failure sentinel, got %v", err)
	}
	if strings.Contains(err.Error(), "no account") || strings.Contains(err.Error(), "not found") {
		t.Fatalf("a storage failure must not read as an unknown id, got %v", err)
	}
}

// A link the database refused to write is reported with its cause. "Already
// linked to a different account" would send the operator looking for an account
// that does not exist.
func TestRunLinkOIDCIdentityCommandReportsWhyTheWriteFailed(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-write-fault.db")
	createCLILinkOIDCUser(t, databasePath, "cli-link-fault@example.com")
	fencePath := armOperatorFence(t, databasePath)
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
	database, err := db.OpenDatabase(config)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := database.Exec("CREATE TRIGGER refuse_links BEFORE INSERT ON oidc_identities BEGIN SELECT RAISE(ABORT, 'made-up write failure'); END").Error; err != nil {
		t.Fatalf("arm the write failure: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	err = runLinkOIDCIdentityCommand(config, validLinkOIDCIdentityConfig(), fencePath,
		[]string{"cli-link-fault@example.com", "--issuer", "https://idp.example.com", "--subject", "sub"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "made-up write failure") {
		t.Fatalf("error = %v, want it to carry the database's own reason", err)
	}
	if strings.Contains(err.Error(), "already linked") {
		t.Fatalf("a failed write is reported as a pair another account holds: %v", err)
	}
}

// TestRunLinkOIDCIdentityCommandSucceedsWithNoCapturedOutput covers the
// output==nil branch: RunLinkOIDCIdentityCommand's real callers pass
// os.Stdout, but runLinkOIDCIdentityCommand's own nil-safety (mirroring
// runResetPasswordCommand's) has to hold on a genuinely successful run, not
// only on the early-refusal paths the other tests pass nil through.
func TestRunLinkOIDCIdentityCommandSucceedsWithNoCapturedOutput(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-nil-output.db")
	user := createCLILinkOIDCUser(t, databasePath, "cli-link-nil-output@example.com")

	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		validLinkOIDCIdentityConfig(), armOperatorFence(t, databasePath),
		[]string{"--id", strconv.FormatUint(uint64(user.ID), 10), "--issuer", "https://idp.example.com", "--subject", "cli-linked-nil-output"},
		nil,
	)
	if err != nil {
		t.Fatalf("runLinkOIDCIdentityCommand returned error: %v", err)
	}
	if _, found := loadCLILinkedOIDCIdentity(t, databasePath, user.ID); !found {
		t.Fatal("expected the identity to be persisted even with no captured output")
	}
}

// TestRunLinkOIDCIdentityCommandRefusesACrossUserClaim drives a REAL
// ConfirmAndLinkIdentity failure: the same (issuer, subject) pair, already
// linked to one account, cannot be linked to a second one by a later
// invocation of this command.
func TestRunLinkOIDCIdentityCommandRefusesACrossUserClaim(t *testing.T) {
	t.Parallel()

	databasePath := filepath.Join(t.TempDir(), "cli-link-oidc-cross-user.db")
	firstUser := createCLILinkOIDCUser(t, databasePath, "cli-link-cross-user-first@example.com")
	secondUser := createCLILinkOIDCUser(t, databasePath, "cli-link-cross-user-second@example.com")
	fencePath := armOperatorFence(t, databasePath)

	if err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		validLinkOIDCIdentityConfig(), fencePath,
		[]string{"--id", strconv.FormatUint(uint64(firstUser.ID), 10), "--issuer", "https://idp.example.com", "--subject", "shared-subject"},
		nil,
	); err != nil {
		t.Fatalf("expected the first link to succeed, got %v", err)
	}

	err := runLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath},
		validLinkOIDCIdentityConfig(), fencePath,
		[]string{"--id", strconv.FormatUint(uint64(secondUser.ID), 10), "--issuer", "https://idp.example.com", "--subject", "shared-subject"},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "already linked to a different account") {
		t.Fatalf("expected a cross-user-claim refusal, got %v", err)
	}
	if identity, found := loadCLILinkedOIDCIdentity(t, databasePath, secondUser.ID); found {
		t.Fatalf("did not expect the second account to gain a binding, got %+v", identity)
	}
}

// TestRunLinkOIDCIdentityCommandExportedWrapperUsesStdout mirrors
// TestRunResetPasswordCommandUpdatesPasswordFromSecurePromptWithoutLeakingPlaintext's
// coverage of RunResetPasswordCommand: the exported entry point is a thin
// os.Stdout wrapper that no test otherwise calls, since every other test
// here reaches straight for the unexported function to control output
// capture.
func TestRunLinkOIDCIdentityCommandExportedWrapperUsesStdout(t *testing.T) {
	t.Parallel()

	err := RunLinkOIDCIdentityCommand(
		db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "unused.db")},
		validLinkOIDCIdentityConfig(),
		nil,
	)
	if err == nil {
		t.Fatal("expected a usage error for empty args")
	}
}
