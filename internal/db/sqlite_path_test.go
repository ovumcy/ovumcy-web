package db

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func openSQLiteForPathTest(t *testing.T, dbPath string) *gorm.DB {
	t.Helper()
	database, err := OpenDatabase(Config{Driver: DriverSQLite, SQLitePath: dbPath})
	if err != nil {
		t.Fatalf("open %s: %v", filepath.Base(dbPath), err)
	}
	t.Cleanup(func() { closeOpenedPool(database) })
	return database
}

// A DB_PATH with a '?' keeps opening the file it always opened, the part before
// the '?', and now runs under the same pragmas as any other path.
func TestSQLitePathWithAQuestionMarkOpensTheSameFileUnderEveryPragma(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "health")
	first := openSQLiteForPathTest(t, plain)
	if err := first.Exec(`INSERT INTO app_state (key, value) VALUES ('path-test', 'kept')`).Error; err != nil {
		t.Fatalf("seed the plain path: %v", err)
	}
	closeOpenedPool(first)

	var logged bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(writer) })

	database := openSQLiteForPathTest(t, plain+"?2026.db")
	var kept string
	if err := database.Raw(`SELECT value FROM app_state WHERE key = 'path-test'`).Scan(&kept).Error; err != nil || kept != "kept" {
		t.Fatalf("the database before the '?' was not the one opened: %q, %v", kept, err)
	}
	for pragma, want := range map[string]string{"foreign_keys": "1", "secure_delete": "1", "journal_mode": "wal"} {
		var got string
		if err := database.Raw("PRAGMA " + pragma).Scan(&got).Error; err != nil || got != want {
			t.Errorf("PRAGMA %s = %q, %v; want %q", pragma, got, err, want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read the data directory: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "2026") {
			t.Errorf("a second, unused file was created: %s", entry.Name())
		}
	}
	if !strings.Contains(logged.String(), "The database in use is "+plain+":") {
		t.Errorf("no warning names the file in use: %q", logged.String())
	}
}

func TestSQLiteFileOfFollowsTheDriver(t *testing.T) {
	t.Parallel()

	for dbPath, want := range map[string]struct {
		file       string
		hasOptions bool
	}{
		"data/ovumcy.db":              {"data/ovumcy.db", false},
		"data/a?b?c.db":               {"data/a", true},
		"?a.db":                       {"?a.db", false},
		"file:data/ovumcy.db":         {"file:data/ovumcy.db", false},
		"file:data/ovumcy.db?cache=x": {"file:data/ovumcy.db?cache=x", true},
	} {
		if file, hasOptions := sqliteFileOf(dbPath); file != want.file || hasOptions != want.hasOptions {
			t.Errorf("sqliteFileOf(%q) = %q, %t; want %q, %t", dbPath, file, hasOptions, want.file, want.hasOptions)
		}
	}
}

func TestRequireExistingSQLiteFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	existing := filepath.Join(dir, "ovumcy.db")
	if err := os.WriteFile(existing, nil, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	absent := filepath.Join(dir, "typo", "ovumcy.db")

	for name, config := range map[string]Config{
		"an existing file":              {Driver: DriverSQLite, SQLitePath: existing},
		"an existing file with options": {Driver: DriverSQLite, SQLitePath: existing + "?x"},
		"a directory":                   {Driver: DriverSQLite, SQLitePath: dir},
		"a file: address":               {Driver: DriverSQLite, SQLitePath: "file:" + absent},
		"no path":                       {Driver: DriverSQLite},
		"postgres":                      {Driver: DriverPostgres, SQLitePath: absent},
	} {
		if err := RequireExistingSQLiteFile(config); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}

	err := RequireExistingSQLiteFile(Config{SQLitePath: absent})
	if !errors.Is(err, ErrSQLiteFileAbsent) || !strings.Contains(err.Error(), absent) || !strings.Contains(err.Error(), "DB_PATH") {
		t.Fatalf("an absent file = %v, want a refusal naming the path and the setting", err)
	}
	if _, err := os.Stat(filepath.Dir(absent)); err == nil {
		t.Fatal("the check created the directory")
	}
}
