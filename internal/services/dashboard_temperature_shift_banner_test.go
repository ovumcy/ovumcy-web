package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestTemperatureShiftBannerDescribesTheConfirmedRise: the fixture's elevated
// streak opens on 2026-03-12 (the day after the confirmed 2026-03-11), and a
// later reading at the coverline is a reading, not one above it.
func TestTemperatureShiftBannerDescribesTheConfirmedRise(t *testing.T) {
	user, logs, stats, today := confirmedOvulationFixture(t)

	shift, ok := ConfirmedCurrentCycleShift(user, logs, stats, today, time.UTC)
	if !ok {
		t.Fatal("fixture: the detector must confirm a shift")
	}
	if got := CalendarDayKey(shift.OvulationDate); got != "2026-03-11" {
		t.Fatalf("shift ovulation = %s, want the confirmed day 2026-03-11", got)
	}
	if shift.Rule != BBTShiftRuleStandard {
		t.Fatalf("shift rule = %q, want %q", shift.Rule, BBTShiftRuleStandard)
	}

	banner := BuildDashboardTemperatureShiftBanner(user, logs, stats, today, time.UTC)
	if !banner.Show || CalendarDayKey(banner.Since) != "2026-03-12" || banner.ReadingsAbove != 3 {
		t.Fatalf("banner = {Show:%t Since:%s ReadingsAbove:%d}, want {true 2026-03-12 3}", banner.Show, CalendarDayKey(banner.Since), banner.ReadingsAbove)
	}

	nextDay := AddCalendarDays(today, 1, time.UTC)
	withDip := append(append([]models.DailyLog(nil), logs...), models.DailyLog{Date: nextDay, BBT: new(thermalShiftLowBBT)})
	banner = BuildDashboardTemperatureShiftBanner(user, withDip, atToday(stats, nextDay), nextDay, time.UTC)
	if !banner.Show || banner.ReadingsAbove != 3 {
		t.Fatalf("after a reading at the coverline: banner = {Show:%t ReadingsAbove:%d}, want {true 3}", banner.Show, banner.ReadingsAbove)
	}
}

// TestTemperatureShiftBannerShowsExactlyWhereTheConfirmedDayIsNamed: the banner
// has no gate of its own. Every state that withholds the confirmed day
// withholds the banner, and the overdue gate, which the confirmed day outlives,
// leaves both.
func TestTemperatureShiftBannerShowsExactlyWhereTheConfirmedDayIsNamed(t *testing.T) {
	testCases := []struct {
		name   string
		mutate func(user *models.User, stats *CycleStats, today *time.Time)
		want   bool
	}{
		{name: "confirmed", mutate: func(*models.User, *CycleStats, *time.Time) {}, want: true},
		{name: "unpredictable", mutate: func(user *models.User, _ *CycleStats, _ *time.Time) { user.UnpredictableCycle = true }, want: false},
		{name: "bbt tracking off", mutate: func(user *models.User, _ *CycleStats, _ *time.Time) { user.TrackBBT = false }, want: false},
		{name: "first-cycle floor", mutate: func(_ *models.User, stats *CycleStats, _ *time.Time) { stats.CompletedCycleCount = 0 }, want: false},
		{name: "overdue", mutate: func(_ *models.User, stats *CycleStats, today *time.Time) {
			*today = AddCalendarDays(*today, 25, time.UTC)
			*stats = atToday(*stats, *today)
		}, want: true},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			user, logs, stats, today := confirmedOvulationFixture(t)
			testCase.mutate(user, &stats, &today)

			banner := BuildDashboardTemperatureShiftBanner(user, logs, stats, today, time.UTC)
			context := BuildDashboardCycleContext(user, logs, stats, today, time.UTC)
			if banner.Show != testCase.want {
				t.Fatalf("banner shown = %t, want %t", banner.Show, testCase.want)
			}
			if banner.Show != context.DisplayOvulationConfirmed {
				t.Fatalf("banner shown = %t but the dashboard's confirmed day = %t", banner.Show, context.DisplayOvulationConfirmed)
			}
			if testCase.name == "overdue" && !DashboardCycleOverdue(user, stats) {
				t.Fatal("fixture: the overdue row must be past the overdue gate")
			}
		})
	}
}

func TestTemperatureShiftBannerNeedsAnOwner(t *testing.T) {
	_, logs, stats, today := confirmedOvulationFixture(t)

	if banner := BuildDashboardTemperatureShiftBanner(nil, logs, stats, today, time.UTC); banner.Show {
		t.Fatal("no owner, no banner")
	}
}
