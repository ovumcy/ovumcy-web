package bootstrap

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestIsNewServerNeedsNoAccountAndNoRecordedStart(t *testing.T) {
	ctx := context.Background()
	for _, testCase := range []struct {
		name    string
		prepare func(*db.Repositories) error
		want    bool
	}{
		{"freshly migrated", func(*db.Repositories) error { return nil }, true},
		{"a start recorded its key epoch", func(repositories *db.Repositories) error {
			return repositories.AppState.Set(ctx, models.AppStateKeyCalendarFeedKeyEpoch, "epoch")
		}, false},
		{"an account and no epoch", func(repositories *db.Repositories) error {
			return repositories.Users.Create(ctx, &models.User{Email: "owner@example.com", PasswordHash: "x", Role: models.RoleOwner, CreatedAt: time.Now().UTC()})
		}, false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "new-server.db")})
			if err != nil {
				t.Fatalf("OpenDatabase: %v", err)
			}
			sqlDB, err := database.DB()
			if err != nil {
				t.Fatalf("sql db: %v", err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			repositories, _ := BuildRepositories(database, "")
			if err := testCase.prepare(repositories); err != nil {
				t.Fatalf("prepare: %v", err)
			}
			if got, err := IsNewServer(ctx, repositories); err != nil || got != testCase.want {
				t.Fatalf("IsNewServer = %v, %v, want %v", got, err, testCase.want)
			}
		})
	}
}
