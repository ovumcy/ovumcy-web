package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// longPeriodHistory logs five periods of periodDays hand-ticked days each,
// cycleLength days apart, and returns the owner, the logs and a today two days
// after the last period ended.
func longPeriodHistory(periodDays int, cycleLength int) (*models.User, []models.DailyLog, time.Time) {
	first := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	var logs []models.DailyLog
	for cycle := range 5 {
		for day := range periodDays {
			logs = append(logs, models.DailyLog{
				Date:       first.AddDate(0, 0, cycle*cycleLength+day),
				IsPeriod:   true,
				Flow:       models.FlowMedium,
				CycleStart: day == 0,
				AutoFilled: autoFilledMark(false),
			})
		}
	}
	user := &models.User{Role: models.RoleOwner, CycleLength: 28, PeriodLength: 5}
	return user, logs, first.AddDate(0, 0, 4*cycleLength+periodDays+1)
}

func TestARecordedPeriodCountsUpToTheSettingsLimit(t *testing.T) {
	for logged, want := range map[int]int{1: 1, 5: 5, 10: 10, 11: 11, 12: 12, 13: 13, 14: 14, 15: 14, 20: 14} {
		user, logs, today := longPeriodHistory(logged, 35)
		stats := BuildCycleStatsFromLogs(user, logs, today, time.UTC)
		if stats.AveragePeriodLength != float64(want) || stats.LastPeriodLength != want {
			t.Errorf("%d days logged: average %v, last %d, want %d", logged, stats.AveragePeriodLength, stats.LastPeriodLength, want)
		}
		spans := buildCompletedCycleSpans(logs, time.UTC, BoundaryContext{Today: today})
		if len(spans) != 4 || spans[0].PeriodLength != want {
			t.Errorf("%d days logged: stats spans %+v, want four of period length %d", logged, spans, want)
		}
		end := dashboardNextPeriodEnd(stats.NextPeriodStart, stats, time.UTC)
		if got := CalendarDaysBetween(stats.NextPeriodStart, end) + 1; got != want {
			t.Errorf("%d days logged: the predicted period lasts %d days, want %d", logged, got, want)
		}
	}
}

func TestAGapEndsTheCountOfALongPeriod(t *testing.T) {
	user, logs, today := longPeriodHistory(14, 35)
	kept := logs[:0:0]
	for index, entry := range logs {
		if index%14 != 11 {
			kept = append(kept, entry)
		}
	}
	stats := BuildCycleStatsFromLogs(user, kept, today, time.UTC)
	if stats.AveragePeriodLength != 11 || stats.LastPeriodLength != 11 {
		t.Fatalf("day 12 is not logged: average %v, last %d, want 11", stats.AveragePeriodLength, stats.LastPeriodLength)
	}
}

// The counted 14 days are the fill's here; the hand-ticked day 15 is not among
// them, so the length stays unobserved.
func TestADayPastTheCountedPeriodIsNoEvidenceOfItsLength(t *testing.T) {
	for handTicked, want := range map[int]bool{14: true, 15: false} {
		user, logs, today := longPeriodHistory(15, 35)
		for index := range logs {
			day := index%15 + 1
			logs[index].AutoFilled = autoFilledMark(day != 1 && day != handTicked)
		}
		if got := BuildCycleStatsFromLogs(user, logs, today, time.UTC).PeriodLengthObserved; got != want {
			t.Errorf("only day %d ticked by hand: observed %t, want %t", handTicked, got, want)
		}
	}
}

func longPeriodHero(periodDays int, cycleLength int, suppressed bool) (DashboardCycleHero, CycleStats) {
	user, logs, today := longPeriodHistory(periodDays, cycleLength)
	stats := BuildCycleStatsFromLogs(user, logs, today, time.UTC)
	cycleContext := BuildDashboardCycleContext(user, logs, stats, today, time.UTC)
	cycleContext.FertilitySuppressed = cycleContext.FertilitySuppressed || suppressed
	return BuildDashboardCycleHero(user, stats, cycleContext, dashboardCycleHeroInput{Logs: logs, Today: today, Location: time.UTC}), stats
}

// A period of 12 to 14 days reaches the ovulation day of an ordinary cycle. The
// ribbon stays, and its menstrual card ends the day before that ovulation.
func TestDashboardCycleHeroKeepsTheRibbonOfALongPeriod(t *testing.T) {
	for _, tc := range []struct {
		period, cycle int
		visible       bool
		menstrualEnd  int
	}{
		{11, 26, false, 0},
		{11, 27, true, 11},
		{12, 26, false, 0},
		{12, 27, true, 12},
		{13, 27, true, 12},
		{13, 28, true, 13},
		{14, 26, false, 0},
		{14, 28, true, 13},
		{14, 29, true, 14},
		{14, 35, true, 14},
	} {
		hero, stats := longPeriodHero(tc.period, tc.cycle, false)
		if hero.Visible != tc.visible {
			t.Errorf("period %d, cycle %d: visible %t, want %t", tc.period, tc.cycle, hero.Visible, tc.visible)
			continue
		}
		if !tc.visible {
			continue
		}
		if got := hero.PhaseCards[0]; got.Phase != "menstrual" || got.EndDay != tc.menstrualEnd {
			t.Errorf("period %d, cycle %d: menstrual card %+v, want it to end on day %d", tc.period, tc.cycle, got, tc.menstrualEnd)
		}
		ovulationDay := CalendarDaysBetween(stats.LastPeriodStart, stats.OvulationDate) + 1
		if got := hero.Days[ovulationDay-1].Phase; got != "ovulation" {
			t.Errorf("period %d, cycle %d: day %d is %q, want the ovulation", tc.period, tc.cycle, ovulationDay, got)
		}
	}
}

// Cutting the card on a suppressed tier would name the withheld ovulation day.
func TestDashboardCycleHeroSuppressedLongPeriodKeepsItsFullLength(t *testing.T) {
	hero, _ := longPeriodHero(14, 28, true)
	if !hero.Visible || len(hero.PhaseCards) != 2 {
		t.Fatalf("want a visible ribbon of two cards, got %+v", hero.PhaseCards)
	}
	if hero.PhaseCards[0].EndDay != 14 || hero.PhaseCards[1].StartDay != 15 {
		t.Fatalf("the period must stay whole beside the withheld days, got %+v", hero.PhaseCards)
	}
}

func TestDashboardCycleHeroSuppressedHeaderDoesNotSingleOutTheOvulation(t *testing.T) {
	user, logs, _ := longPeriodHistory(14, 28)
	logs = logs[:len(logs)-2]
	for day, want := range map[int]string{13: "menstrual", 14: "menstrual", 15: phaseFertilityWithheld} {
		today := logs[56].Date.AddDate(0, 0, day-1)
		stats := BuildCycleStatsFromLogs(user, logs, today, time.UTC)
		cycleContext := BuildDashboardCycleContext(user, logs, stats, today, time.UTC)
		cycleContext.FertilitySuppressed = true
		hero := BuildDashboardCycleHero(user, stats, cycleContext, dashboardCycleHeroInput{Logs: logs, Today: today, Location: time.UTC})
		if !hero.Visible || stats.CurrentCycleDay != day || hero.CurrentPhase != want || hero.Days[day-1].Phase != want {
			t.Errorf("day %d: visible %t, cycle day %d, header %q, want %q", day, hero.Visible, stats.CurrentCycleDay, hero.CurrentPhase, want)
		}
	}
}

// The published ovulation (median) and the ribbon's own projection (average) can
// sit a day apart; a long period must not switch the ribbon to the other one.
func TestDashboardCycleHeroLongPeriodKeepsThePublishedOvulation(t *testing.T) {
	start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	stats := CycleStats{
		CompletedCycleCount: 5, CurrentCycleDay: 20, CurrentPhase: "luteal", LastPeriodStart: start,
		AverageCycleLength: 29, MedianCycleLength: 28, AveragePeriodLength: 13, LutealPhase: 14,
		OvulationDate: start.AddDate(0, 0, 13),
	}
	user := &models.User{Role: models.RoleOwner, CycleLength: 28}
	hero := BuildDashboardCycleHero(user, stats, DashboardCycleContext{DisplayOvulationExact: true}, dashboardCycleHeroInput{Today: start.AddDate(0, 0, 19)})
	if !hero.Visible || hero.Days[13].Phase != "ovulation" {
		t.Fatalf("cycle day 14 must be the ovulation the header names, got visible %t, cards %+v", hero.Visible, hero.PhaseCards)
	}
}

func TestCalendarBandOfALongPeriodEndsBeforeTheOvulation(t *testing.T) {
	_, logs, today := longPeriodHistory(14, 28)
	stats := BuildCycleStats(logs, today, BoundaryContext{})
	band := map[string]bool{}
	appendCurrentBaselinePeriod(band, stats, stats.OvulationDate, time.UTC)
	if len(band) != 13 || band[CalendarDayKey(stats.OvulationDate)] {
		t.Fatalf("want 13 band days before the ovulation, got %v", band)
	}
}
