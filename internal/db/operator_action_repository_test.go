package db

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func uintPtr(value uint) *uint { return &value }

// Migration 054 builds the journal on both engines. The target column carries no
// foreign key (a row outlives the account it names) and is nullable (a command
// that never resolved an account still records itself).
func TestMigration054OperatorActionsHoldARowForAnAccountThatDoesNotExist(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		database := store.open(t)
		repo := NewOperatorActionRepository(database)
		ctx := context.Background()
		now := time.Now().UTC()

		if err := repo.Record(ctx, models.OperatorAction{OccurredAt: now, Command: "users delete", TargetUserID: uintPtr(987654), Outcome: models.OperatorActionOutcomeOK}); err != nil {
			t.Fatalf("record a row naming an id that is no account: %v", err)
		}
		if err := repo.Record(ctx, models.OperatorAction{OccurredAt: now, Command: "repair symptom-names", Outcome: models.OperatorActionOutcomeRefused, Flags: "--apply"}); err != nil {
			t.Fatalf("record a row with no target: %v", err)
		}

		rows, total, err := repo.ListUnreported(ctx, 1<<20, 10)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if total != 2 || len(rows) != 2 {
			t.Fatalf("want 2 rows, got total=%d len=%d", total, len(rows))
		}
		if rows[0].TargetUserID == nil || *rows[0].TargetUserID != 987654 {
			t.Fatalf("the target id was not kept as written: %+v", rows[0])
		}
		if rows[1].TargetUserID != nil || rows[1].Flags != "--apply" {
			t.Fatalf("a row with no target must read back with a null target and its flags: %+v", rows[1])
		}
	})
}

// A finished command names its account only while the account exists, and a check
// that could not be made writes no row: a missing name would say the account is
// gone.
func TestOperatorActionRepositoryNamesOnlyAnAccountThatExists(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		database := store.open(t)
		repo := NewOperatorActionRepository(database)
		ctx := context.Background()
		account := models.User{Email: "journal-target@example.com", Role: models.RoleOwner, CreatedAt: time.Now().UTC()}
		if err := database.Create(&account).Error; err != nil {
			t.Fatalf("create the account: %v", err)
		}
		record := func(target *uint) error {
			return repo.RecordUnlessErased(ctx, models.OperatorAction{OccurredAt: time.Now(), Command: "reset-password", TargetUserID: target, Outcome: models.OperatorActionOutcomeOK})
		}

		for _, target := range []*uint{&account.ID, uintPtr(account.ID + 1000), nil} {
			if err := record(target); err != nil {
				t.Fatalf("record: %v", err)
			}
		}
		if err := record(uintPtr(0)); err == nil {
			t.Fatal("a row naming account 0 was recorded")
		}
		rows, _, err := repo.ListUnreported(ctx, 1<<20, 10)
		if err != nil || len(rows) != 3 {
			t.Fatalf("list: rows=%+v err=%v", rows, err)
		}
		if rows[0].TargetUserID == nil || *rows[0].TargetUserID != account.ID {
			t.Fatalf("a living account was not named: %+v", rows[0])
		}
		if rows[1].TargetUserID != nil || rows[2].TargetUserID != nil {
			t.Fatalf("a row names an account that does not exist: %+v", rows[1:])
		}

		if err := database.Exec("ALTER TABLE users RENAME TO users_away").Error; err != nil {
			t.Fatalf("make the account unreadable: %v", err)
		}
		if err := record(&account.ID); err == nil {
			t.Fatal("a row was written although its account could not be checked")
		}
		if _, total, err := repo.ListUnreported(ctx, 1<<20, 10); err != nil || total != 3 {
			t.Fatalf("rows after the failed check: total=%d err=%v, want 3", total, err)
		}
	})
}

func TestOperatorActionRepositoryRefusesAnEmptyCommand(t *testing.T) {
	repo := NewOperatorActionRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/journal-empty.db"))
	if err := repo.Record(context.Background(), models.OperatorAction{OccurredAt: time.Now(), Outcome: models.OperatorActionOutcomeOK}); err == nil {
		t.Fatal("a row with no command was recorded")
	}
}

// A row a start printed while its command still ran is printed again once the
// command has given it a result.
func TestOperatorActionRepositorySettlesAnOpenRow(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		repo := NewOperatorActionRepository(store.open(t))
		ctx := context.Background()
		began := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
		id, err := repo.Open(ctx, models.OperatorAction{OccurredAt: began, Command: "reencrypt-fields", Outcome: models.OperatorActionOutcomeFailed})
		if err != nil || id == 0 {
			t.Fatalf("open: id=%d err=%v", id, err)
		}
		if err := repo.Record(ctx, models.OperatorAction{OccurredAt: began, Command: "users create", Outcome: models.OperatorActionOutcomeRefused}); err != nil {
			t.Fatalf("record: %v", err)
		}
		if err := repo.MarkReported(ctx, []uint{id, id + 1}, began); err != nil {
			t.Fatalf("mark reported: %v", err)
		}

		ended := began.Add(time.Minute)
		if err := repo.Settle(ctx, id, models.OperatorActionOutcomeOK, ended); err != nil {
			t.Fatalf("settle: %v", err)
		}
		rows, total, err := repo.ListUnreported(ctx, 1<<20, 10)
		if err != nil || total != 1 || len(rows) != 1 {
			t.Fatalf("unreported after settling: total=%d rows=%+v err=%v", total, rows, err)
		}
		if rows[0].ID != id || rows[0].Outcome != models.OperatorActionOutcomeOK || !rows[0].OccurredAt.Equal(ended) {
			t.Fatalf("settled row = %+v", rows[0])
		}
		if err := repo.Settle(ctx, id+100, models.OperatorActionOutcomeOK, ended); err == nil {
			t.Fatal("settling a row that does not exist must fail")
		}
	})
}

func TestOperatorActionRepositoryReportsEachRowOnceAndKeepsALaterOne(t *testing.T) {
	repo := NewOperatorActionRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/journal-report.db"))
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	for index := range 3 {
		if err := repo.Record(ctx, models.OperatorAction{OccurredAt: base.Add(time.Duration(index) * time.Minute), Command: "users create", Outcome: models.OperatorActionOutcomeOK}); err != nil {
			t.Fatalf("record #%d: %v", index, err)
		}
	}

	through, err := repo.MaxUnreportedID(ctx)
	if err != nil || through == 0 {
		t.Fatalf("max unreported id = %d, %v", through, err)
	}
	// A row recorded after the boot read the high-water mark must stay unreported.
	if err := repo.Record(ctx, models.OperatorAction{OccurredAt: base.Add(time.Hour), Command: "webhook set", Outcome: models.OperatorActionOutcomeOK}); err != nil {
		t.Fatalf("record the late row: %v", err)
	}

	rows, total, err := repo.ListUnreported(ctx, through, 2)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if total != 3 || len(rows) != 2 || rows[0].Command != "users create" {
		t.Fatalf("want the 2 oldest of 3, got total=%d rows=%+v", total, rows)
	}
	if err := repo.MarkReported(ctx, []uint{rows[0].ID, rows[1].ID}, base.Add(2*time.Hour)); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if err := repo.MarkReported(ctx, nil, base.Add(2*time.Hour)); err != nil {
		t.Fatalf("marking no rows must be a no-op: %v", err)
	}

	rest, restTotal, err := repo.ListUnreported(ctx, 1<<20, 10)
	if err != nil {
		t.Fatalf("list after mark: %v", err)
	}
	if restTotal != 2 || len(rest) != 2 || rest[1].Command != "webhook set" {
		t.Fatalf("only the unprinted third row and the late row may remain unreported, got total=%d rows=%+v", restTotal, rest)
	}
}

// A journal that cannot be read is an error, never an empty list: a boot that
// read nothing would mark nothing and report nothing.
func TestOperatorActionRepositoryCarriesAReadFailureOutward(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/journal-unreadable.db")
	repo := NewOperatorActionRepository(database)
	ctx := context.Background()
	if err := database.Exec("DROP TABLE operator_actions").Error; err != nil {
		t.Fatalf("drop the journal: %v", err)
	}

	if _, err := repo.MaxUnreportedID(ctx); err == nil {
		t.Fatal("MaxUnreportedID answered over a table it could not read")
	}
	if _, _, err := repo.ListUnreported(ctx, 1<<20, 10); err == nil {
		t.Fatal("ListUnreported answered over a table it could not read")
	}
}

func TestOperatorActionRepositoryPurgesOnlyRowsOlderThanTheCutoff(t *testing.T) {
	repo := NewOperatorActionRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/journal-purge.db"))
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for command, age := range map[string]time.Duration{"old": OperatorActionRetention + time.Hour, "fresh": OperatorActionRetention - time.Hour} {
		if err := repo.Record(ctx, models.OperatorAction{OccurredAt: now.Add(-age), Command: command, Outcome: models.OperatorActionOutcomeOK}); err != nil {
			t.Fatalf("record %s: %v", command, err)
		}
	}

	removed, err := repo.PurgeOlderThan(ctx, now.Add(-OperatorActionRetention))
	if err != nil || removed != 1 {
		t.Fatalf("purge removed %d rows, %v; want exactly the old one", removed, err)
	}
	rows, _, err := repo.ListUnreported(ctx, 1<<20, 10)
	if err != nil || len(rows) != 1 || rows[0].Command != "fresh" {
		t.Fatalf("the fresh row must survive the purge: %+v, %v", rows, err)
	}
}
