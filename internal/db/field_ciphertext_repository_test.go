package db

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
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

// One row whose owner or key holds what no release writes must neither fail the
// batch nor keep the walk from ending: the healthy rows around it are listed.
func TestFieldCiphertextWalkPassesADamagedLogoutRow(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		database := openMethodCoverageDB(t)
		owner := seedLogoutHints(t, database)
		// The last three begin with a real account's number, which SQLite's CAST
		// would return.
		for _, stored := range []any{"none", fmt.Sprintf("%dx", owner), float64(owner) + 0.5, []byte(strconv.FormatUint(uint64(owner), 10))} {
			requireNoErr(t, database.Exec(`UPDATE oidc_logout_states SET user_id = ? WHERE session_id = 'b-damaged'`, stored).Error, "store an unusable owner")
			assertLogoutHintWalk(t, database, map[string]uint{"a-healthy": owner, "b-damaged": 0, "c-healthy": owner})
		}

		requireNoErr(t, database.Exec(`UPDATE oidc_logout_states SET session_id = CAST('b-damaged' AS BLOB), user_id = ? WHERE session_id = 'b-damaged'`, owner).Error, "store a blob key")
		assertLogoutHintWalk(t, database, map[string]uint{"a-healthy": owner, "b-damaged": owner, "c-healthy": owner})
	})
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run("a negative owner on "+driver, func(t *testing.T) {
			t.Parallel()
			database := openFieldWalkDatabase(t, driver)
			owner := seedLogoutHints(t, database)
			requireNoErr(t, database.Exec(`UPDATE oidc_logout_states SET user_id = -1 WHERE session_id = 'b-damaged'`).Error, "store a negative owner")
			assertLogoutHintWalk(t, database, map[string]uint{"a-healthy": owner, "b-damaged": 0, "c-healthy": owner})
		})
	}
}

func openFieldWalkDatabase(t *testing.T, driver string) *gorm.DB {
	t.Helper()
	if driver == "postgres" {
		return openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	}
	return openMethodCoverageDB(t)
}

func seedLogoutHints(t *testing.T, database *gorm.DB) uint {
	t.Helper()
	user := seedMethodCoverageUser(t, NewUserRepository(database))
	for _, sessionID := range []string{"a-healthy", "b-damaged", "c-healthy"} {
		requireNoErr(t, database.Create(&models.OIDCLogoutState{SessionID: sessionID, UserID: user.ID, EndSessionEndpoint: "https://idp.example.com/logout", IDTokenHint: "sealed", ExpiresAt: time.Now().Add(time.Hour).UTC()}).Error, "seed "+sessionID)
	}
	return user.ID
}

// assertLogoutHintWalk pages through the column as every caller does, at each
// batch size that puts the damaged row at another place in its batch.
func assertLogoutHintWalk(t *testing.T, database *gorm.DB, want map[string]uint) {
	t.Helper()
	repo := NewFieldCiphertextRepository(database)
	for limit := 1; limit <= 4; limit++ {
		got, afterKey, batches := map[string]uint{}, "", 0
		for {
			rows, err := repo.ListFieldCiphertexts(context.Background(), models.FieldColumnOIDCLogoutIDTokenHint, afterKey, limit)
			if err != nil {
				t.Fatalf("limit %d: the walk stopped: %v", limit, err)
			}
			if len(rows) == 0 {
				break
			}
			if batches++; batches > 10 {
				t.Fatalf("limit %d: the walk does not end", limit)
			}
			for _, row := range rows {
				got[row.RowKey] = row.OwnerID
			}
			afterKey = rows[len(rows)-1].RowKey
		}
		if !maps.Equal(got, want) {
			t.Fatalf("limit %d: walked %v, want %v", limit, got, want)
		}
	}
}

func TestFieldCiphertextRepositoryListsEveryAccountIDInOrder(t *testing.T) {
	t.Parallel()
	database := openMethodCoverageDB(t)
	user := seedMethodCoverageUser(t, NewUserRepository(database))
	repo := NewFieldCiphertextRepository(database)
	ctx := context.Background()

	ids, err := repo.ListUserIDs(ctx, 0, 0)
	if err != nil || len(ids) != 1 || ids[0] != user.ID {
		t.Fatalf("ListUserIDs = %v, %v; want the one account, which holds no ciphertext", ids, err)
	}
	if ids, err = repo.ListUserIDs(ctx, user.ID, 10); err != nil || len(ids) != 0 {
		t.Fatalf("ListUserIDs past the last id = %v, %v; want none", ids, err)
	}
	sqlDB, err := database.DB()
	requireNoErr(t, err, "sql db")
	requireNoErr(t, sqlDB.Close(), "close sql db")
	if _, err := repo.ListUserIDs(ctx, 0, 10); err == nil {
		t.Fatal("expected the account listing to fail on a closed database")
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
}
