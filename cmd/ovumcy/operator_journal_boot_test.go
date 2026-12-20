package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func openJournalForBootTest(t *testing.T) (*db.OperatorActionRepository, func(t *testing.T) []string) {
	t.Helper()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "journal-boot.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	repo := db.NewOperatorActionRepository(database)
	return repo, func(t *testing.T) []string {
		t.Helper()
		var lines []string
		if err := reportOperatorActions(context.Background(), repo, time.Now().UTC(), func(line string) { lines = append(lines, line) }); err != nil {
			t.Fatalf("boot pass: %v", err)
		}
		return lines
	}
}

func recordForBootTest(t *testing.T, repo *db.OperatorActionRepository, occurredAt time.Time, command string, target *uint, outcome string, flags string) {
	t.Helper()
	if err := repo.Record(context.Background(), models.OperatorAction{OccurredAt: occurredAt, Command: command, TargetUserID: target, Outcome: outcome, Flags: flags}); err != nil {
		t.Fatalf("record %s: %v", command, err)
	}
}

func TestBootPrintsEachOperatorActionOnceAndNeverAgain(t *testing.T) {
	t.Parallel()

	repo, boot := openJournalForBootTest(t)
	target := uint(7)
	at := time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)
	recordForBootTest(t, repo, at, "users delete", &target, models.OperatorActionOutcomeOK, "--yes")
	recordForBootTest(t, repo, at.Add(time.Minute), "repair symptom-names", nil, models.OperatorActionOutcomeFailed, "")

	lines := boot(t)
	want := []string{
		`operator action: at=2026-05-04T03:02:01Z command="users delete" owner id=7 outcome=ok flags="--yes"`,
		`operator action: at=2026-05-04T03:03:01Z command="repair symptom-names" owner id=none outcome=failed`,
	}
	if len(lines) != len(want) || lines[0] != want[0] || lines[1] != want[1] {
		t.Fatalf("boot printed %q, want %q", lines, want)
	}

	if again := boot(t); len(again) != 0 {
		t.Fatalf("a second start reprinted %q", again)
	}

	// A row recorded after that start is printed by the next one, and only it.
	recordForBootTest(t, repo, time.Now().UTC(), "webhook set", nil, models.OperatorActionOutcomeRefused, "--enabled")
	next := boot(t)
	if len(next) != 1 || !strings.Contains(next[0], `command="webhook set"`) || !strings.Contains(next[0], "outcome=refused") {
		t.Fatalf("the next start printed %q", next)
	}
}

func TestBootCapsTheOperatorActionLinesAndCountsTheRest(t *testing.T) {
	t.Parallel()

	repo, boot := openJournalForBootTest(t)
	base := time.Now().UTC().Add(-time.Hour)
	for index := range operatorActionBootLineCap + 7 {
		recordForBootTest(t, repo, base.Add(time.Duration(index)*time.Second), "users create", nil, models.OperatorActionOutcomeOK, "")
	}

	lines := boot(t)
	if len(lines) != operatorActionBootLineCap+1 {
		t.Fatalf("want %d action lines plus a count, got %d", operatorActionBootLineCap, len(lines))
	}
	if !strings.HasPrefix(lines[len(lines)-1], "operator action: … and 7 more") {
		t.Fatalf("the closing line must count the omitted rows, got %q", lines[len(lines)-1])
	}
	// The omitted rows were not marked reported: the next start prints exactly
	// them, and the one after that has nothing left.
	next := boot(t)
	if len(next) != 7 {
		t.Fatalf("the second start must print the 7 rows past the cap and nothing else, got %d lines: %q", len(next), next)
	}
	for _, line := range next {
		if strings.Contains(line, "more recorded") {
			t.Fatalf("no count line expected once everything fits: %q", line)
		}
	}
	if again := boot(t); len(again) != 0 {
		t.Fatalf("a third start reprinted %d lines", len(again))
	}
}

func TestBootPurgesOperatorActionsPastRetentionAfterSayingThem(t *testing.T) {
	t.Parallel()

	repo, boot := openJournalForBootTest(t)
	now := time.Now().UTC()
	recordForBootTest(t, repo, now.Add(-db.OperatorActionRetention-24*time.Hour), "users delete", nil, models.OperatorActionOutcomeOK, "")
	recordForBootTest(t, repo, now.Add(-24*time.Hour), "users create", nil, models.OperatorActionOutcomeOK, "")

	lines := boot(t)
	if len(lines) != 2 {
		t.Fatalf("a row past retention that was never reported is still said once, got %q", lines)
	}
	rows, _, err := repo.ListUnreported(context.Background(), 1<<30, 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("every row was reported, got %+v, %v", rows, err)
	}
	// Only the fresh row is left in the table, found by purging past the present.
	removed, err := repo.PurgeOlderThan(context.Background(), now.Add(time.Hour))
	if err != nil || removed != 1 {
		t.Fatalf("the table must hold exactly the fresh row after the boot purge, removed %d, %v", removed, err)
	}
}

func TestOperatorActionStartupMessagesCannotBeForgedByARow(t *testing.T) {
	t.Parallel()

	lines := operatorActionStartupMessages([]models.OperatorAction{{
		OccurredAt: time.Unix(0, 0).UTC(),
		Command:    "users delete\nlevel=ERROR forged",
		Outcome:    "ok\nforged",
		Flags:      "--x\r\nforged",
	}}, 1)
	if len(lines) != 1 || strings.ContainsAny(lines[0], "\r\n") {
		t.Fatalf("a row split or forged a log line: %q", lines)
	}
}
