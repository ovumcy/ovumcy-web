package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// This file is the operator journal's writer side: every state-changing
// subcommand records one row in the database it changed, so the server can say
// at its next start what the command line did while it was not looking. A
// read-only subcommand (users list, webhook show, a dry run, healthcheck,
// readycheck) records nothing.
//
// What a row may hold is closed on purpose: the command name, the id of the
// account it addressed, an outcome and the option NAMES it ran with. Nothing an
// operator typed as a value — an address, a password, a URL, a subject — has a
// column to land in, and recordOperatorAction takes no free-text parameter.
//
// The row is written after the command's own work, in its own statement, not in
// that work's transaction: the work runs through service methods that open their
// own transactions, and a refused or failed command has no transaction to join.
// reencrypt-fields, which writes row by row, opens its row first (openRow).
// A journal write that fails is returned to the operator after the command has
// reported what it did, never swallowed and never allowed to hide that result.

// operatorWriteFailedError marks an error that came out of a write the command
// had already decided to make (as opposed to a refusal before it). It exists
// only so the journal can tell failed from refused; its text is the wrapped
// error's own.
type operatorWriteFailedError struct{ cause error }

func (err *operatorWriteFailedError) Error() string { return err.cause.Error() }
func (err *operatorWriteFailedError) Unwrap() error { return err.cause }

func markOperatorWriteFailed(err error) error {
	if err == nil {
		return nil
	}
	return &operatorWriteFailedError{cause: err}
}

// operatorAction describes the row a command will record.
type operatorAction struct {
	command string
	// flags are option names only, in the order the command lists them.
	flags []string
	// targetBefore is the account the command addressed, resolved before it ran
	// (an erasure leaves nothing to resolve afterwards). Zero means none.
	targetBefore uint
	// accounts is where targetBefore is looked up again once the command has
	// run. An owner can delete their account while the command waits for an
	// answer; the erasure clears the id from the journal, and the row written
	// after it must not put it back.
	accounts *services.OperatorUserService
	// targetAfter resolves the account once the command has run, for the one
	// command that creates it. Used only when targetBefore is zero.
	targetAfter func() uint
	// erasesTarget marks a command whose success removes the addressed account:
	// its ok row names no account, because the erasure clears the id from the
	// journal and the row written after it must not put it back. The same holds
	// when the command refuses because the account changed or went meanwhile.
	erasesTarget bool
	// unchanged, when the command sets it to true on success, says the command
	// found nothing to change. A no-op is not an operator action, so no row is
	// written, the same suppression the notify pass applies to an empty pass.
	unchanged *bool
	// openRow, for a command that writes row by row, holds the id of the
	// "failed" row openOperatorAction wrote before its first write. The row gets
	// the real outcome at the end, and stays "failed" when the run is killed.
	openRow *uint
}

// markOperatorUnchanged tells runJournaled the command changed nothing. A nil
// pointer is a caller that does not journal.
func markOperatorUnchanged(unchanged *bool) {
	if unchanged != nil {
		*unchanged = true
	}
}

// operatorOutcomeForError maps a command's result to the journal vocabulary:
// success is ok, an error out of a write the command made is failed, and any
// other error stopped the command before it changed anything.
func operatorOutcomeForError(err error) string {
	var writeFailed *operatorWriteFailedError
	switch {
	case err == nil:
		return models.OperatorActionOutcomeOK
	case errors.As(err, &writeFailed):
		return models.OperatorActionOutcomeFailed
	default:
		return models.OperatorActionOutcomeRefused
	}
}

// runJournaled runs one state-changing command and records it. The command's
// own error comes back unchanged unless the journal write also failed, in which
// case both are reported.
func runJournaled(repo *db.OperatorActionRepository, action operatorAction, run func() error) error {
	runErr := run()
	if action.openRow != nil && *action.openRow != 0 {
		ctx, cancel := bootstrap.PassContext()
		defer cancel()
		return joinJournalError(runErr, repo.Settle(ctx, *action.openRow, operatorOutcomeForError(runErr), time.Now()))
	}
	if runErr == nil && action.unchanged != nil && *action.unchanged {
		return nil
	}
	target := uint(0)
	switch {
	case action.targetBefore != 0 && action.accounts != nil:
		target = operatorTargetByHandle(action.accounts, action.targetBefore, "")
	case action.targetBefore == 0 && action.targetAfter != nil:
		target = action.targetAfter()
	}
	outcome := operatorOutcomeForError(runErr)
	if action.erasesTarget && (outcome == models.OperatorActionOutcomeOK || errors.Is(runErr, models.ErrShownAccountChanged)) {
		target = 0
	}
	return joinJournalError(runErr, recordOperatorAction(repo, action, target, outcome))
}

// openOperatorAction writes the row of a command that is about to make its first
// write. An error must stop the command before that write.
func openOperatorAction(ctx context.Context, repo *db.OperatorActionRepository, action operatorAction) error {
	id, err := repo.Open(ctx, models.OperatorAction{
		OccurredAt: time.Now(),
		Command:    action.command,
		Outcome:    models.OperatorActionOutcomeFailed,
		Flags:      strings.Join(action.flags, " "),
	})
	if err != nil {
		return fmt.Errorf("the operator journal could not be written: %w", err)
	}
	*action.openRow = id
	return nil
}

// recordOperatorAction appends the row. The time is the moment of the record,
// which is when the command finished.
func recordOperatorAction(repo *db.OperatorActionRepository, action operatorAction, target uint, outcome string) error {
	row := models.OperatorAction{
		OccurredAt: time.Now().UTC(),
		Command:    action.command,
		Outcome:    outcome,
		Flags:      strings.Join(action.flags, " "),
	}
	if target != 0 {
		row.TargetUserID = &target
	}
	ctx, cancel := bootstrap.PassContext()
	defer cancel()
	return repo.Record(ctx, row)
}

// joinJournalError is what the operator sees when the journal write failed: the
// command's result stays first, and the missing record is named after it. The
// exit is non-zero either way, so a script cannot take an unrecorded action for
// a recorded one.
func joinJournalError(runErr error, journalErr error) error {
	if journalErr == nil {
		return runErr
	}
	if runErr == nil {
		return fmt.Errorf("the command completed, but the operator journal could not be written: %w", journalErr)
	}
	return fmt.Errorf("%w (and the operator journal could not be written: %v)", runErr, journalErr)
}

// operatorTargetByHandle resolves the account a command addresses, by id or by
// an already normalized address, for the journal only. A handle that names no
// account, or an address several accounts share, journals no target.
func operatorTargetByHandle(service *services.OperatorUserService, userID uint, normalizedEmail string) uint {
	if userID == 0 && normalizedEmail == "" {
		return 0
	}
	target, err := resolveOperatorUser(service, userID, normalizedEmail)
	if err != nil {
		return 0
	}
	return target.ID
}

// operatorFlagNames keeps the names of the options that are set, in the order
// given. A name never carries a value.
func operatorFlagNames(candidates ...operatorFlag) []string {
	names := []string{}
	for _, candidate := range candidates {
		if candidate.set {
			names = append(names, candidate.name)
		}
	}
	return names
}

type operatorFlag struct {
	name string
	set  bool
}
