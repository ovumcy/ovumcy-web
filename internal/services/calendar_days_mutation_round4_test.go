package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Between a five-day period and a window that opens on cycle day 7 lies one
// day, and a range of one day is still a range.
func TestMR4TheGridPaintsAPreFertileStretchOfOneDay(t *testing.T) {
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	stats := CycleStats{
		CompletedCycleCount: 3, MedianCycleLength: 26, AverageCycleLength: 26, AveragePeriodLength: 5,
		CurrentCycleDay: 3, LutealPhase: 14,
		LastPeriodStart: start, NextPeriodStart: start.AddDate(0, 0, 26),
		OvulationDate: start.AddDate(0, 0, 11), FertilityWindowStart: start.AddDate(0, 0, 6), FertilityWindowEnd: start.AddDate(0, 0, 11),
	}
	days := BuildCalendarDayStates(nil, time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC), nil, stats, start.AddDate(0, 0, 2), time.UTC)
	if !findCalendarDayStateByDateString(t, days, "2026-03-07").IsPreFertile {
		t.Error("the one pre-fertile day is blank")
	}
	if findCalendarDayStateByDateString(t, days, "2026-03-08").IsPreFertile {
		t.Error("the window's first day is pre-fertile")
	}
}

// In an 18-day cycle the fertile window opens with the period, so a projected
// cycle that begins on the grid's last day has a fertile day to show there.
func TestMR4TheGridsLastDayShowsTheWindowThatOpensOnIt(t *testing.T) {
	lastGridDay := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	start := lastGridDay.AddDate(0, 0, -18)
	stats := CycleStats{
		CompletedCycleCount: 3, MedianCycleLength: 18, AverageCycleLength: 18, AveragePeriodLength: 3,
		CurrentCycleDay: 3, LutealPhase: 14,
		LastPeriodStart: start, NextPeriodStart: lastGridDay,
		OvulationDate: start.AddDate(0, 0, 4), FertilityWindowStart: start, FertilityWindowEnd: start.AddDate(0, 0, 4),
	}
	user := &models.User{Role: models.RoleOwner, WeekStartsOn: models.WeekStartMonday}
	days := BuildCalendarDayStates(user, time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), nil, stats, start.AddDate(0, 0, 2), time.UTC)
	last := days[len(days)-1]
	if last.DateString != "2026-11-01" || !last.IsPredicted {
		t.Fatalf("the grid's last day: %+v", last)
	}
	if !last.IsPredictedFertileOverlap {
		t.Fatal("the window that opens on the grid's last day is missing from it")
	}
}
