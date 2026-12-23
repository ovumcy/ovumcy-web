package db

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func openStoredDayLimitSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "day-limit.db")))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return database
}

func TestStoredDayLimitHoldsOnSQLite(t *testing.T) {
	assertStoredDayLimitHolds(t, openStoredDayLimitSQLite(t))
}

func TestStoredDayLimitHoldsOnPostgres(t *testing.T) {
	assertStoredDayLimitHolds(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
}

// seedStoredDays gives the account count bare days, one after another from
// first, as one statement.
func seedStoredDays(t *testing.T, database *gorm.DB, userID uint, first time.Time, count int) {
	t.Helper()
	rows := make([]models.DailyLog, 0, count)
	for index := range count {
		rows = append(rows, models.DailyLog{UserID: userID, Date: first.AddDate(0, 0, index), Flow: models.FlowNone, Mood: 3})
	}
	if err := database.CreateInBatches(rows, 500).Error; err != nil {
		t.Fatalf("seed %d days: %v", count, err)
	}
}

func storedDays(t *testing.T, database *gorm.DB, userID uint) int64 {
	t.Helper()
	var count int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
		t.Fatalf("count days: %v", err)
	}
	return count
}

// assertStoredDayLimitHolds walks one account to the limit through the writes an
// owner has, so the seeding is paid for once.
func assertStoredDayLimitHolds(t *testing.T, database *gorm.DB) {
	const limit = models.MaxStoredDaysPerOwner
	repos := NewRepositories(database)
	runner := ownerSessionTxRunner(repos)
	days := services.NewDayServiceWithTx(repos.DailyLogs, repos.Users, runner)
	symptoms := services.NewSymptomService(repos.Symptoms)
	imports := services.NewImportService(repos.DailyLogs, repos.Users, symptoms, runner)
	imports.BindSymptomsInTx(func(tx services.DayLogRepository) services.ImportSymptomReconciler {
		return symptoms.OnCheckedTransaction(tx.(*DailyLogRepository).SymptomRepository())
	})

	const free = 3
	first := time.Date(1950, time.January, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, time.March, 12, 0, 0, 0, 0, time.UTC)
	newDay := func(index int) time.Time { return time.Date(2025, time.June, 1+index, 0, 0, 0, 0, time.UTC) }
	userID := createDailyLogTestUser(t, database, "day-limit@example.com")
	neighbour := createDailyLogTestUser(t, database, "day-limit-neighbour@example.com")
	seedStoredDays(t, database, userID, first, limit-free)
	session := services.WithOwnerSession(context.Background(), userID, 1)
	mood := services.DayEntryInput{Flow: models.FlowNone, Mood: 4}
	save := func(day time.Time, input services.DayEntryInput) error {
		_, err := days.UpsertDayEntryWithAutoFillAt(session, userID, day, input, now, time.UTC)
		return err
	}
	restore := func(dates ...time.Time) (services.ImportResult, error) {
		entries := make([]string, 0, len(dates))
		for _, date := range dates {
			entries = append(entries, fmt.Sprintf(`{"date":%q,"mood_rating":2,"other_symptoms":["Limit residue"]}`, date.Format("2006-01-02")))
		}
		return imports.ImportJSON(session, userID, []byte(`{"entries":[`+strings.Join(entries, ",")+`]}`), time.UTC)
	}
	assertStored := func(want int64) {
		t.Helper()
		if got := storedDays(t, database, userID); got != want {
			t.Fatalf("the account stores %d days, want %d", got, want)
		}
	}

	// A restore that does not fit is refused whole, its symptom included.
	if _, err := restore(newDay(0), newDay(1), newDay(2), newDay(3)); !errors.Is(err, services.ErrImportTooManyDays) {
		t.Fatalf("a restore past the limit: err = %v, want ErrImportTooManyDays", err)
	}
	assertStored(limit - free)
	var custom int64
	if err := database.Model(&models.SymptomType{}).Where("user_id = ? AND is_builtin = ?", userID, false).Count(&custom).Error; err != nil || custom != 0 {
		t.Fatalf("the refused restore left %d custom symptoms (err %v)", custom, err)
	}

	// Parallel saves and restores of different new days take the free places
	// and not one more.
	start := make(chan struct{})
	outcomes := make([]error, 4*free)
	var wait sync.WaitGroup
	for index := range outcomes {
		wait.Go(func() {
			<-start
			if index%2 == 0 {
				outcomes[index] = save(newDay(index), mood)
				return
			}
			_, outcomes[index] = restore(newDay(index))
		})
	}
	close(start)
	wait.Wait()
	written := 0
	for index, err := range outcomes {
		switch {
		case err == nil:
			written++
		case !errors.Is(err, services.ErrStoredDayLimit) && !errors.Is(err, services.ErrImportTooManyDays):
			t.Fatalf("parallel write %d: %v", index, err)
		}
	}
	if written != free {
		t.Fatalf("%d parallel writes succeeded with %d places free", written, free)
	}
	assertStored(limit)

	// At the limit: another account is untouched, stored days stay editable, a
	// period auto-fill behind such an edit stops without failing it, and a
	// restore of days the account has goes through.
	if _, err := days.UpsertDayEntryWithAutoFillAt(services.WithOwnerSession(context.Background(), neighbour, 1), neighbour, newDay(0), mood, now, time.UTC); err != nil {
		t.Fatalf("another account's new day: %v", err)
	}
	lastSeeded := first.AddDate(0, 0, limit-free-1)
	if err := save(lastSeeded, services.DayEntryInput{IsPeriod: true, Flow: models.FlowLight}); err != nil {
		t.Fatalf("mark a stored day as a period at the limit: %v", err)
	}
	if entry, found, err := repos.DailyLogs.FindByUserAndDayRange(session, userID, lastSeeded, lastSeeded.AddDate(0, 0, 1)); err != nil || !found || !entry.IsPeriod {
		t.Fatalf("the edited day: found=%v period=%v err=%v", found, entry.IsPeriod, err)
	}
	if result, err := restore(first, first.AddDate(0, 0, 1)); err != nil || result.Skipped != 2 {
		t.Fatalf("restore of stored days: %+v, %v", result, err)
	}
	if err := save(newDay(50), mood); !errors.Is(err, services.ErrStoredDayLimit) {
		t.Fatalf("a new day at the limit: err = %v, want ErrStoredDayLimit", err)
	}
	if err := days.MarkCycleStartManually(session, userID, now.AddDate(0, 0, -1), now, time.UTC, services.ManualCycleStartOptions{}); !errors.Is(err, services.ErrStoredDayLimit) {
		t.Fatalf("a cycle start on a new day at the limit: err = %v, want ErrStoredDayLimit", err)
	}
	assertStored(limit)

	// Settings and onboarding keep the start they save and fill no day.
	started := now.AddDate(0, 0, -2)
	if err := repos.Users.UpdateCycleSettingsMovingPeriodStart(session, userID, map[string]any{"last_period_start": started}, models.PeriodStartMove{FillDays: []time.Time{started}}); err != nil {
		t.Fatalf("move the period start at the limit: %v", err)
	}
	if _, hasStart := ownerDataLeftAfterWipe(t, database, userID); !hasStart {
		t.Fatal("the period start was not saved at the limit")
	}
	assertStored(limit)

	// An account already past the limit edits and deletes, and gets its place
	// back only under the limit.
	seedStoredDays(t, database, userID, time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC), 1)
	if err := save(first, mood); err != nil {
		t.Fatalf("edit a stored day past the limit: %v", err)
	}
	for step, wantErr := range []error{services.ErrStoredDayLimit, nil} {
		if err := days.DeleteDayEntry(session, userID, first.AddDate(0, 0, step+1), time.UTC); err != nil {
			t.Fatalf("delete a stored day: %v", err)
		}
		if err := save(newDay(60), mood); !errors.Is(err, wantErr) {
			t.Fatalf("a new day after %d deletes: err = %v, want %v", step+1, err, wantErr)
		}
	}
	assertStored(limit)
}

// A failed check writes nothing, and a history read that lost a query or its
// turn is an error, never a shorter history.
func TestStoredDayChecksAndHistoryReadsSurfaceTheirFailures(t *testing.T) {
	database := openStoredDayLimitSQLite(t)
	repo := NewRepositories(database).DailyLogs
	userID := createDailyLogTestUser(t, database, "failed-checks@example.com")
	first := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	seedStoredDays(t, database, userID, first, 1)

	queryFailed := errors.New("query failed")
	var failOn int
	var queries int
	if err := database.Callback().Query().Before("gorm:query").Register("test:fail_nth", func(tx *gorm.DB) {
		if queries++; queries == failOn {
			_ = tx.AddError(queryFailed)
		}
	}); err != nil {
		t.Fatalf("register the failing query: %v", err)
	}
	fails := func(name string, query int, call func() error) {
		t.Helper()
		queries, failOn = 0, query
		err := call()
		failOn = 0
		if !errors.Is(err, queryFailed) {
			t.Errorf("%s with query %d failed: err = %v, want the failure", name, query, err)
		}
	}
	entry := func() *models.DailyLog {
		return &models.DailyLog{UserID: userID, Date: first.AddDate(0, 0, 1), Mood: 3}
	}
	for query := 1; query <= 2; query++ { // the owner's row, then the count
		fails("Create", query, func() error { return repo.Create(context.Background(), entry()) })
		fails("createPeriodDayIfRoom", query, func() error { return createPeriodDayIfRoom(database, entry()) })
	}
	for query := 1; query <= 2; query++ { // the days, then which have a note
		fails("ListByUser", query, func() error {
			_, err := repo.ListByUser(context.Background(), userID)
			return err
		})
	}
	if got := storedDays(t, database, userID); got != 1 {
		t.Fatalf("the failed writes left %d days, want 1", got)
	}

	gate := historygate.New(1)
	release, err := gate.Acquire(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	waiting, end := gate.Bind(expired)
	defer end()
	if logs, err := repo.ListByUser(waiting, userID); !errors.Is(err, context.Canceled) || logs != nil {
		t.Fatalf("a read whose turn never came = %d days, %v", len(logs), err)
	}
}

// A history read leaves the text of the notes out, says which days have one,
// and what it returns cannot be saved over them.
func TestHistoryReadsLeaveNotesOutAndSaveRefusesThem(t *testing.T) {
	assertHistoryReadsLeaveNotesOut(t, openStoredDayLimitSQLite(t))
}

func TestHistoryReadsLeaveNotesOutOnPostgres(t *testing.T) {
	assertHistoryReadsLeaveNotesOut(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
}

func assertHistoryReadsLeaveNotesOut(t *testing.T, database *gorm.DB) {
	ctx := context.Background()
	repo := NewRepositories(database).DailyLogs
	userID := createDailyLogTestUser(t, database, "slim-history@example.com")
	first := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	var blanks strings.Builder
	for character := range unicode.MaxRune {
		if unicode.IsSpace(character) {
			blanks.WriteRune(character)
		}
	}
	notes := []string{"text", "", blanks.String(), "\u3000x\u3000"}
	for index, note := range notes {
		if err := repo.Create(ctx, &models.DailyLog{UserID: userID, Date: first.AddDate(0, 0, index), Mood: 3, Notes: note}); err != nil {
			t.Fatalf("create day %d: %v", index, err)
		}
	}

	logs, err := repo.ListByUser(ctx, userID)
	if err != nil || len(logs) != len(notes) {
		t.Fatalf("ListByUser: %d days, %v", len(logs), err)
	}
	for index, entry := range logs {
		if want := strings.TrimSpace(notes[index]) != ""; entry.Notes != "" || entry.NoteLeftOut != want || entry.Mood != 3 {
			t.Fatalf("day %d: notes=%q left out=%v mood=%d, want no text and left out=%v", index, entry.Notes, entry.NoteLeftOut, entry.Mood, want)
		}
	}

	if err := repo.Save(ctx, &logs[0]); err == nil {
		t.Fatal("a day read without its note was saved")
	}
	full, err := repo.ListByUserDayRange(ctx, userID, first, first.AddDate(0, 0, 1))
	if err != nil || len(full) != 1 || full[0].Notes != notes[0] || full[0].NoteLeftOut {
		t.Fatalf("ListByUserDayRange: %+v, %v", full, err)
	}
}
