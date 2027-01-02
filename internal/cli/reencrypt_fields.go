package cli

import (
	"context"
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

// PreviousSecretKey is SECRET_KEY_PREVIOUS as a command receives it: it reads
// stored fields not yet re-encrypted and seals nothing. Empty is no previous
// key.
type PreviousSecretKey string

func previousKeyBytes(previous []PreviousSecretKey) []byte {
	if len(previous) == 0 {
		return nil
	}
	return []byte(previous[0])
}

// journaledFieldStore opens the journal row before the first rewrite, so that a
// run killed half way leaves a "failed" row.
type journaledFieldStore struct {
	services.FieldCiphertextStore
	openRow func(ctx context.Context) error
	opened  bool
}

func (store *journaledFieldStore) ReplaceFieldCiphertextCAS(ctx context.Context, column string, row models.FieldCiphertextRow, newValue string) (bool, error) {
	if !store.opened {
		if err := store.openRow(ctx); err != nil {
			return false, err
		}
		store.opened = true
	}
	return store.FieldCiphertextStore.ReplaceFieldCiphertextCAS(ctx, column, row, newValue)
}

const reencryptFieldsUsage = "usage: ovumcy reencrypt-fields"

// RunReencryptFieldsCommand is `ovumcy reencrypt-fields`: it seals every stored
// field (two-factor secrets, webhook addresses, provider-logout hints) under
// the current key. Its report holds counts only; the rebinder, which it runs
// when a previous key is set, also logs the owner id of a value it converts or
// refuses as copied or moved.
func RunReencryptFieldsCommand(databaseConfig db.Config, secretKey string, previousSecretKey string, args []string) error {
	return runReencryptFieldsCommand(databaseConfig, calendarFeedFencePath(), secretKey, previousSecretKey, args, os.Stdout)
}

func runReencryptFieldsCommand(databaseConfig db.Config, fencePath string, secretKey string, previousSecretKey string, args []string, output io.Writer) error {
	if len(args) != 0 {
		return errors.New(reencryptFieldsUsage)
	}
	if err := db.RequireExistingSQLiteFile(databaseConfig); err != nil {
		return err
	}
	// Asked before the open below, which migrates. This refusal leaves no journal
	// row: the older schema may have no journal.
	pending, err := db.MigrationsPending(databaseConfig)
	if err != nil {
		return fmt.Errorf("database init failed: %w", err)
	}
	if pending {
		return errors.New("nothing was changed: the database still has the schema of an older release, so no server of this release has started on it. Update the server to this release, start it, then run this command again")
	}
	repositories, _, closeDatabase, err := openOperatorRepositories(databaseConfig, fencePath)
	if err != nil {
		return err
	}
	defer closeDatabase()

	ctx, cancel := bootstrap.PassContext()
	defer cancel()
	action := operatorAction{command: "reencrypt-fields", unchanged: new(bool), openRow: new(uint)}
	return runJournaled(repositories.OperatorActions, action, func() error {
		return reencryptStoredFields(ctx, repositories, action, []byte(secretKey), []byte(previousSecretKey), output)
	})
}

// reencryptStoredFields is the journaled part of the command: it rewrites the
// fields, reports the counts and says whether the previous key can go.
func reencryptStoredFields(ctx context.Context, repositories *db.Repositories, action operatorAction, secretKey []byte, previousSecretKey []byte, output io.Writer) error {
	if err := confirmServerStartedWithKey(ctx, repositories.AppState, secretKey); err != nil {
		return err
	}
	store := &journaledFieldStore{FieldCiphertextStore: repositories.FieldCiphertexts, openRow: func(ctx context.Context) error {
		return openOperatorAction(ctx, repositories.OperatorActions, action)
	}}
	rewritten, err := convertUnboundPreviousKeyValues(ctx, store, secretKey, previousSecretKey, output)
	if err != nil {
		return markOperatorWriteFailed(err)
	}
	reencryptor := services.NewFieldCiphertextReencryptor(store, secretKey).
		WithPreviousSecretKey(previousSecretKey)
	outcomes, runErr := reencryptor.Run(ctx)
	unopened, pending := 0, 0
	for _, outcome := range outcomes {
		rewritten += outcome.Rewritten
		unopened += outcome.Unopened
		pending += outcome.Pending()
		_, _ = fmt.Fprintf(output, "%s: %d rewritten, %d already under the current key, %d left untouched (no configured key opens them, or they were copied or moved), %d changed during the run\n",
			outcome.Column, outcome.Rewritten, outcome.AlreadyCurrent, outcome.Unopened, outcome.Raced)
	}
	if runErr != nil {
		return markOperatorWriteFailed(runErr)
	}
	failure := reportPreviousKeyNeed(ctx, repositories, secretKey, previousSecretKey, unopened, output)
	if failure == nil && pending > 0 {
		failure = fmt.Errorf("%d stored field(s) could not be rewritten; run this again, and see \"Secret Handling and Rotation\" in docs/self-hosted.md", pending)
	}
	// Once a field was rewritten, the journal must say "failed", not "refused".
	if failure != nil && rewritten > 0 {
		return markOperatorWriteFailed(failure)
	}
	if rewritten == 0 && failure == nil {
		markOperatorUnchanged(action.unchanged)
	}
	return failure
}

// convertUnboundPreviousKeyValues converts the two-factor secrets in the oldest
// format that only the previous key opens, which a start leaves alone. It
// applies the start's own checks for copied and moved values, over the whole
// instance, and returns how many it converted.
func convertUnboundPreviousKeyValues(ctx context.Context, store services.FieldCiphertextStore, secretKey []byte, previousSecretKey []byte, output io.Writer) (int, error) {
	if len(previousSecretKey) == 0 {
		return 0, nil
	}
	outcomes, err := services.NewFieldCiphertextRebinder(store, secretKey).
		WithPreviousSecretKey(previousSecretKey).ConvertPreviousKeyValues().Run(ctx)
	converted := 0
	for _, outcome := range outcomes {
		if outcome.Rewritten > 0 {
			converted += outcome.Rewritten
			_, _ = fmt.Fprintf(output, "%s: %d converted from the oldest format\n", outcome.Column, outcome.Rewritten)
		}
	}
	return converted, err
}

// confirmServerStartedWithKey refuses a run before a server of this release has
// started with this SECRET_KEY: one still on the old key, or on an older
// release, could not read what the run writes. The evidence is what a start
// records: the key epoch, which every release writes, and the field format,
// which an older one does not.
func confirmServerStartedWithKey(ctx context.Context, appState interface {
	Get(ctx context.Context, key string) (string, bool, error)
}, secretKey []byte) error {
	epoch, err := security.CalendarFeedKeyEpoch(secretKey)
	if err != nil {
		return err
	}
	stored, found, err := appState.Get(ctx, models.AppStateKeyCalendarFeedKeyEpoch)
	if err != nil {
		return fmt.Errorf("read the server's key epoch: %w", err)
	}
	if !found || stored != epoch {
		return errors.New("nothing was changed: the server has not started with this SECRET_KEY. Restart the server with the new key first (and the old one in SECRET_KEY_PREVIOUS), then run this command again")
	}
	format, err := security.FieldFormatMarker(secretKey)
	if err != nil {
		return err // codecov:ignore -- the epoch above already refused an empty key
	}
	stored, found, err = appState.Get(ctx, models.AppStateKeyFieldCiphertextFormat)
	if err != nil {
		return fmt.Errorf("read the server's field format: %w", err)
	}
	if !found || stored != format {
		return errors.New("nothing was changed: no server of this release has started with this SECRET_KEY, and an older one cannot read what this command writes. Update the server to this release, start it, then run this command again")
	}
	return nil
}

// reportPreviousKeyNeed says whether the previous key can be removed. unopened
// is the number of fields that open under neither key for their account and
// column: a mistyped previous key leaves them so, and must not read as a
// finished rotation. A copied value counts too, so the text names both causes.
func reportPreviousKeyNeed(ctx context.Context, repositories *db.Repositories, secretKey []byte, previousSecretKey []byte, unopened int, output io.Writer) error {
	if len(previousSecretKey) == 0 {
		_, _ = fmt.Fprintln(output, "No previous key is set. A field left untouched may belong to an old key: set it in SECRET_KEY_PREVIOUS, restart the server and run this again.")
		return nil
	}
	needing, err := services.NewFieldCiphertextRebinder(repositories.FieldCiphertexts, secretKey).
		WithPreviousSecretKey(previousSecretKey).CountNeedingPreviousKey(ctx)
	if err != nil {
		return err
	}
	if needing > 0 {
		_, _ = fmt.Fprintf(output, "Keep the previous key: %d stored field(s) still need it. If running this again does not change that, they were refused as copied values: the \"field rebind\" lines of this run name the accounts, and `ovumcy reset-password --id <id> --full` clears them.\n", needing)
		return nil
	}
	if unopened > 0 {
		_, _ = fmt.Fprintf(output, "%d stored field(s) were left as they are: neither key opens them, or they were copied or moved from another account or column and no key makes them valid. If two-factor sign-in or reminders stopped at the rotation, the previous key is not the one that sealed them: correct it (a key that was read from a file has to come from that same file, through SECRET_KEY_PREVIOUS_FILE), restart the server and run this again. Otherwise the previous key can be removed.\n", unopened)
		return nil
	}
	_, _ = fmt.Fprintln(output, "It is safe to remove the previous key, once no other server or scheduled command still runs with it as its SECRET_KEY (what such a process saves needs that key; stop it and run this again): unset SECRET_KEY_PREVIOUS / SECRET_KEY_PREVIOUS_FILE and restart the server. Keep a copy of that key as long as you keep backups made before this run.")
	return nil
}
