//go:build !windows

package db

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openAndWriteSQLite(t *testing.T, dbPath string) {
	t.Helper()
	database, err := openSQLiteConnection(dbPath)
	if err != nil {
		t.Fatalf("openSQLiteConnection: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("database.DB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := database.Exec("CREATE TABLE IF NOT EXISTS probe (v TEXT)").Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := database.Exec("INSERT INTO probe (v) VALUES ('x')").Error; err != nil {
		t.Fatalf("insert: %v", err)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %04o, want %04o", filepath.Base(path), got, want)
	}
}

func TestSQLiteFreshVolumeIsOwnerOnly(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "data")
	dbPath := filepath.Join(dir, "ovumcy.db")
	openAndWriteSQLite(t, dbPath)

	assertMode(t, dir, 0o700)
	for _, suffix := range sqliteSidecarSuffixes {
		assertMode(t, dbPath+suffix, 0o600)
	}
}

func TestSQLiteRefusesADatabaseFileItCannotCreate(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), strings.Repeat("x", 300)+".db")
	_, err := openSQLiteConnection(dbPath)
	if err == nil || !strings.Contains(err.Error(), "create db file") {
		t.Fatalf("expected db file creation failure, got %v", err)
	}
}

func TestSQLiteExistingVolumeIsTightenedAndStillOpens(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "data")
	dbPath := filepath.Join(dir, "ovumcy.db")
	openAndWriteSQLite(t, dbPath)

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod dir: %v", err)
	}
	for _, suffix := range sqliteSidecarSuffixes {
		if err := os.Chmod(dbPath+suffix, 0o644); err != nil {
			t.Fatalf("chmod %s: %v", suffix, err)
		}
	}

	var warnings []string
	logf := func(format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) }
	if err := prepareSQLiteFiles(dbPath, logf); err != nil {
		t.Fatalf("prepareSQLiteFiles: %v", err)
	}
	for _, suffix := range sqliteSidecarSuffixes {
		assertMode(t, dbPath+suffix, 0o600)
	}
	assertMode(t, dir, 0o755)
	if len(warnings) != 0 {
		t.Fatalf("want no warnings, got %q", warnings)
	}

	openAndWriteSQLite(t, dbPath)
}
