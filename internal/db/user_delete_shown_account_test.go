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
