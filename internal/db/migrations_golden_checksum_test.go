package db

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const shippedMigrationChecksumsPath = "testdata/shipped_migration_checksums.txt"

type goldenMigrationChecksum struct {
	dialect  string
	name     string
	checksum string
}

func readGoldenMigrationChecksums(t *testing.T) []goldenMigrationChecksum {
	t.Helper()
	file, err := os.Open(filepath.FromSlash(shippedMigrationChecksumsPath))
	if err != nil {
		t.Fatalf("open %s: %v", shippedMigrationChecksumsPath, err)
	}
	defer file.Close()

	var golden []goldenMigrationChecksum
	scanner := bufio.NewScanner(file)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			t.Fatalf("%s:%d: want `<dialect> <file> <sha256>`, got %q", shippedMigrationChecksumsPath, lineNumber, line)
		}
		golden = append(golden, goldenMigrationChecksum{dialect: fields[0], name: fields[1], checksum: fields[2]})
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read %s: %v", shippedMigrationChecksumsPath, err)
	}
	return golden
}

// The runner refuses to boot when an applied migration's content differs from
// the one the binary ships, so an edit to a merged migration would pass CI and
// then stop every upgraded instance. This list is the CI side of that refusal.
func TestShippedMigrationsMatchTheirGoldenChecksums(t *testing.T) {
	golden := readGoldenMigrationChecksums(t)

	embedded := make(map[string]embeddedMigration)
	for _, driver := range []Driver{DriverSQLite, DriverPostgres} {
		migrations, err := loadEmbeddedMigrations(driver)
		if err != nil {
			t.Fatalf("load %s migrations: %v", driver, err)
		}
		for _, migration := range migrations {
			embedded[string(driver)+" "+migration.Name] = migration
		}
	}

	pinned := make(map[string]bool, len(golden))
	for _, entry := range golden {
		key := entry.dialect + " " + entry.name
		if pinned[key] {
			t.Errorf("%s lists %s twice", shippedMigrationChecksumsPath, key)
		}
		pinned[key] = true
		migration, shipped := embedded[key]
		if !shipped {
			t.Errorf("%s was removed or renamed; a migration on main is never removed, an instance that applied it keeps its record", key)
			continue
		}
		if got := migration.Checksum(); got != entry.checksum {
			t.Errorf("%s changed after it reached main (checksum %s, pinned %s); every instance that applied it would refuse to boot. Revert it and put the change in a new migration", key, got, entry.checksum)
		}
	}

	for key, migration := range embedded {
		if !pinned[key] {
			t.Errorf("%s has no pinned checksum; append this line to %s:\n%s %s", key, shippedMigrationChecksumsPath, key, migration.Checksum())
		}
	}

	// Anti-vacuity: an empty or truncated list passes the loops above.
	for _, key := range []string{"sqlite 053_webhook_last_failure.sql", "postgres 053_webhook_last_failure.sql", "sqlite 001_init.sql"} {
		if !pinned[key] {
			t.Errorf("%s is missing %s", shippedMigrationChecksumsPath, key)
		}
	}
}
