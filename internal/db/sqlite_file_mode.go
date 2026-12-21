package db

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
)

const (
	sqliteDirMode  fs.FileMode = 0o700
	sqliteFileMode fs.FileMode = 0o600
)

var sqliteSidecarSuffixes = []string{"", "-wal", "-shm"}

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
