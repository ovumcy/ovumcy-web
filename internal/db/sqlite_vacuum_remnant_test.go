package db

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestSQLiteVacuumClearsRowsDeletedWithoutSecureDelete backs the operator step
// in docs/security/data-handling.md: a file written before v2.0.0 deleted rows
// without secure_delete, leaving their bytes in free pages; one VACUUM on the
// stopped database rewrites the file without them.
func TestSQLiteVacuumClearsRowsDeletedWithoutSecureDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pre-v2.db")
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: path})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("conn: %v", err)
	}

	const marker = "pre-secure-delete-remnant-marker"
	steps := []string{
		"PRAGMA secure_delete = OFF",
		"CREATE TABLE legacy_notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL)",
		// The body spans several overflow pages, so the delete puts them on the
		// freelist instead of leaving the text as slack on the table's root page.
		"INSERT INTO legacy_notes (body) VALUES (zeroblob(20000) || '" + marker + "')",
		"DELETE FROM legacy_notes",
		"PRAGMA wal_checkpoint(TRUNCATE)",
	}
	for _, step := range steps {
		if _, err := conn.ExecContext(ctx, step); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}
	if content, err := os.ReadFile(path); err != nil || !bytes.Contains(content, []byte(marker)) {
		t.Fatalf("precondition: a delete without secure_delete should leave the row in the file (err %v)", err)
	}

	if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
		t.Fatalf("VACUUM: %v", err)
	}
	_ = conn.Close()
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	for _, file := range []string{path, path + "-wal"} {
		content, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", filepath.Base(file), err)
		}
		if bytes.Contains(content, []byte(marker)) {
			t.Fatalf("%s still holds the deleted row after VACUUM", filepath.Base(file))
		}
	}
}
