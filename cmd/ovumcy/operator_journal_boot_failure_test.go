package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func openJournalDatabaseForFailureTest(t *testing.T) (*db.Repositories, func(statement string)) {
	t.Helper()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "journal-boot-failure.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db.NewRepositories(database), func(statement string) {
		t.Helper()
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// The boot wrapper logs the lines it is handed by the pass, and a failing pass
// is logged without ending the boot.
func TestReportOperatorActionsAtBootLogsTheLinesAndSurvivesAFailure(t *testing.T) {
	// Not parallel: it swaps the process-wide log output.
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	repositories, exec := openJournalDatabaseForFailureTest(t)
	if err := repositories.OperatorActions.Record(context.Background(), models.OperatorAction{OccurredAt: time.Now().UTC(), Command: "users create", Outcome: models.OperatorActionOutcomeOK}); err != nil {
		t.Fatalf("record: %v", err)
	}
	reportOperatorActionsAtBoot(repositories)
	if !strings.Contains(logged.String(), `operator action: at=`) || !strings.Contains(logged.String(), `command="users create"`) {
		t.Fatalf("the boot did not log the recorded action: %q", logged.String())
	}

	logged.Reset()
	exec(`DROP TABLE operator_actions`)
	reportOperatorActionsAtBoot(repositories)
	if !strings.Contains(logged.String(), "operator journal: read the operator journal") {
		t.Fatalf("a journal that cannot be read must be logged and must not stop the boot: %q", logged.String())
	}
}

// A row that cannot be stamped is not lost: the pass fails, names the step, and
// the row stays unreported for the next start.
func TestReportOperatorActionsNamesTheStepThatFailed(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		trigger   string
		wantError string
	}{
		{
			name:      "mark",
			trigger:   `CREATE TRIGGER refuse_journal_update BEFORE UPDATE ON operator_actions BEGIN SELECT RAISE(ABORT, 'refused by this test'); END`,
			wantError: "mark the operator journal reported",
		},
		{
			name:      "purge",
			trigger:   `CREATE TRIGGER refuse_journal_delete BEFORE DELETE ON operator_actions BEGIN SELECT RAISE(ABORT, 'refused by this test'); END`,
			wantError: "purge the operator journal",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repositories, exec := openJournalDatabaseForFailureTest(t)
			now := time.Now().UTC()
			old := now.Add(-db.OperatorActionRetention - time.Hour)
			if err := repositories.OperatorActions.Record(context.Background(), models.OperatorAction{OccurredAt: old, Command: "users delete", Outcome: models.OperatorActionOutcomeOK}); err != nil {
				t.Fatalf("record: %v", err)
			}
			exec(tc.trigger)

			var lines []string
			err := reportOperatorActions(context.Background(), repositories.OperatorActions, now, func(line string) { lines = append(lines, line) })
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("pass error = %v, want %q", err, tc.wantError)
			}
			if len(lines) != 1 {
				t.Fatalf("the row must be said before the step that fails, got %q", lines)
			}
		})
	}
}
