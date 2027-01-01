package services

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// A person who moves to a new server answers the setup first and restores the
// backup second. The setup has written the days of the period it was told about
// by then, and the backup holds the same days as the person recorded them.

type setupDaysAccount struct {
	t            *testing.T
	database     *gorm.DB
	repositories *db.Repositories
	days         *DayService
	symptoms     *SymptomService
	restore      *ImportService
	userID       uint
}

var setupDaysNow = time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)

func setupDay(day int) time.Time {
	return time.Date(2026, time.December, day, 0, 0, 0, 0, time.UTC)
}

// newSetupDaysAccount finishes the setup with a last period that began on
// 12 December and lasts five days.
func newSetupDaysAccount(t *testing.T, open func(*testing.T) (*DayService, *gorm.DB), autoFill bool) setupDaysAccount {
	t.Helper()
	_, database := open(t)
	repositories := db.NewRepositories(database)
	dayService := NewDayServiceWithTx(repositories.DailyLogs, repositories.Users, func(ctx context.Context, fn func(DayLogRepository) error) error {
		return repositories.DailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error { return fn(tx) })
	})
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "restore-after-setup@example.com")
	if err := repositories.Users.UpdateByID(context.Background(), user.ID, map[string]any{
		"auto_period_fill":     autoFill,
		"period_length":        5,
		"last_period_start":    setupDay(12),
		"onboarding_completed": false,
	}); err != nil {
		t.Fatalf("save the setup answers: %v", err)
	}
	if _, err := NewOnboardingService(repositories.Users).CompleteOnboardingForUser(context.Background(), user.ID, setupDaysNow, time.UTC, ""); err != nil {
		t.Fatalf("complete the setup: %v", err)
	}
	return setupDaysAccount{
		t: t, database: database, repositories: repositories, days: dayService, symptoms: symptomService,
		restore: newImportServiceIntegration(t, database, symptomService), userID: user.ID,
	}
}

func (account setupDaysAccount) restoreFile(entries ...string) ImportResult {
	account.t.Helper()
	file := `{"entries":[` + strings.Join(entries, ",") + `]}`
	result, err := account.restore.importAt(ownerCtx(account.userID), account.userID, []byte(file), setupDaysNow, time.UTC)
	if err != nil {
		account.t.Fatalf("restore: %v", err)
	}
	return result
}

// stored lists the account's December days as "day flow temperature mood note
// symptoms marks".
func (account setupDaysAccount) stored() []string {
	account.t.Helper()
	logs, err := account.repositories.DailyLogs.ListByUserDayRange(context.Background(), account.userID, setupDay(1), setupDay(31))
	if err != nil {
		account.t.Fatalf("read the days: %v", err)
	}
	catalog, err := account.symptoms.FetchSymptoms(context.Background(), account.userID)
	if err != nil {
		account.t.Fatalf("read the symptoms: %v", err)
	}
	names := make(map[uint]string, len(catalog))
	for _, symptom := range catalog {
		names[symptom.ID] = symptom.Name
	}
	rows := make([]string, 0, len(logs))
	for index := len(logs) - 1; index >= 0; index-- {
		entry := logs[index]
		parts := []string{entry.Date.Format("02")}
		if entry.IsPeriod {
			parts = append(parts, "period", entry.Flow)
		}
		if entry.BBT != nil {
			parts = append(parts, fmt.Sprintf("%.2f", *entry.BBT))
		}
		if entry.Mood != 0 {
			parts = append(parts, fmt.Sprintf("mood%d", entry.Mood))
		}
		for _, id := range entry.SymptomIDs {
			parts = append(parts, names[id])
		}
		if entry.Notes != "" {
			parts = append(parts, entry.Notes)
		}
		if entry.CycleStart {
			parts = append(parts, "start")
		}
		if entry.IsUncertain {
			parts = append(parts, "uncertain")
		}
		rows = append(rows, strings.Join(parts, " "))
	}
	return rows
}

func (account setupDaysAccount) requireStored(want ...string) {
	account.t.Helper()
	if got := account.stored(); !reflect.DeepEqual(got, want) {
		account.t.Errorf("stored days:\n got %q\nwant %q", got, want)
	}
}

func (account setupDaysAccount) requireResult(got ImportResult, want ImportResult) {
	account.t.Helper()
	if got != want {
		account.t.Errorf("restore answered %+v, want %+v", got, want)
	}
}

const (
	backupDay12 = `{"date":"2026-12-12","period":true,"flow":"heavy","cycle_start":true,"bbt":36.4,"mood_rating":2,"symptoms":{"cramps":true},"notes":"first"}`
	backupDay13 = `{"date":"2026-12-13","period":true,"flow":"medium","bbt":36.5,"other_symptoms":["Left knee"],"notes":"second"}`
	backupDay14 = `{"date":"2026-12-14","period":true,"flow":"light"}`
	backupDay15 = `{"date":"2026-12-15","period":false,"mood_rating":4,"notes":"over already"}`
	backupDay17 = `{"date":"2026-12-17","period":false,"notes":"after"}`
)

func TestARestoreFillsTheDaysTheSetupWrote(t *testing.T) {
	restoreFillsTheDaysTheSetupWrote(t, newDayServiceIntegration)
}

func TestARestoreFillsTheDaysTheSetupWrotePostgres(t *testing.T) {
	restoreFillsTheDaysTheSetupWrote(t, newDayServicePostgresIntegration)
}

func restoreFillsTheDaysTheSetupWrote(t *testing.T, open func(*testing.T) (*DayService, *gorm.DB)) {
	t.Run("auto-fill on", func(t *testing.T) {
		account := newSetupDaysAccount(t, open, true)
		account.requireStored("12 period none start", "13 period none", "14 period none", "15 period none", "16 period none")
		file := []string{backupDay12, backupDay13, backupDay14, backupDay15, backupDay17}

		account.requireResult(account.restoreFile(file...), ImportResult{Added: 5})
		restored := []string{
			"12 period heavy 36.40 mood2 Cramps first start",
			"13 period medium 36.50 Left knee second",
			"14 period light",
			"15 mood4 over already",
			"16 period none",
			"17 after",
		}
		account.requireStored(restored...)

		// The days are the person's own now: a second run changes nothing.
		account.requireResult(account.restoreFile(file...), ImportResult{Skipped: 5})
		account.requireResult(account.restoreFile(
			`{"date":"2026-12-12","period":true,"flow":"light","notes":"other"}`,
			`{"date":"2026-12-14","period":true,"flow":"heavy","notes":"other"}`,
		), ImportResult{Skipped: 2})
		account.requireStored(restored...)
	})

	t.Run("auto-fill off", func(t *testing.T) {
		account := newSetupDaysAccount(t, open, false)
		account.requireStored("12 period none start")

		account.requireResult(account.restoreFile(backupDay12, backupDay13), ImportResult{Added: 2})
		restored := []string{"12 period heavy 36.40 mood2 Cramps first start", "13 period medium 36.50 Left knee second"}
		account.requireStored(restored...)
		account.requireResult(account.restoreFile(backupDay12, backupDay13), ImportResult{Skipped: 2})
		account.requireStored(restored...)
	})

	t.Run("the account's own backup leaves its filled days the fill's", func(t *testing.T) {
		account := newSetupDaysAccount(t, open, true)
		account.requireResult(account.restoreFile(
			`{"date":"2026-12-12","period":true,"flow":"none","cycle_start":true}`,
			`{"date":"2026-12-13","period":true,"flow":"none"}`,
			`{"date":"2026-12-14","period":true,"flow":"none"}`,
			`{"date":"2026-12-15","period":true,"flow":"none"}`,
			`{"date":"2026-12-16","period":true,"flow":"none"}`,
		), ImportResult{Skipped: 5})
		if _, err := account.days.UpsertDayEntryWithAutoFillAt(ownerCtx(account.userID), account.userID, setupDay(12), DayEntryInput{Flow: models.FlowNone}, setupDaysNow, time.UTC); err != nil {
			t.Fatalf("un-tick the period: %v", err)
		}
		for _, day := range account.stored() {
			if strings.Contains(day, "period") {
				t.Errorf("%q stays a period day after the period was un-ticked", day)
			}
		}
	})

	t.Run("a start day the backup says nothing more about", func(t *testing.T) {
		account := newSetupDaysAccount(t, open, false)
		account.requireResult(account.restoreFile(`{"date":"2026-12-12","period":true,"flow":"none","cycle_start":true}`), ImportResult{Skipped: 1})
		account.requireStored("12 period none start")
		account.requireResult(account.restoreFile(`{"date":"2026-12-12","period":true,"flow":"none","cycle_start":true,"symptoms":{"cramps":true}}`), ImportResult{Added: 1})
		account.requireStored("12 period none Cramps start")
	})
}

func TestARestoreKeepsTheStartNamedInTheSetup(t *testing.T) {
	for _, autoFill := range []bool{true, false} {
		t.Run(fmt.Sprintf("auto-fill %v", autoFill), func(t *testing.T) {
			// The backup has no period on that day: the answer given in the setup
			// contradicts it, and it stays.
			account := newSetupDaysAccount(t, newDayServiceIntegration, autoFill)
			before := account.stored()
			account.requireResult(account.restoreFile(`{"date":"2026-12-12","period":false,"notes":"no bleeding"}`), ImportResult{Skipped: 1})
			account.requireStored(before...)
		})
	}

	t.Run("the backup's start is another day of the period", func(t *testing.T) {
		account := newSetupDaysAccount(t, newDayServiceIntegration, true)
		account.requireResult(account.restoreFile(
			`{"date":"2026-12-12","period":true,"flow":"light"}`,
			`{"date":"2026-12-13","period":true,"flow":"heavy","cycle_start":true,"is_uncertain":true}`,
		), ImportResult{Added: 2, Adjusted: 1})
		account.requireStored("12 period light start", "13 period heavy", "14 period none", "15 period none", "16 period none")
	})

	t.Run("the backup was not sure of the same start", func(t *testing.T) {
		account := newSetupDaysAccount(t, newDayServiceIntegration, false)
		account.requireResult(account.restoreFile(`{"date":"2026-12-12","period":true,"flow":"light","cycle_start":true,"is_uncertain":true}`), ImportResult{Added: 1})
		account.requireStored("12 period light start uncertain")
	})
}

// Every way a person makes a day their own after the setup keeps it out of a
// restore's reach, the bare ones included: nothing in them says less because it
// is empty.
func TestARestoreNeverTouchesADayThePersonWrote(t *testing.T) {
	save := func(account setupDaysAccount, day int, input DayEntryInput) {
		account.t.Helper()
		if _, err := account.days.UpsertDayEntryWithAutoFillAt(ownerCtx(account.userID), account.userID, setupDay(day), input, setupDaysNow, time.UTC); err != nil {
			account.t.Fatalf("save 2026-12-%d: %v", day, err)
		}
	}

	t.Run("a day of the fill, edited", func(t *testing.T) {
		account := newSetupDaysAccount(t, newDayServiceIntegration, true)
		save(account, 13, DayEntryInput{IsPeriod: true, Flow: models.FlowSpotting, Notes: "mine"})
		account.requireResult(account.restoreFile(backupDay13, backupDay14), ImportResult{Added: 1, Skipped: 1})
		account.requireStored("12 period none start", "13 period spotting mine", "14 period light", "15 period none", "16 period none")
	})

	t.Run("a day of the fill, saved as it was", func(t *testing.T) {
		account := newSetupDaysAccount(t, newDayServiceIntegration, true)
		save(account, 13, DayEntryInput{IsPeriod: true, Flow: models.FlowNone})
		before := account.stored()
		account.requireResult(account.restoreFile(backupDay13), ImportResult{Skipped: 1})
		account.requireStored(before...)
	})

	for _, autoFill := range []bool{true, false} {
		t.Run(fmt.Sprintf("the start day, saved as it was, auto-fill %v", autoFill), func(t *testing.T) {
			account := newSetupDaysAccount(t, newDayServiceIntegration, autoFill)
			save(account, 12, DayEntryInput{IsPeriod: true, Flow: models.FlowNone})
			before := account.stored()
			account.requireResult(account.restoreFile(backupDay12), ImportResult{Skipped: 1})
			account.requireStored(before...)
		})
	}

	t.Run("a start marked by hand on the day the account names", func(t *testing.T) {
		account := newSetupDaysAccount(t, newDayServiceIntegration, false)
		if err := account.days.DeleteDailyLogByDate(ownerCtx(account.userID), account.userID, setupDay(12), time.UTC); err != nil {
			t.Fatalf("delete the setup's day: %v", err)
		}
		if err := account.days.MarkCycleStartManually(ownerCtx(account.userID), account.userID, setupDay(12), setupDaysNow, time.UTC, ManualCycleStartOptions{}); err != nil {
			t.Fatalf("mark the start: %v", err)
		}
		account.requireStored("12 period none start")
		account.requireResult(account.restoreFile(backupDay12), ImportResult{Skipped: 1})
		account.requireStored("12 period none start")
	})

	t.Run("a start marked by hand within one step of the clock", func(t *testing.T) {
		// Windows moves its clock every half millisecond: the two writes of one
		// mark can get the same time.
		oneStep := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
		account := newSetupDaysAccount(t, func(t *testing.T) (*DayService, *gorm.DB) {
			service, database := newDayServiceIntegration(t)
			return service, database.Session(&gorm.Session{NowFunc: func() time.Time { return oneStep }})
		}, false)
		if err := account.days.DeleteDailyLogByDate(ownerCtx(account.userID), account.userID, setupDay(12), time.UTC); err != nil {
			t.Fatalf("delete the setup's day: %v", err)
		}
		if err := account.days.MarkCycleStartManually(ownerCtx(account.userID), account.userID, setupDay(12), setupDaysNow, time.UTC, ManualCycleStartOptions{}); err != nil {
			t.Fatalf("mark the start: %v", err)
		}
		account.requireResult(account.restoreFile(backupDay12), ImportResult{Skipped: 1})
		account.requireStored("12 period none start")
	})

	t.Run("a day whose origin was never recorded", func(t *testing.T) {
		account := newSetupDaysAccount(t, newDayServiceIntegration, true)
		if err := account.database.Model(&models.DailyLog{}).Where("user_id = ?", account.userID).Update("auto_filled", nil).Error; err != nil {
			t.Fatalf("drop the origin: %v", err)
		}
		before := account.stored()
		account.requireResult(account.restoreFile(backupDay12, backupDay13), ImportResult{Skipped: 2})
		account.requireStored(before...)
	})
}

type failingStartDayLogs struct {
	*db.DailyLogRepository
}

func (failingStartDayLogs) LoadLastPeriodStartForUpdate(context.Context, uint) (*time.Time, error) {
	return nil, errors.New("start read failed")
}

// Whether the start day is the setup's own cannot be told without the start the
// account names: the restore refuses whole, and a handle without that read keeps
// the day.
func TestARestoreThatCannotReadTheStartKeepsTheStartDay(t *testing.T) {
	account := newSetupDaysAccount(t, newDayServiceIntegration, false)
	before := account.stored()
	dailyLogs := account.repositories.DailyLogs
	restore := NewImportService(dailyLogs, account.repositories.Users, account.symptoms, func(ctx context.Context, fn func(DayLogRepository) error) error {
		return dailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error { return fn(failingStartDayLogs{tx}) })
	})
	file := `{"entries":[` + backupDay12 + `,` + backupDay17 + `]}`
	if _, err := restore.importAt(ownerCtx(account.userID), account.userID, []byte(file), setupDaysNow, time.UTC); !errors.Is(err, ErrImportWriteFailed) {
		t.Fatalf("restore error = %v, want %v", err, ErrImportWriteFailed)
	}
	account.requireStored(before...)

	rows, err := dailyLogs.ListByUserDayRange(context.Background(), account.userID, setupDay(12), setupDay(13))
	if err != nil || len(rows) != 1 {
		t.Fatalf("read the start day: %d rows, %v", len(rows), err)
	}
	backup := plannedImportDay{dayStart: setupDay(12), input: DayEntryInput{IsPeriod: true, Flow: models.FlowHeavy}}
	for _, handle := range []struct {
		logs DayLogRepository
		want bool
	}{{dailyLogs, true}, {&importStubLogs{}, false}} {
		got, err := restore.isPlaceholderFor(context.Background(), handle.logs, account.userID, rows[0], backup)
		if err != nil || got != handle.want {
			t.Errorf("%T: gives place = %v, %v, want %v", handle.logs, got, err, handle.want)
		}
	}
}

// A restore that fails after it began to fill leaves the setup's days as they
// were.
func TestARestoreThatFailsLeavesTheSetupDaysAlone(t *testing.T) {
	account := newSetupDaysAccount(t, newDayServiceIntegration, true)
	before := account.stored()
	if err := account.database.Exec(`CREATE TRIGGER refuse_day_14 BEFORE UPDATE ON daily_logs WHEN NEW.flow = 'light' BEGIN SELECT RAISE(ABORT, 'refused'); END`).Error; err != nil {
		t.Fatalf("arm the failure: %v", err)
	}
	file := `{"entries":[` + strings.Join([]string{backupDay12, backupDay13, backupDay14, backupDay17}, ",") + `]}`
	if _, err := account.restore.importAt(ownerCtx(account.userID), account.userID, []byte(file), setupDaysNow, time.UTC); err != ErrImportWriteFailed {
		t.Fatalf("restore error = %v, want %v", err, ErrImportWriteFailed)
	}
	account.requireStored(before...)
}
