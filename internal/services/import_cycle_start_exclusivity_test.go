package services

import (
	"context"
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
