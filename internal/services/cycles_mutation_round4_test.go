package services

import (
	"testing"
	"time"
)

// Where the average period would run through the published ovulation day, that
// day is the ovulation, also when it is the period's very last one.
func TestMR4AnOvulationOnTheLastProjectedPeriodDayIsNotMenstrual(t *testing.T) {
	start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	ovulation := start.AddDate(0, 0, 5)
	stats := CycleStats{
		LastPeriodStart: start, NextPeriodStart: start.AddDate(0, 0, 20),
		MedianCycleLength: 20, AverageCycleLength: 20, AveragePeriodLength: 6, LutealPhase: 14,
		OvulationDate: ovulation, FertilityWindowStart: start, FertilityWindowEnd: ovulation,
	}
	for day, want := range map[time.Time]string{ovulation.AddDate(0, 0, -1): "menstrual", ovulation: "ovulation"} {
		if got := DetectCurrentPhase(stats, nil, day, time.UTC); got != want {
			t.Errorf("%s: phase %q, want %q", CalendarDayKey(day), got, want)
		}
	}
}
