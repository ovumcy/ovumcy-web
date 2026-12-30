package services

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestMR4AnOnboardingStartOfTodayIsRestored(t *testing.T) {
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	service := &ImportService{users: &importmutTZUsers{timezone: "UTC"}}
	for value, want := range map[string]bool{"2026-03-10": true, "2026-03-11": false} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		day, err := service.plannedOnboardingStart(context.Background(), 42, raw, now, time.UTC)
		if err != nil {
			t.Fatalf("plannedOnboardingStart: %v", err)
		}
		if (day != nil) != want {
			t.Errorf("a start on %s, read on 2026-03-10: planned %v, want it restored = %t", value, day, want)
		}
	}
}

// A mark on a day outside every period competes with no stored start.
func TestMR4AStartOutsideEveryPeriodKeepsItsMark(t *testing.T) {
	day := func(offset int) time.Time {
		return time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, offset)
	}
	stored := importmutTZLogs{entries: []models.DailyLog{
		{UserID: 42, Date: day(0), IsPeriod: true, CycleStart: true},
		{UserID: 42, Date: day(28), IsPeriod: true, CycleStart: true},
	}}
	entries := []models.DailyLog{
		{UserID: 42, Date: day(14), CycleStart: true},
		{UserID: 42, Date: day(29), IsPeriod: true, CycleStart: true},
	}

	dropped, err := dropCompetingImportedCycleStarts(context.Background(), stored, 42, entries)
	if err != nil {
		t.Fatalf("dropCompetingImportedCycleStarts: %v", err)
	}
	if len(dropped) != 1 || dropped[0] != 1 || !entries[0].CycleStart || entries[1].CycleStart {
		t.Fatalf("dropped %v, marks %t and %t; want only the one beside a stored start dropped", dropped, entries[0].CycleStart, entries[1].CycleStart)
	}
}
