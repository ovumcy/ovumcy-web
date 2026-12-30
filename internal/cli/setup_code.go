package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const setupCodeUsage = "usage: ovumcy setup-code"

// RunSetupCodeCommand is `ovumcy setup-code`: it prints the code that the web
// sign-up asks for while the server holds no account. It writes nothing, so it
// leaves no journal row, and the code reaches standard output alone.
func RunSetupCodeCommand(databaseConfig db.Config, mode services.RegistrationMode, secretKey string, args []string) error {
	return runSetupCodeCommand(databaseConfig, calendarFeedFencePath(), mode, secretKey, args, os.Stdout)
}

func runSetupCodeCommand(databaseConfig db.Config, fencePath string, mode services.RegistrationMode, secretKey string, args []string, output io.Writer) error {
	if len(args) != 0 {
		return errors.New(setupCodeUsage)
	}
	if mode != services.RegistrationModeFirstOwner {
		return fmt.Errorf("no setup code is needed: under REGISTRATION_MODE=%s the sign-up page does not ask for one", mode)
	}
	// Ahead of the question below, which opens the database and so creates it.
	if err := db.RequireExistingSQLiteFile(databaseConfig); err != nil {
		return err
	}
	// Asked before the open below, which migrates.
	pending, err := db.MigrationsPending(databaseConfig)
	if err != nil {
		return fmt.Errorf("database init failed: %w; start the server once, then run this command again", err)
	}
	if pending {
		return errors.New("the server of this release has not started on this database yet: start it, then run this command again")
	}
	repositories, _, closeDatabase, err := openOperatorRepositories(databaseConfig, fencePath)
	if err != nil {
		return err
	}
	defer closeDatabase()

	ctx, cancel := bootstrap.PassContext()
	defer cancel()
	accounts, err := repositories.Users.CountUsers(ctx)
	if err != nil {
		// codecov:ignore:start -- defensive: the open above has just checked the index
		// on users, so a missing or renamed table ends there and never reaches the count.
		return fmt.Errorf("check whether an account exists: %w", err)
	} // codecov:ignore:end
	if accounts != 0 {
		return errors.New("no setup code is needed: this server already has an account. Add another one with `ovumcy users create <email>`")
	}

	// A command that runs under another key than the server would print a code
	// the sign-up page refuses.
	epoch, err := security.CalendarFeedKeyEpoch([]byte(secretKey))
	if err != nil {
		return err
	}
	stored, _, err := repositories.AppState.Get(ctx, models.AppStateKeyCalendarFeedKeyEpoch)
	if err != nil {
		return fmt.Errorf("read the server's key epoch: %w", err)
	}
	if stored != epoch {
		return errors.New("the server has not started with this SECRET_KEY: start it with the same key, then run this command again")
	}

	code, err := security.SetupCode([]byte(secretKey))
	if err != nil {
		return err // codecov:ignore -- the epoch above already refused an empty key
	}
	_, err = fmt.Fprintln(output, code)
	return err
}
