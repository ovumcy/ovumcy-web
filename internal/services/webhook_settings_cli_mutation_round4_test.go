package services

import (
	"context"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Removing the address is one step: delivery goes off with it.
func TestMR4RemovingTheAddressTurnsDeliveryOff(t *testing.T) {
	const userID uint = 42
	service, repo := newWebhookCLIServiceForTest(&stubWebhookReader{found: true, user: models.User{
		ID:             userID,
		WebhookEnabled: true,
		WebhookURL:     encryptTestWebhookURL(t, "https://hooks.example.com/topic", userID),
	}})

	if _, err := service.ApplyWebhookSettings(context.Background(), "owner@example.com", WebhookSettingsPatch{URLAction: webhookURLClear}, false); err != nil {
		t.Fatalf("ApplyWebhookSettings: %v", err)
	}
	if repo.saveCalls != 1 || repo.savedColumns.Enabled || repo.savedColumns.EncryptedURL != "" {
		t.Fatalf("%d writes, enabled = %t, address kept = %t; want one write with neither", repo.saveCalls, repo.savedColumns.Enabled, repo.savedColumns.EncryptedURL != "")
	}
}
