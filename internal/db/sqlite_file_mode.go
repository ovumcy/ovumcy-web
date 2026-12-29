package db

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
)

const (
	sqliteDirMode  fs.FileMode = 0o700
	sqliteFileMode fs.FileMode = 0o600
)

var sqliteSidecarSuffixes = []string{"", "-wal", "-shm"}

// ErrSQLiteFileAbsent is returned by RequireExistingSQLiteFile.
var ErrSQLiteFileAbsent = errors.New("no database file there")

// sqliteFileOf is the file the driver opens for a DB_PATH: it reads everything
// from the first '?' on as its own options, not as a part of the name. A
// "file:" address is SQLite's to interpret and stays whole.
func sqliteFileOf(dbPath string) (file string, hasOptions bool) {
	position := strings.IndexByte(dbPath, '?')
	if position < 1 {
		return dbPath, false
	}
	if strings.HasPrefix(dbPath, sqliteURIPrefix) {
		return dbPath, true
	}
	return dbPath[:position], true
}

const sqliteURIPrefix = "file:"

// RequireExistingSQLiteFile refuses a DB_PATH with no file behind it, and
// creates nothing. Opening such a path creates an empty database, so a command
// meant for an existing one would answer about the wrong database. Every other
// fault is left to the open, which names it.
func RequireExistingSQLiteFile(config Config) error {
	normalized := config.normalized()
	if normalized.Driver != DriverSQLite || normalized.SQLitePath == "" || strings.HasPrefix(normalized.SQLitePath, sqliteURIPrefix) {
		return nil
	}
	file, _ := sqliteFileOf(normalized.SQLitePath)
	if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w. Check DB_PATH: it has to be the path the server uses. Nothing was created or changed", file, ErrSQLiteFileAbsent)
	}
	return nil
}

// prepareSQLiteFiles creates the data directory owner-only and pre-creates the
// database file 0600: SQLite gives -wal and -shm the mode of the database file,
// so they follow. Existing files are tightened on every start, which covers an
// install upgraded from a release that left them 0644 and a restored archive.
// An existing directory is never chmodded: DB_PATH may point into a directory
// the app does not own exclusively, and with the files 0600 it exposes names only.
func prepareSQLiteFiles(dbPath string, logf func(string, ...any)) error {
	if err := os.MkdirAll(filepath.Dir(dbPath), sqliteDirMode); err != nil {
		return fmt.Errorf("create db directory: %w", err)
	}
	// codecov:ignore:start -- coverage runs on Linux; on Windows chmod sets only the read-only bit
	if runtime.GOOS == "windows" {
		return nil
	}
	// codecov:ignore:end

	if file, err := os.OpenFile(filepath.Clean(dbPath), os.O_RDWR|os.O_CREATE|os.O_EXCL, sqliteFileMode); err == nil {
		if err := file.Close(); err != nil {
			return fmt.Errorf("create db file: %w", err) // codecov:ignore -- close of a freshly created empty file does not fail
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create db file: %w", err)
	}

	for _, suffix := range sqliteSidecarSuffixes {
		path := dbPath + suffix
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0o077 == 0 {
			continue
		}
		if err := os.Chmod(path, info.Mode().Perm()&sqliteFileMode); err != nil {
			logf("sqlite: %s is mode %04o and could not be restricted to owner-only: %s", path, info.Mode().Perm(), logsafe.Error(err)) // codecov:ignore -- needs a file owned by another uid, which the test runner cannot create
		}
	}
	return nil
}
