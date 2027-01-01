package services

import (
	"reflect"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The statistics read two years of days, and the start date named in the setup
// has no such limit. Between an older start and the first day read nothing is
// known, so that span is no cycle.

var oldStartNow = time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)

func oldStartOwner(t *testing.T, start string) *models.User {
	t.Helper()
	day := mustParseStatsServiceDay(t, start)
	return &models.User{
		ID: 7, Role: models.RoleOwner, CycleLength: 30, PeriodLength: 5, LutealPhase: 14,
		LastPeriodStart: &day, ShowHistoricalPhases: true,
	}
}

func loggedPeriods(t *testing.T, starts ...string) []models.DailyLog {
	t.Helper()
	logs := make([]models.DailyLog, 0, 2*len(starts))
	for _, start := range starts {
		day := mustParseStatsServiceDay(t, start)
		logs = append(logs,
			models.DailyLog{Date: day, IsPeriod: true, Flow: models.FlowMedium},
			models.DailyLog{Date: day.AddDate(0, 0, 1), IsPeriod: true, Flow: models.FlowMedium},
		)
	}
	return logs
}

func TestAStoredStartOlderThanTheReadHistoryMakesNoCycle(t *testing.T) {
	cases := []struct {
		name      string
		start     string
		logged    []string
		lengths   []int
		lastStart string
	}{
		{"one period after a long pause", "2023-01-10", []string{"2026-12-01"}, nil, "2026-12-01"},
		{"three periods after a long pause", "2023-01-10", []string{"2026-10-06", "2026-11-03", "2026-12-01"}, []int{28, 28}, "2026-12-01"},
		{"the day before the first one read", "2024-12-19", []string{"2026-11-03", "2026-12-01"}, []int{28}, "2026-12-01"},
		{"nothing logged since: still the running cycle's start", "2023-01-10", nil, nil, "2023-01-10"},
		{"the first day read", "2024-12-20", []string{"2025-01-20"}, []int{31}, "2025-01-20"},
		{"a period that runs over the edge of the history", "2024-12-18", []string{"2024-12-20", "2025-01-15"}, []int{28}, "2025-01-15"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			owner := oldStartOwner(t, testCase.start)
			logs := FilterLogsToStatsHistory(loggedPeriods(t, testCase.logged...), oldStartNow, time.UTC)

			stats := BuildCycleStatsFromLogs(owner, logs, oldStartNow, time.UTC)
			if stats.CompletedCycleCount != len(testCase.lengths) {
				t.Errorf("completed cycles = %d, want %d", stats.CompletedCycleCount, len(testCase.lengths))
			}
			if got := stats.LastPeriodStart.Format("2006-01-02"); got != testCase.lastStart {
				t.Errorf("last period start = %s, want %s", got, testCase.lastStart)
			}
			wantLength := owner.CycleLength
			if len(testCase.lengths) > 0 {
				wantLength = testCase.lengths[0]
			}
			if stats.MedianCycleLength != wantLength || stats.AverageCycleLength != float64(wantLength) {
				t.Errorf("cycle length = median %d, average %v, want %d", stats.MedianCycleLength, stats.AverageCycleLength, wantLength)
			}
			wantNext := mustParseStatsServiceDay(t, testCase.lastStart).AddDate(0, 0, wantLength).Format("2006-01-02")
			if got := stats.NextPeriodStart.Format("2006-01-02"); got != wantNext {
				t.Errorf("next period = %s, want %s", got, wantNext)
			}

			trend, _ := (&StatsService{}).BuildTrend(owner, logs, oldStartNow, time.UTC, 12)
			if len(trend) != len(testCase.lengths) || (len(trend) > 0 && !reflect.DeepEqual(trend, testCase.lengths)) {
				t.Errorf("trend = %v, want %v", trend, testCase.lengths)
			}
			insights, err := (&StatsService{}).buildOwnerStatsInsights(t.Context(), owner, "en", stats, logs, trend, oldStartNow, time.UTC)
			if err != nil {
				t.Fatalf("build the insights: %v", err)
			}
			if got := len(insights.cycleHistory.Rows); got != len(testCase.lengths) {
				t.Errorf("cycle history holds %d cycles, want %d", got, len(testCase.lengths))
			}
		})
	}
}

// A log before the first day named as read was read all the same: the days after
// it are known, so its cycle counts.
func TestALoggedDayBeforeTheReadHistoryStaysAStart(t *testing.T) {
	from := mustParseStatsServiceDay(t, "2024-12-20")
	stored := mustParseStatsServiceDay(t, "2023-01-10")
	logs := loggedPeriods(t, "2023-01-10", "2023-02-07", "2026-12-01")

	starts := CycleBoundaries(logs, BoundaryContext{OnboardingStart: stored, Today: oldStartNow, HistoryFrom: from})
	if len(starts) != 3 {
		t.Errorf("starts = %v, want all three logged periods", starts)
	}
	starts = CycleBoundaries(logs[4:], BoundaryContext{OnboardingStart: stored, Today: oldStartNow, HistoryFrom: from})
	if len(starts) != 1 || CalendarDayKey(starts[0]) != "2026-12-01" {
		t.Errorf("starts = %v, want the one that was read", starts)
	}
}

// The calendar reads a few months around the page, so a start before them is
// older than what it read, however recent it is.
func TestTheCalendarPaintsNoCycleFromAStartItDidNotRead(t *testing.T) {
	painted := func(start string, month time.Time, logged ...string) int {
		owner := oldStartOwner(t, start)
		all := loggedPeriods(t, logged...)
		from, to := CalendarLogRange(month)
		stats := BuildCycleStatsFromLogs(owner, FilterLogsToStatsHistory(all, oldStartNow, time.UTC), oldStartNow, time.UTC)
		count := 0
		for _, day := range BuildCalendarDayStates(owner, month, FilterLogsByDateRange(all, from, to, time.UTC), stats, oldStartNow, time.UTC) {
			if day.IsOvulation || day.IsFertility || day.IsPreFertile {
				count++
			}
		}
		return count
	}
	november := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	if got := painted("2023-01-10", november, "2026-12-01"); got != 0 {
		t.Errorf("%d days of November carry a marker of a cycle nobody had", got)
	}
	if got := painted("2026-11-03", november, "2026-12-01"); got == 0 {
		t.Error("the cycle from a start inside the page has no marker")
	}
	// A page from the time of the old start shows the cycle that began there. The
	// period in December keeps the running cycle from being overdue.
	if got := painted("2023-01-10", time.Date(2023, time.January, 1, 0, 0, 0, 0, time.UTC), "2023-02-07", "2026-12-01"); got == 0 {
		t.Error("the cycle from the old start has no marker on its own page")
	}
}

// A period logged ahead closes the running cycle for the pass over past cycles.
// The temperature pass comes after it, so the estimated day stays unconfirmed.
func TestTheCalendarKeepsAnUnconfirmedOvulationUnconfirmed(t *testing.T) {
	owner := oldStartOwner(t, "2026-09-08")
	owner.TrackBBT = true
	december := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	logs := loggedPeriods(t, "2026-09-08", "2026-10-06", "2026-11-03", "2026-12-01", "2026-12-29")
	stats := BuildCycleStatsFromLogs(owner, logs, oldStartNow, time.UTC)
	estimated := CalendarDayKey(stats.OvulationDate)
	unconfirmed := false
	for _, day := range BuildCalendarDayStates(owner, december, logs, stats, oldStartNow, time.UTC) {
		if CalendarDayKey(day.Date) != estimated {
			continue
		}
		unconfirmed = day.IsTentativeOvulation
		if day.IsOvulation {
			t.Errorf("%s is marked as a settled ovulation day", estimated)
		}
	}
	if !unconfirmed {
		t.Errorf("%s has no unconfirmed marker", estimated)
	}
}

// The dashboard reads the whole history, so a cycle older than the statistics'
// range is a known one there.
func TestTheDashboardKeepsTheCyclesOlderThanTheStatistics(t *testing.T) {
	owner := oldStartOwner(t, "2023-01-10")
	owner.IrregularCycle = true
	logs := loggedPeriods(t, "2023-01-10", "2023-02-07", "2023-03-07", "2023-04-04", "2026-12-01")
	logs[len(logs)-1].CycleFactorKeys = []string{models.CycleFactorStress}
	service := NewDashboardViewService(
		&stubDashboardStatsProvider{stats: BuildCycleStatsFromLogs(owner, FilterLogsToStatsHistory(logs, oldStartNow, time.UTC), oldStartNow, time.UTC)},
		&stubDashboardViewerProvider{},
		&stubDashboardDayStateProvider{logs: logs},
	)
	view, err := service.BuildDashboardViewData(t.Context(), owner, "en", oldStartNow, time.UTC)
	if err != nil {
		t.Fatalf("build the dashboard: %v", err)
	}
	if !reflect.DeepEqual(view.PredictionFactorHintKeys, []string{models.CycleFactorStress}) {
		t.Errorf("factor hints = %v, want the noted one", view.PredictionFactorHintKeys)
	}
}
