package cli

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// unreadableAccounts answers every account lookup with a database failure.
type unreadableAccounts struct {
	services.OperatorUserRepository
}

var errMadeUpLookup = errors.New("made-up read failure")

func (unreadableAccounts) FindAllByNormalizedEmail(context.Context, string) ([]models.User, error) {
	return nil, errMadeUpLookup
}

func (unreadableAccounts) FindByIDOptional(context.Context, uint) (models.User, bool, error) {
	return models.User{}, false, errMadeUpLookup
}

// A failed lookup is not "no such account". Before the command runs it stops
// the command, whose change would otherwise be recorded without the account;
// after an account was created it is reported beside the row that lacks it.
func TestAFailedAccountLookupIsReportedAndNotJournaledAsNoAccount(t *testing.T) {
	t.Parallel()

	unreadable := services.NewOperatorUserService(unreadableAccounts{}, nil)
	for _, testCase := range []struct {
		name    string
		action  operatorAction
		runs    bool
		outcome string
		flags   string
		says    string
	}{
		{"deletion by address", usersDeleteJournalAction(unreadable, []string{"someone@example.com"}), false, models.OperatorActionOutcomeRefused, "", "nothing was changed"},
		{"deletion by id", usersDeleteJournalAction(unreadable, []string{"--id", "7"}), false, models.OperatorActionOutcomeRefused, "--id", "nothing was changed"},
		{"webhook change", webhookSetJournalAction(unreadable, webhookSetOptions{email: "someone@example.com", clearURL: true}), false, models.OperatorActionOutcomeRefused, "--clear-url", "nothing was changed"},
		{"creation", usersCreateJournalAction(unreadable, []string{"someone@example.com"}), true, models.OperatorActionOutcomeOK, "", "the command completed, but its row in the operator journal names no account"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			databasePath := createCLIUsersDatabase(t)
			ran := false
			err := runJournaled(operatorJournalOf(t, databasePath), testCase.action, func() error {
				ran = true
				return nil
			})

			if ran != testCase.runs {
				t.Errorf("the command ran = %v, want %v", ran, testCase.runs)
			}
			if err == nil || !strings.Contains(err.Error(), testCase.says) || !strings.Contains(err.Error(), errMadeUpLookup.Error()) {
				t.Errorf("error = %v, want %q with the cause", err, testCase.says)
			}
			assertJournalRow(t, onlyJournalRow(t, databasePath), testCase.action.command, 0, testCase.outcome, testCase.flags)
		})
	}
}

// The two commands that build their action themselves, run whole against an
// account row the database cannot read back.
func TestResetAndProviderLinkStopWhenTheirAccountCannotBeRead(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		command string
		flags   string
		run     func(config db.Config, fencePath string) error
	}{
		{"reset-password", "", func(config db.Config, fencePath string) error {
			return runResetPasswordCommand(config, []string{"unreadable@example.com"}, fencePath, func() ([]byte, error) {
				return nil, errors.New("the command went on to ask for a password")
			}, io.Discard)
		}},
		{"link-oidc-identity", "--issuer --subject", func(config db.Config, fencePath string) error {
			return runLinkOIDCIdentityCommand(config, validLinkOIDCIdentityConfig(), fencePath,
				[]string{"unreadable@example.com", "--issuer", "https://idp.example.com", "--subject", "made up"}, io.Discard)
		}},
	} {
		t.Run(testCase.command, func(t *testing.T) {
			t.Parallel()

			databasePath := createCLIUsersDatabase(t)
			createCLIUsersUser(t, databasePath, "unreadable@example.com", "", models.RoleOwner, true, time.Now().UTC())
			execOnDatabase(t, databasePath, `UPDATE users SET auth_session_version = 'no number'`)

			err := testCase.run(sqliteConfig(databasePath), filepath.Join(t.TempDir(), "fence"))
			if err == nil || !strings.HasPrefix(err.Error(), "nothing was changed: look up account: ") {
				t.Errorf("error = %v, want the refusal with the cause of the failed lookup", err)
			}
			assertJournalRow(t, onlyJournalRow(t, databasePath), testCase.command, 0, models.OperatorActionOutcomeRefused, testCase.flags)
		})
	}
}

// A command that failed itself keeps its own error first.
func TestAFailedAccountLookupDoesNotHideTheCommandsOwnError(t *testing.T) {
	t.Parallel()

	action := usersCreateJournalAction(services.NewOperatorUserService(unreadableAccounts{}, nil), []string{"someone@example.com"})
	refused := errors.New("the address is taken")
	err := runJournaled(operatorJournalOf(t, createCLIUsersDatabase(t)), action, func() error { return refused })
	if !errors.Is(err, refused) || !strings.HasPrefix(err.Error(), refused.Error()) || !strings.Contains(err.Error(), errMadeUpLookup.Error()) {
		t.Fatalf("error = %v, want the command's own first and the lookup's after it", err)
	}
}

// An address that names no account, or several, is an answer: the command runs
// and says so itself, and its row names none.
func TestAnAddressWithoutOneAccountStillRunsTheCommand(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	first := createCLIUsersUser(t, databasePath, "shared@example.com", "", models.RoleOwner, true, time.Now().UTC())
	second := createCLIUsersUser(t, databasePath, "other@example.com", "", models.RoleOwner, true, time.Now().UTC())
	shared := services.NewOperatorUserService(sharedAddress{accounts: []models.User{first, second}}, nil)
	for name, service := range map[string]*services.OperatorUserService{
		"nobody": mustCLIUsersService(t, databasePath), "two accounts": shared,
	} {
		ran := false
		err := runJournaled(operatorJournalOf(t, databasePath), usersDeleteJournalAction(service, []string{"nobody@example.com"}), func() error {
			ran = true
			return nil
		})
		if err != nil || !ran {
			t.Errorf("%s: ran = %v, error = %v, want the command to run", name, ran, err)
		}
	}
	rows := readOperatorJournal(t, databasePath)
	if len(rows) != 2 {
		t.Fatalf("the journal holds %d rows, want one for each command", len(rows))
	}
	for _, row := range rows {
		assertJournalRow(t, row, "users delete", 0, models.OperatorActionOutcomeOK, "")
	}
}

// sharedAddress finds the same accounts behind every address.
type sharedAddress struct {
	services.OperatorUserRepository
	accounts []models.User
}

func (shared sharedAddress) FindAllByNormalizedEmail(context.Context, string) ([]models.User, error) {
	return shared.accounts, nil
}

func operatorJournalOf(t *testing.T, databasePath string) *db.OperatorActionRepository {
	t.Helper()

	database, err := db.OpenDatabase(sqliteConfig(databasePath))
	if err != nil {
		t.Fatalf("open the journal: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db.NewOperatorActionRepository(database)
}
