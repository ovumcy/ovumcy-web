package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

func TestASVS_V12_3_1_WebhookSetCommandRefusesADisallowedAddress(t *testing.T) {
	t.Parallel()

	databasePath := createCLIWebhookDatabase(t)
	owner := createCLIWebhookOwner(t, databasePath, "owner@example.com")
	fencePath := webhookTestFence(t, databasePath)

	for _, testCase := range []struct {
		address string
		want    error
	}{
		{"http://ntfy.example/topic", services.ErrWebhookURLSchemeNotAllowed},
		{"https://ntfy.example:8080/topic", services.ErrWebhookURLPortNotAllowed},
	} {
		for _, dryRun := range [][]string{nil, {"--dry-run"}} {
			args := append([]string{"set", owner.Email, "--enabled=true", "--url-stdin"}, dryRun...)
			err := runWebhookCommandWithFence(sqliteConfig(databasePath), testWebhookSecretKey, fencePath,
				services.WebhookURLPolicy{}, args, strings.NewReader(testCase.address+"\n"), &bytes.Buffer{})
			if !errors.Is(err, testCase.want) {
				t.Errorf("%s %v: got %v, want %v", testCase.address, dryRun, err, testCase.want)
			}
			if row := loadWebhookRow(t, databasePath, owner.ID); row.WebhookURL != "" || row.WebhookEnabled {
				t.Fatalf("%s %v: a refused set wrote the row", testCase.address, dryRun)
			}
		}
	}
}
