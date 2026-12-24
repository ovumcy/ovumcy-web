package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestImportKeepsTheStoredStartOfAPeriod: a file's start inside a period that
// already has a stored start is dropped with its uncertain mark, and its day
// counts as adjusted, once, whatever else it lost. Starts of the file in periods
// without a stored one all keep their marks, two in one period included.
func TestImportKeepsTheStoredStartOfAPeriod(t *testing.T) {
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
		{"date":"2026-03-04","period":true,"flow":"medium","cycle_start":true,"mood_rating":99,"cycle_factors":[]},
		{"date":"2026-03-31","period":true,"flow":"medium","cycle_start":true,"is_uncertain":true,"cycle_factors":[]},
		{"date":"2026-03-30","period":true,"flow":"medium","cycle_start":true,"cycle_factors":[]},
		{"date":"2026-04-28","period":true,"flow":"medium","cycle_start":true,"cycle_factors":[]}
	]}`)
	result, err := service.ImportJSON(ownerCtx(owner.ID), owner.ID, payload, time.UTC)
	if err != nil {
		t.Fatalf("ImportJSON: %v", err)
	}
	if result != (ImportResult{Added: 5, Adjusted: 2}) {
		t.Fatalf("result = %+v, want 5 added, 2 of them adjusted", result)
	}

	logs, err := repositories.DailyLogs.ListByUser(context.Background(), owner.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	type marks struct{ start, uncertain bool }
	want := map[string]marks{
		"2026-03-01": {start: true}, "2026-03-02": {}, "2026-03-04": {},
		"2026-03-30": {start: true}, "2026-03-31": {start: true, uncertain: true}, "2026-04-28": {start: true},
	}
	for _, entry := range logs {
		key := entry.Date.Format("2006-01-02")
		if got := (marks{entry.CycleStart, entry.IsUncertain}); got != want[key] {
			t.Errorf("%s marks = %+v, want %+v", key, got, want[key])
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
	dropped, err := dropCompetingImportedCycleStarts(context.Background(), logs, 1, entries)
	if err != nil {
		t.Fatalf("drop: %v", err)
	}
	if len(dropped) != 0 || !entries[0].CycleStart || !entries[1].CycleStart {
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
