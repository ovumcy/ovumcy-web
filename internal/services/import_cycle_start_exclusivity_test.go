package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestImportKeepsOneCycleStartPerPeriodEpisode: a restore holds the rule a day
// save holds. A file's start inside an episode that already has a stored start
// is dropped, two file starts in one new episode keep only the earliest, and a
// start in an episode of its own keeps its mark.
func TestImportKeepsOneCycleStartPerPeriodEpisode(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	service := newImportServiceIntegration(t, database, NewSymptomService(repositories.Symptoms))
	owner := createDayServiceTestUser(t, database, "import-cycle-start-exclusivity@example.com")

	stored := models.DailyLog{
		UserID: owner.ID, Date: time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC),
		IsPeriod: true, CycleStart: true, Flow: models.FlowMedium,
		SexActivity: models.SexActivityNone, CervicalMucus: models.CervicalMucusNone,
	}
	if err := repositories.DailyLogs.Create(context.Background(), &stored); err != nil {
		t.Fatalf("seed stored start: %v", err)
	}

	payload := []byte(`{"entries":[
		{"date":"2026-03-02","period":true,"flow":"medium","cycle_start":true,"is_uncertain":true,"cycle_factors":[]},
		{"date":"2026-03-31","period":true,"flow":"medium","cycle_start":true,"cycle_factors":[]},
		{"date":"2026-03-30","period":true,"flow":"medium","cycle_start":true,"cycle_factors":[]},
		{"date":"2026-04-28","period":true,"flow":"medium","cycle_start":true,"cycle_factors":[]}
	]}`)
	result, err := service.ImportJSON(ownerCtx(owner.ID), owner.ID, payload, time.UTC)
	if err != nil {
		t.Fatalf("ImportJSON: %v", err)
	}
	if result.Added != 4 {
		t.Fatalf("added %d days, want 4", result.Added)
	}

	logs, err := repositories.DailyLogs.ListByUser(context.Background(), owner.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	want := map[string]bool{"2026-03-01": true, "2026-03-02": false, "2026-03-30": true, "2026-03-31": false, "2026-04-28": true}
	for _, entry := range logs {
		key := entry.Date.Format("2006-01-02")
		if entry.CycleStart != want[key] {
			t.Fatalf("%s cycle_start = %v, want %v", key, entry.CycleStart, want[key])
		}
		if key == "2026-03-02" && entry.IsUncertain {
			t.Fatalf("%s kept is_uncertain after its start was dropped", key)
		}
	}
	if len(logs) != len(want) {
		t.Fatalf("stored %d days, want %d", len(logs), len(want))
	}
}

type failingHistoryDayLogs struct {
	*db.DailyLogRepository
}

func (failingHistoryDayLogs) ListByUser(context.Context, uint) ([]models.DailyLog, error) {
	return nil, errors.New("history read failed")
}

type fixedHistoryDayLogs struct {
	DayLogRepository
	stored []models.DailyLog
}

func (logs fixedHistoryDayLogs) ListByUser(context.Context, uint) ([]models.DailyLog, error) {
	return logs.stored, nil
}

// Only a stored period start claims an episode, and a file mark on a day in no
// period episode is left as the file has it.
func TestDropCompetingImportedCycleStartsIgnoresDaysOutsideAnyEpisode(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, time.February, d, 0, 0, 0, 0, time.UTC) }
	logs := fixedHistoryDayLogs{stored: []models.DailyLog{
		{Date: day(10), CycleStart: true},
		{Date: day(12), IsPeriod: true},
	}}
	entries := []models.DailyLog{
		{Date: day(20), CycleStart: true},
		{Date: day(13), IsPeriod: true, CycleStart: true},
	}
	if err := dropCompetingImportedCycleStarts(context.Background(), logs, 1, entries); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if !entries[0].CycleStart || !entries[1].CycleStart {
		t.Fatalf("marks = %v, %v; want both kept", entries[0].CycleStart, entries[1].CycleStart)
	}
}

// A restore whose start check cannot read the stored history refuses whole:
// no day of the file is written.
func TestImportRefusesWholeWhenTheCycleStartHistoryReadFails(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	owner := createDayServiceTestUser(t, database, "import-cycle-start-history-fail@example.com")

	dailyLogs := repositories.DailyLogs
	service := NewImportService(dailyLogs, repositories.Users, symptomService, func(ctx context.Context, fn func(DayLogRepository) error) error {
		return dailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error {
			return fn(failingHistoryDayLogs{tx})
		})
	})
	service.BindSymptomsInTx(func(tx DayLogRepository) ImportSymptomReconciler {
		return symptomService.OnCheckedTransaction(tx.(failingHistoryDayLogs).SymptomRepository())
	})

	payload := []byte(`{"entries":[{"date":"2026-03-02","period":true,"flow":"medium","cycle_start":true,"cycle_factors":[]}]}`)
	if _, err := service.ImportJSON(ownerCtx(owner.ID), owner.ID, payload, time.UTC); !errors.Is(err, ErrImportWriteFailed) {
		t.Fatalf("ImportJSON err = %v, want ErrImportWriteFailed", err)
	}
	logs, err := repositories.DailyLogs.ListByUser(context.Background(), owner.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("a refused import left %d days, want none", len(logs))
	}
}
