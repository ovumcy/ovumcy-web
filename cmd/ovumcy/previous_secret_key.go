package main

import (
	"crypto/subtle"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/cli"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// The key being rotated away from. It only reads stored fields: nothing is
// sealed with it, and it reaches no cookie, session, token or feed.
const (
	previousSecretKeyEnv     = "SECRET_KEY_PREVIOUS"      // #nosec G101 -- a variable name, not a credential.
	previousSecretKeyFileEnv = "SECRET_KEY_PREVIOUS_FILE" // #nosec G101 -- a variable name, not a credential.
)

// resolvePreviousSecretKey resolves the previous key, "" when neither setting
// is set. It is not judged for strength: a weak key is a reason to rotate.
// Both settings at once, and a file that cannot be read or holds nothing, are
// refused: a start without the key the operator named would read as data loss.
func resolvePreviousSecretKey(current string) (string, error) {
	value := strings.TrimSpace(os.Getenv(previousSecretKeyEnv))
	filePath := strings.TrimSpace(os.Getenv(previousSecretKeyFileEnv))
	if value != "" && filePath != "" {
		return "", fmt.Errorf("%s and %s are both set: unset one", previousSecretKeyEnv, previousSecretKeyFileEnv)
	}
	previous, err := resolveSecretFromEnvOrFile(previousSecretKeyEnv, previousSecretKeyFileEnv, maxSecretKeyFileBytes)
	if err != nil {
		return "", err
	}
	if previous == "" && filePath != "" {
		return "", fmt.Errorf("the file %s names holds no key", previousSecretKeyFileEnv)
	}
	if previous != "" && subtle.ConstantTimeCompare([]byte(previous), []byte(current)) == 1 {
		log.Printf("WARNING: %s holds the same key as SECRET_KEY, so it reads nothing more. To rotate, put the new key in SECRET_KEY and the old one in %s; otherwise unset it.", previousSecretKeySetting(), previousSecretKeySetting())
	}
	return previous, nil
}

// previousSecretKeySetting names the variable that supplies the previous key.
func previousSecretKeySetting() string {
	if strings.TrimSpace(os.Getenv(previousSecretKeyEnv)) != "" {
		return previousSecretKeyEnv
	}
	return previousSecretKeyFileEnv
}

// previousKeyFileInUse is the SECRET_KEY_PREVIOUS_FILE path when it supplies
// the previous key.
func previousKeyFileInUse() string {
	if strings.TrimSpace(os.Getenv(previousSecretKeyEnv)) != "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv(previousSecretKeyFileEnv))
}

// runNotifyWithPreviousKey is `ovumcy notify` with the previous key, when one
// is set, so an address not yet re-encrypted still receives its reminders.
func runNotifyWithPreviousKey(databaseConfig db.Config, secretKey string, defaultLanguage string, location *time.Location, blockPrivateAddresses bool, urlPolicy services.WebhookURLPolicy, fenceOptOut bool, args []string) error {
	previous, err := resolvePreviousSecretKey(secretKey)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", previousSecretKeyEnv, err)
	}
	return cli.RunNotifyCommand(databaseConfig, secretKey, defaultLanguage, location, blockPrivateAddresses, urlPolicy, fenceOptOut, args, cli.PreviousSecretKey(previous)) // codecov:ignore -- composition-root wiring; the command is tested in internal/cli
}

// runWebhookWithPreviousKey is `ovumcy webhook` with the previous key.
func runWebhookWithPreviousKey(databaseConfig db.Config, secretKey string, urlPolicy services.WebhookURLPolicy, args []string) error {
	previous, err := resolvePreviousSecretKey(secretKey)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", previousSecretKeyEnv, err)
	}
	return cli.RunWebhookCommand(databaseConfig, secretKey, urlPolicy, args, cli.PreviousSecretKey(previous)) // codecov:ignore -- composition-root wiring; the command is tested in internal/cli
}
