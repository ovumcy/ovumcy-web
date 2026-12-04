package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func createDailyLogTestUser(t *testing.T, database *gorm.DB, email string) uint {
	t.Helper()
	if err := database.Exec(
		`INSERT INTO users (email, password_hash, role, created_at) VALUES (?, ?, 'owner', CURRENT_TIMESTAMP)`,
		email, "test-hash",
	).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}
	var row struct {
		ID uint `gorm:"column:id"`
	}
	if err := database.Raw(`SELECT id FROM users WHERE email = ?`, email).Scan(&row).Error; err != nil {
		t.Fatalf("load user id: %v", err)
	}
	if row.ID == 0 {
		t.Fatal("expected non-zero user id")
	}
	return row.ID
}

// TestDailyLogRepositoryRangeQueriesAndWhitelist covers the daily-log read
// paths (including the FindByUserAndDayRange column whitelist that carries
// pregnancy_test), range/period filtering and ordering, save, and range delete.
// requireNoErr fails the test immediately when err is non-nil. Extracting the
// repeated `if err != nil { t.Fatalf }` blocks out of the long repository
// integration scenarios keeps their cyclomatic complexity in range without
// splitting a single coherent round-trip across many test functions.
func requireNoErr(t *testing.T, err error, context string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", context, err)
	}
}

func TestDailyLogRepositoryRangeQueriesAndWhitelist(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "daily.db"))
	userID := createDailyLogTestUser(t, database, "daily-log-repo@example.com")
	repo := NewDailyLogRepository(database)

	day := func(d int) time.Time { return time.Date(2026, time.June, d, 0, 0, 0, 0, time.UTC) }
	mk := func(d int, mutate func(*models.DailyLog)) *models.DailyLog {
		entry := &models.DailyLog{
			UserID:          userID,
			Date:            day(d),
			Flow:            "none",
			SexActivity:     "none",
			CervicalMucus:   "none",
			PregnancyTest:   "none",
			CycleFactorKeys: []string{},
			SymptomIDs:      []uint{},
		}
		if mutate != nil {
			mutate(entry)
		}
		return entry
	}

	requireNoErr(t, repo.Create(context.Background(), mk(1, func(e *models.DailyLog) { e.IsPeriod = true })), "create d1")
	requireNoErr(t, repo.Create(context.Background(), mk(5, func(e *models.DailyLog) { e.PregnancyTest = "positive" })), "create d5")
	requireNoErr(t, repo.Create(context.Background(), mk(10, func(e *models.DailyLog) { e.IsPeriod = true; e.CycleStart = true })), "create d10")

	// FindByUserAndDayRange returns the pregnancy_test value via its column
	// whitelist (regression guard: a missing column silently reads as empty).
	entry, found, err := repo.FindByUserAndDayRange(context.Background(), userID, day(5), day(6))
	requireNoErr(t, err, "find d5")
	if !found {
		t.Fatal("expected d5 to be found")
	}
	if entry.PregnancyTest != "positive" {
		t.Fatalf("expected pregnancy_test=positive to round-trip via read whitelist, got %q", entry.PregnancyTest)
	}

	// Empty range reports not-found.
	if _, found, _ := repo.FindByUserAndDayRange(context.Background(), userID, day(20), day(21)); found {
		t.Fatal("expected empty range to report not found")
	}

	// ListByUserDayRange returns the window in DESC order.
	window, err := repo.ListByUserDayRange(context.Background(), userID, day(1), day(11))
	requireNoErr(t, err, "list day range")
	if len(window) != 3 {
		t.Fatalf("expected 3 logs in window, got %d", len(window))
	}
	if !window[0].Date.Equal(day(10)) || !window[2].Date.Equal(day(1)) {
		t.Fatalf("expected DESC date order [10..1], got %s..%s", window[0].Date, window[2].Date)
	}

	// ListByUserRange honors the lower bound only.
	fromD5 := day(5)
	ranged, err := repo.ListByUserRange(context.Background(), userID, &fromD5, nil)
	requireNoErr(t, err, "list range")
	if len(ranged) != 2 {
		t.Fatalf("expected 2 logs from d5 onward, got %d", len(ranged))
	}

	// Save persists a mutation on an existing row.
	entry.Notes = "updated note"
	requireNoErr(t, repo.Save(context.Background(), &entry), "save")
	if updated, _, _ := repo.FindByUserAndDayRange(context.Background(), userID, day(5), day(6)); updated.Notes != "updated note" {
		t.Fatalf("expected Save to persist note, got %q", updated.Notes)
	}

	// DeleteByUserAndDayRange removes the [d1, d5) window (only d1).
	requireNoErr(t, repo.DeleteByUserAndDayRange(context.Background(), userID, day(1), day(5)), "delete range")
	remaining, err := repo.ListByUser(context.Background(), userID)
	requireNoErr(t, err, "list by user")
	if len(remaining) != 2 {
		t.Fatalf("expected 2 logs after deleting d1, got %d", len(remaining))
	}
}

// TestDailyLogWriteScopedToUser proves the daily-log write path is scoped to the
// row's owner: owner B cannot overwrite or mutate owner A's row by presenting an
// entry that carries A's row ID but B's user_id. It locks the user_id guard on
// Save() and UpdateSymptomIDs() — defense-in-depth for the household multi-owner
// isolation boundary. Without the guard, both methods write by GORM primary key
// alone (Save via an unscoped upsert, UpdateSymptomIDs via an unscoped update)
// and silently reassign/mutate A's row across owners.
func TestDailyLogWriteScopedToUser(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "daily-write-scope.db"))
	ownerA := createDailyLogTestUser(t, database, "daily-write-owner-a@example.com")
	ownerB := createDailyLogTestUser(t, database, "daily-write-owner-b@example.com")
	repo := NewDailyLogRepository(database)

	// Owner A persists row R with distinctive, non-default field values.
	rowR := &models.DailyLog{
		UserID:          ownerA,
		Date:            time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC),
		IsPeriod:        true,
		Flow:            models.FlowHeavy,
		Mood:            3,
		SexActivity:     models.SexActivityNone,
		CervicalMucus:   models.CervicalMucusNone,
		PregnancyTest:   models.PregnancyTestNone,
		BBT:             new(36.6),
		CycleFactorKeys: []string{},
		SymptomIDs:      []uint{11, 22},
		Notes:           "owner A private note",
	}
	requireNoErr(t, repo.Create(context.Background(), rowR), "create row R for owner A")
	if rowR.ID == 0 {
		t.Fatal("expected persisted row R to have a non-zero id")
	}

	// reloadR reads R straight back by primary key (owner-agnostic) so we observe
	// the raw persisted state regardless of which owner the row was reassigned to.
	reloadR := func() models.DailyLog {
		var got models.DailyLog
		if err := database.First(&got, rowR.ID).Error; err != nil {
			t.Fatalf("reload row R by id %d: %v", rowR.ID, err)
		}
		return got
	}

	// Owner B attempts to overwrite R via Save, claiming R's ID under B's user_id.
	attackSave := models.DailyLog{
		ID:              rowR.ID,
		UserID:          ownerB,
		Date:            rowR.Date,
		IsPeriod:        false,
		Flow:            models.FlowNone,
		Mood:            0,
		SexActivity:     models.SexActivityNone,
		CervicalMucus:   models.CervicalMucusNone,
		PregnancyTest:   models.PregnancyTestNone,
		CycleFactorKeys: []string{},
		SymptomIDs:      []uint{},
		Notes:           "overwritten by owner B",
	}
	// With the guard this matches zero rows (user_id=B AND id=R) and is a clean
	// no-op; it must not error and must not touch A's row.
	requireNoErr(t, repo.Save(context.Background(), &attackSave), "cross-owner Save attempt")

	afterSave := reloadR()
	if afterSave.UserID != ownerA {
		t.Fatalf("cross-owner Save reassigned row R: user_id=%d, want owner A=%d", afterSave.UserID, ownerA)
	}
	if afterSave.Notes != "owner A private note" || !afterSave.IsPeriod || afterSave.Flow != models.FlowHeavy || afterSave.Mood != 3 {
		t.Fatalf("cross-owner Save mutated row R fields: got %+v", afterSave)
	}

	// Owner B attempts to overwrite R's symptom_ids via UpdateSymptomIDs.
	attackSym := models.DailyLog{
		ID:         rowR.ID,
		UserID:     ownerB,
		SymptomIDs: []uint{99, 99, 99},
	}
	requireNoErr(t, repo.UpdateSymptomIDs(context.Background(), &attackSym), "cross-owner UpdateSymptomIDs attempt")

	afterSym := reloadR()
	if afterSym.UserID != ownerA {
		t.Fatalf("cross-owner UpdateSymptomIDs reassigned row R: user_id=%d, want owner A=%d", afterSym.UserID, ownerA)
	}
	if len(afterSym.SymptomIDs) != 2 || afterSym.SymptomIDs[0] != 11 || afterSym.SymptomIDs[1] != 22 {
		t.Fatalf("cross-owner UpdateSymptomIDs mutated row R symptom_ids: got %v, want [11 22]", afterSym.SymptomIDs)
	}
}

// TestDailyLogWriteRefusesZeroOwner proves Save and UpdateSymptomIDs treat a
// zero UserID as invalid input rather than a wildcard. Without the guard,
// Where("user_id = ?", 0) ordinarily matches zero rows (no user is ever id 0)
// and both methods return nil — a silent no-op indistinguishable from a
// successful write of an entry nobody asked to persist.
func TestDailyLogWriteRefusesZeroOwner(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "daily-write-zero-owner.db"))
	repo := NewDailyLogRepository(database)

	zeroSave := &models.DailyLog{ID: 1, UserID: 0, Date: time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)}
	if err := repo.Save(context.Background(), zeroSave); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("Save with UserID==0: got %v, want ErrDailyLogOwnerRequired", err)
	}

	zeroSym := &models.DailyLog{ID: 1, UserID: 0, SymptomIDs: []uint{1}}
	if err := repo.UpdateSymptomIDs(context.Background(), zeroSym); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("UpdateSymptomIDs with UserID==0: got %v, want ErrDailyLogOwnerRequired", err)
	}

	// Create and CreateBatch must refuse a zero-owner row too: a row with no
	// owner can never be reached by an owner-scoped read or by account erasure,
	// so it would sit in the table forever instead of failing loudly here.
	zeroCreate := &models.DailyLog{UserID: 0, Date: time.Date(2026, time.June, 2, 0, 0, 0, 0, time.UTC)}
	if err := repo.Create(context.Background(), zeroCreate); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("Create with UserID==0: got %v, want ErrDailyLogOwnerRequired", err)
	}

	owner := createDailyLogTestUser(t, database, "daily-write-zero-owner-batch@example.com")
	zeroBatch := []models.DailyLog{
		{UserID: owner, Date: time.Date(2026, time.June, 3, 0, 0, 0, 0, time.UTC)},
		{UserID: 0, Date: time.Date(2026, time.June, 4, 0, 0, 0, 0, time.UTC)},
	}
	if err := repo.CreateBatch(context.Background(), zeroBatch); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("CreateBatch with a zero-owner entry: got %v, want ErrDailyLogOwnerRequired", err)
	}
	logs, err := repo.ListByUser(context.Background(), owner)
	if err != nil {
		t.Fatalf("list after refused batch: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("expected the whole batch refused (none written), got %d rows", len(logs))
	}
}

// EarliestDateByUser bounds the owner's calendar (WEB-230): it answers for the
// named owner only, reports "none" for an owner with no rows, and refuses a
// zero owner instead of answering for the whole table.
func TestDailyLogEarliestDateByUserIsOwnerScoped(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "daily-earliest.db"))
	owner := createDailyLogTestUser(t, database, "daily-earliest-owner@example.com")
	other := createDailyLogTestUser(t, database, "daily-earliest-other@example.com")
	empty := createDailyLogTestUser(t, database, "daily-earliest-empty@example.com")
	repo := NewDailyLogRepository(database)
	ctx := context.Background()

	for _, entry := range []models.DailyLog{
		{UserID: owner, Date: time.Date(2024, time.May, 9, 0, 0, 0, 0, time.UTC)},
		{UserID: owner, Date: time.Date(2019, time.February, 3, 0, 0, 0, 0, time.UTC)},
		{UserID: owner, Date: time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)},
		{UserID: other, Date: time.Date(2011, time.July, 7, 0, 0, 0, 0, time.UTC)},
	} {
		entry.Flow, entry.SexActivity, entry.CervicalMucus = models.FlowNone, models.SexActivityNone, models.CervicalMucusNone
		requireNoErr(t, repo.Create(ctx, &entry), "seed day")
	}

	earliest, found, err := repo.EarliestDateByUser(ctx, owner)
	requireNoErr(t, err, "earliest for owner")
	if !found || earliest.Format("2006-01-02") != "2019-02-03" {
		t.Fatalf("owner earliest = %s (found %v), want 2019-02-03", earliest.Format("2006-01-02"), found)
	}

	if _, found, err := repo.EarliestDateByUser(ctx, empty); err != nil || found {
		t.Fatalf("owner with no rows: found %v, err %v; want none", found, err)
	}

	if _, _, err := repo.EarliestDateByUser(ctx, 0); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("zero owner: got %v, want ErrDailyLogOwnerRequired", err)
	}

	requireNoErr(t, database.Migrator().DropTable(&models.DailyLog{}), "drop daily logs")
	if _, found, err := repo.EarliestDateByUser(ctx, owner); err == nil || found {
		t.Fatalf("failed read: found %v, err %v; want an error", found, err)
	}
}

// An absent owner is invalid input, never an unscoped query: every owner-keyed
// read and the day delete refuse a zero userID, and the refused delete leaves
// stored days alone.
func TestDailyLogOwnerKeyedReadsAndDeleteRefuseAZeroOwner(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "daily-zero-owner.db"))
	owner := createDailyLogTestUser(t, database, "daily-zero-owner@example.com")
	repo := NewDailyLogRepository(database)
	ctx := context.Background()
	day := time.Date(2025, time.March, 4, 0, 0, 0, 0, time.UTC)
	next := day.AddDate(0, 0, 1)
	seed := models.DailyLog{UserID: owner, Date: day, Flow: models.FlowNone, SexActivity: models.SexActivityNone, CervicalMucus: models.CervicalMucusNone}
	requireNoErr(t, repo.Create(ctx, &seed), "seed day")

	if _, err := repo.ListByUser(ctx, 0); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("ListByUser: got %v, want ErrDailyLogOwnerRequired", err)
	}
	if _, err := repo.ListByUserRange(ctx, 0, &day, &next); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("ListByUserRange: got %v, want ErrDailyLogOwnerRequired", err)
	}
	if _, err := repo.ListByUserDayRange(ctx, 0, day, next); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("ListByUserDayRange: got %v, want ErrDailyLogOwnerRequired", err)
	}
	if _, found, err := repo.FindByUserAndDayRange(ctx, 0, day, next); found || !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("FindByUserAndDayRange: found %v, err %v; want ErrDailyLogOwnerRequired", found, err)
	}
	if _, found, err := repo.FindByUserAndDayRangeForUpdate(ctx, 0, day, next); found || !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("FindByUserAndDayRangeForUpdate: found %v, err %v; want ErrDailyLogOwnerRequired", found, err)
	}
	if err := repo.DeleteByUserAndDayRange(ctx, 0, day, next); !errors.Is(err, ErrDailyLogOwnerRequired) {
		t.Fatalf("DeleteByUserAndDayRange: got %v, want ErrDailyLogOwnerRequired", err)
	}
	if _, found, err := repo.FindByUserAndDayRange(ctx, owner, day, next); err != nil || !found {
		t.Fatalf("owner day after refused delete: found %v, err %v; want it kept", found, err)
	}
}
