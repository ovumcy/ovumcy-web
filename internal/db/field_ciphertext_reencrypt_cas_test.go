package db

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Re-encryption replaces the stored form of a value and nothing beside it.
func TestASVS_V11_2_2_ReencryptionTouchesOnlyTheCiphertextColumn(t *testing.T) {
	t.Parallel()
	database := openMethodCoverageDB(t)
	users := NewUserRepository(database)
	user := seedMethodCoverageUser(t, users)
	repo := NewFieldCiphertextRepository(database)
	ctx := context.Background()

	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	requireNoErr(t, database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"webhook_url":               "stored",
		"webhook_enabled":           true,
		"webhook_config_version":    7,
		"webhook_last_delivered_at": past,
		"auth_session_version":      3,
	}).Error, "seed webhook")
	requireNoErr(t, database.Create(&models.OIDCLogoutState{
		SessionID: "sess-hint", UserID: user.ID, EndSessionEndpoint: "https://idp.example.test/logout",
		IDTokenHint: "stored", ExpiresAt: past, CreatedAt: past, UpdatedAt: past,
	}).Error, "seed logout state")

	replace := func(column string, row models.FieldCiphertextRow) bool {
		t.Helper()
		applied, err := repo.ReplaceFieldCiphertextCAS(ctx, column, row, "resealed")
		requireNoErr(t, err, "replace "+column)
		return applied
	}
	rows := map[string]models.FieldCiphertextRow{
		models.FieldColumnWebhookURL:            {OwnerID: user.ID, Value: "stored"},
		models.FieldColumnOIDCLogoutIDTokenHint: {RowKey: "sess-hint", OwnerID: user.ID, Value: "stored"},
	}
	for column, row := range rows {
		stale := row
		stale.Value = "read before another write"
		if replace(column, stale) {
			t.Fatalf("%s: a stale value replaced the row", column)
		}
		if !replace(column, row) {
			t.Fatalf("%s: the replacement of the value read did not apply", column)
		}
	}

	var after models.User
	requireNoErr(t, database.First(&after, user.ID).Error, "reload user")
	if after.WebhookURL != "resealed" || !after.WebhookEnabled || after.WebhookConfigVersion != 7 ||
		after.AuthSessionVersion != 3 || after.WebhookLastDeliveredAt == nil || !after.WebhookLastDeliveredAt.Equal(past) {
		t.Fatalf("webhook row changed beyond its ciphertext: url=%q enabled=%t version=%d session=%d delivered=%v",
			after.WebhookURL, after.WebhookEnabled, after.WebhookConfigVersion, after.AuthSessionVersion, after.WebhookLastDeliveredAt)
	}
	var state models.OIDCLogoutState
	requireNoErr(t, database.Where("session_id = ?", "sess-hint").First(&state).Error, "reload logout state")
	if state.IDTokenHint != "resealed" || !state.UpdatedAt.Equal(past) {
		t.Fatalf("logout row: hint=%q updated_at=%s, want the new value and an untouched updated_at", state.IDTokenHint, state.UpdatedAt)
	}
}
