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

const reencryptFieldsUsage = "usage: ovumcy reencrypt-fields"

// RunReencryptFieldsCommand is `ovumcy reencrypt-fields`: it seals every stored
// field (two-factor secrets, webhook addresses, provider-logout hints) under
// the current key. Its report holds counts only.
func RunReencryptFieldsCommand(databaseConfig db.Config, secretKey string, previousSecretKey string, args []string) error {
	return runReencryptFieldsCommand(databaseConfig, calendarFeedFencePath(), secretKey, previousSecretKey, args, os.Stdout)
}

func runReencryptFieldsCommand(databaseConfig db.Config, fencePath string, secretKey string, previousSecretKey string, args []string, output io.Writer) error {
	if len(args) != 0 {
		return errors.New(reencryptFieldsUsage)
	}
	repositories, _, closeDatabase, err := openOperatorRepositories(databaseConfig, fencePath)
	if err != nil {
		return err
	}
	defer closeDatabase()

	ctx, cancel := bootstrap.PassContext()
	defer cancel()
	action := operatorAction{command: "reencrypt-fields", unchanged: new(bool)}
	return runJournaled(repositories.OperatorActions, action, func() error {
		if err := confirmServerStartedWithKey(ctx, repositories.AppState, []byte(secretKey)); err != nil {
			return err
		}
		reencryptor := services.NewFieldCiphertextReencryptor(repositories.FieldCiphertexts, []byte(secretKey)).
			WithPreviousSecretKey([]byte(previousSecretKey))
		outcomes, runErr := reencryptor.Run(ctx)
		rewritten, unopened, pending := 0, 0, 0
		for _, outcome := range outcomes {
			rewritten += outcome.Rewritten
			unopened += outcome.Unopened
			pending += outcome.Pending()
			_, _ = fmt.Fprintf(output, "%s: %d rewritten, %d already under the current key, %d left untouched (no configured key opens them), %d changed during the run\n",
				outcome.Column, outcome.Rewritten, outcome.AlreadyCurrent, outcome.Unopened, outcome.Raced)
		}
		if runErr != nil {
			return markOperatorWriteFailed(runErr)
		}
		if err := reportPreviousKeyNeed(ctx, repositories, []byte(secretKey), []byte(previousSecretKey), unopened, output); err != nil {
			return failedAfter(rewritten, err)
		}
		if pending > 0 {
			return failedAfter(rewritten, fmt.Errorf("%d stored field(s) could not be rewritten; run this again, and see \"Secret Handling and Rotation\" in docs/self-hosted.md", pending))
		}
		if rewritten == 0 {
			markOperatorUnchanged(action.unchanged)
		}
		return nil
	})
}

// failedAfter makes the journal say "failed", not "refused", once a field was
// rewritten.
func failedAfter(rewritten int, err error) error {
	if rewritten > 0 {
		return markOperatorWriteFailed(err)
	}
	return err
}

// confirmServerStartedWithKey refuses a run before the server has started with
// this SECRET_KEY: a server still on the old key could not read what the run
// writes. The evidence is the key epoch the server records at boot.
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
	return nil
}

// reportPreviousKeyNeed says whether the previous key can be removed. unopened
// is the number of fields that open under neither key: a mistyped previous key
// leaves them so, and must not read as a finished rotation.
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
		_, _ = fmt.Fprintf(output, "Keep the previous key: %d stored field(s) still need it. If running this again does not change that, the server refused to convert them at its start: its log says why and names the account of a copied or moved value, and `ovumcy reset-password --full <email>` clears it.\n", needing)
		return nil
	}
	if unopened > 0 {
		_, _ = fmt.Fprintf(output, "%d stored field(s) open under neither key. If two-factor sign-in or reminders stopped at the rotation, the previous key is not the one that sealed them: correct it (a key that was read from a file has to come from that same file, through SECRET_KEY_PREVIOUS_FILE), restart the server and run this again. Otherwise the previous key can be removed.\n", unopened)
		return nil
	}
	_, _ = fmt.Fprintln(output, "It is safe to remove the previous key: unset SECRET_KEY_PREVIOUS / SECRET_KEY_PREVIOUS_FILE and restart the server. Keep a copy of that key as long as you keep backups made before this run.")
	return nil
}
