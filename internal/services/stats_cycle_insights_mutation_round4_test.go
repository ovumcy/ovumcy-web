package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A reading the detector skips is marked on the first day of the cycle too.
func TestMR4ASkippedReadingOnCycleDayOneIsMarked(t *testing.T) {
	logs := []models.DailyLog{statscycleinsightsCovBBTLog(t, "2026-01-01", 34.60)}
	for _, day := range []string{"2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05", "2026-01-06"} {
		logs = append(logs, statscycleinsightsCovBBTLog(t, day, 36.30))
	}
	stats := CycleStats{LastPeriodStart: statscycleinsightsCovDay(t, "2026-01-01")}

	chart := buildCurrentCycleBBTChart("en", stats, logs, statscycleinsightsCovDay(t, "2026-01-08"), time.UTC)
	if len(chart.Points) == 0 || chart.Points[0].Day != 1 {
		t.Fatalf("test setup: chart points = %+v, want day 1 first", chart.Points)
	}
	if !chart.HasExcluded || chart.Points[0].ExclusionLabelKey != "stats.bbt_excluded_out_of_range" {
		t.Fatalf("day 1 exclusion = %q, chart has excluded = %t; want it marked as out of range", chart.Points[0].ExclusionLabelKey, chart.HasExcluded)
	}
}
