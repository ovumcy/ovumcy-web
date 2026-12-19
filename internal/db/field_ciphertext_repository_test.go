package db

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestFieldCiphertextRepositoryReplacesALogoutHintOnlyWhileItIsUnchanged(t *testing.T) {
	t.Parallel()
	database := openMethodCoverageDB(t)
	user := seedMethodCoverageUser(t, NewUserRepository(database))
	requireNoErr(t, database.Create(&models.OIDCLogoutState{SessionID: "sess-hint", UserID: user.ID, EndSessionEndpoint: "https://idp.example.com/logout", IDTokenHint: "sealed", ExpiresAt: time.Now().Add(time.Hour).UTC()}).Error, "seed logout state")
	repo := NewFieldCiphertextRepository(database)
	ctx := context.Background()

	rows, err := repo.ListFieldCiphertexts(ctx, models.FieldColumnOIDCLogoutIDTokenHint, "", 10)
	if err != nil || len(rows) != 1 || rows[0].RowKey != "sess-hint" || rows[0].OwnerID != user.ID {
		t.Fatalf("ListFieldCiphertexts = %+v, %v", rows, err)
	}
	stale := rows[0]
	stale.Value = "other"
	if applied, err := repo.ReplaceFieldCiphertextCAS(ctx, models.FieldColumnOIDCLogoutIDTokenHint, stale, "resealed"); err != nil || applied {
		t.Fatalf("replace over a changed hint = %t, %v; want false, nil", applied, err)
	}
	if applied, err := repo.ReplaceFieldCiphertextCAS(ctx, models.FieldColumnOIDCLogoutIDTokenHint, rows[0], "resealed"); err != nil || !applied {
		t.Fatalf("replace of the listed hint = %t, %v; want true, nil", applied, err)
	}
}

func TestFieldCiphertextRepositoryPassesStoreErrorsThrough(t *testing.T) {
	t.Parallel()
	database := openMethodCoverageDB(t)
	user := seedMethodCoverageUser(t, NewUserRepository(database))
	sqlDB, err := database.DB()
	requireNoErr(t, err, "sql db")
	requireNoErr(t, sqlDB.Close(), "close sql db")
	repo := NewFieldCiphertextRepository(database)
	ctx := context.Background()

	if _, err := repo.ListFieldCiphertexts(ctx, models.FieldColumnOIDCLogoutIDTokenHint, "", 10); err == nil {
		t.Fatal("expected the logout hint listing to fail on a closed database")
	}
	row := models.FieldCiphertextRow{RowKey: "sess-hint", OwnerID: user.ID, Value: "sealed"}
	if _, err := repo.ReplaceFieldCiphertextCAS(ctx, models.FieldColumnOIDCLogoutIDTokenHint, row, "resealed"); err == nil {
		t.Fatal("expected the logout hint replacement to fail on a closed database")
	}
	if _, err := NewUserRepository(database).RebindWebhookURLCiphertextCAS(ctx, user.ID, "sealed", "resealed"); err == nil {
		t.Fatal("expected the webhook rebind to fail on a closed database")
	}
}
