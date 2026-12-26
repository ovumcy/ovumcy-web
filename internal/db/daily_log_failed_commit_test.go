package db

import (
	"context"
	"path/filepath"
	"testing"
)

// A deferred constraint fails the COMMIT itself, which SQLite answers by
// keeping the transaction open: the connection must not go back to the pool
// like that, holding the write lock.
func TestAFailedCommitReleasesTheWriteLock(t *testing.T) {
	t.Parallel()
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "failed-commit.db")))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	for _, statement := range []string{
		"CREATE TABLE commit_parent (id INTEGER PRIMARY KEY)",
		"CREATE TABLE commit_child (parent_id INTEGER REFERENCES commit_parent(id) DEFERRABLE INITIALLY DEFERRED)",
	} {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	insert := func(statement string) error {
		return NewDailyLogRepository(database).WithinTransaction(context.Background(), func(tx *DailyLogRepository) error {
			return tx.database.Exec(statement).Error
		})
	}
	if err := insert("INSERT INTO commit_child VALUES (1)"); err == nil {
		t.Fatal("the commit did not fail")
	}
	if err := insert("INSERT INTO commit_parent VALUES (1)"); err != nil {
		t.Fatalf("the next transaction: %v", err)
	}
	var children int64
	if err := database.Table("commit_child").Count(&children).Error; err != nil || children != 0 {
		t.Fatalf("%d rows of the failed transaction stored (%v)", children, err)
	}
}
