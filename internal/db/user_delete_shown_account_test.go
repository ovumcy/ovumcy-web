package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// shownAccountForTest is the summary an operator command would hold for userID.
func shownAccountForTest(t *testing.T, database *gorm.DB, userID uint) models.OperatorUserSummary {
	t.Helper()
	var user models.User
	requireNoErr(t, database.Where("id = ?", userID).Take(&user).Error, "read the account the operator is shown")
	return shownAccountOf(user)
}

// shownAccountOf is that summary for a row the test has already read.
func shownAccountOf(user models.User) models.OperatorUserSummary {
	return models.OperatorUserSummary{ID: user.ID, Email: user.Email, Role: user.Role, CreatedAt: user.CreatedAt}
}

// The operator's erasure takes the account it was shown or nothing. Each case
// hands over a summary that differs from the row in one thing.
func TestDeleteAccountAndRelatedDataErasesOnlyTheShownAccount(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		assertOperatorErasureTakesOnlyTheShownAccount(t, openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "delete-shown.db")))
	})
	t.Run("postgres", func(t *testing.T) {
		assertOperatorErasureTakesOnlyTheShownAccount(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
	})
}

// A change of the account that is still uncommitted when the erasure starts is
// waited for and judged, not read past: on PostgreSQL a read without the row
// lock would see the account as shown and then erase the changed one. SQLite
// admits one writer at a time, so the two cannot overlap there.
func TestDeleteAccountAndRelatedDataWaitsForAChangeInFlightOnPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	repo := NewUserRepository(database)
	userID := (&sessionVersionFixture{t: t, database: database}).seed(1)
	shown := shownAccountForTest(t, database, userID)

	change := database.Begin()
	requireNoErr(t, change.Error, "begin the change")
	// A rollback after the commit below is a no-op.
	t.Cleanup(func() { change.Rollback() })
	requireNoErr(t, change.Model(&models.User{}).Where("id = ?", userID).Update("email", "moved@example.com").Error, "change the address")

	erased := make(chan error, 1)
	go func() { erased <- repo.DeleteAccountAndRelatedData(context.Background(), shown) }()

	var waiting int64
	for deadline := time.Now().Add(30 * time.Second); waiting == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the erasure never waited for the change in flight")
		}
		requireNoErr(t, database.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting).Error, "read pg_stat_activity")
	}
	requireNoErr(t, change.Commit().Error, "commit the change")

	select {
	case err := <-erased:
		if !errors.Is(err, models.ErrShownAccountChanged) {
			t.Fatalf("expected ErrShownAccountChanged, got %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the erasure did not finish after the change committed")
	}
	if users := countWhere(t, database, &models.User{}, "id = ?", userID); users != 1 {
		t.Fatalf("the changed account must stay, found %d", users)
	}
}

func assertOperatorErasureTakesOnlyTheShownAccount(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	repo := NewUserRepository(database)
	fixture := &sessionVersionFixture{t: t, database: database}
	userID := fixture.seed(1)
	requireNoErr(t, database.Create(&models.SymptomType{UserID: userID, Name: "Custom", Icon: "A", Color: "#111111"}).Error, "seed a child row")
	shown := shownAccountForTest(t, database, userID)

	for name, change := range map[string]func(*models.OperatorUserSummary){
		"another address":       func(summary *models.OperatorUserSummary) { summary.Email = "earlier@example.com" },
		"another role":          func(summary *models.OperatorUserSummary) { summary.Role = "partner" },
		"another creation time": func(summary *models.OperatorUserSummary) { summary.CreatedAt = summary.CreatedAt.Add(-time.Second) },
		"an id nobody holds":    func(summary *models.OperatorUserSummary) { summary.ID += 1000 },
	} {
		t.Run(name, func(t *testing.T) {
			stale := shown
			change(&stale)
			if err := repo.DeleteAccountAndRelatedData(ctx, stale); !errors.Is(err, models.ErrShownAccountChanged) {
				t.Fatalf("expected ErrShownAccountChanged, got %v", err)
			}
			if users, symptoms := countWhere(t, database, &models.User{}, "id = ?", userID), countWhere(t, database, &models.SymptomType{}, "user_id = ?", userID); users != 1 || symptoms != 1 {
				t.Fatalf("a refused erasure must erase nothing, left users=%d symptoms=%d", users, symptoms)
			}
		})
	}

	requireNoErr(t, repo.DeleteAccountAndRelatedData(ctx, shown), "erase the shown account")
	if users, symptoms := countWhere(t, database, &models.User{}, "id = ?", userID), countWhere(t, database, &models.SymptomType{}, "user_id = ?", userID); users != 0 || symptoms != 0 {
		t.Fatalf("the shown account must be erased whole, left users=%d symptoms=%d", users, symptoms)
	}
}
