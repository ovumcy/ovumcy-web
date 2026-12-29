package services

import (
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var heroRound4Start = time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)

// heroRound4Stats is an owner on cycleDay of a cycle that started on
// heroRound4Start, whose published ovulation is ovulationDay of it.
func heroRound4Stats(cycleDay int, averageCycle float64, medianCycle int, period float64, ovulationDay int) CycleStats {
	return CycleStats{
		CompletedCycleCount: 5,
		CurrentCycleDay:     cycleDay,
		CurrentPhase:        "follicular",
		LastPeriodStart:     heroRound4Start,
		AverageCycleLength:  averageCycle,
		MedianCycleLength:   medianCycle,
		AveragePeriodLength: period,
		LutealPhase:         14,
		OvulationDate:       heroRound4Start.AddDate(0, 0, ovulationDay-1),
	}
}

func heroRound4Hero(stats CycleStats, cycleContext DashboardCycleContext) DashboardCycleHero {
	return BuildDashboardCycleHero(dashboardcycleheroCovUser28(), stats, cycleContext, dashboardCycleHeroInput{Today: heroRound4Start.AddDate(0, 0, stats.CurrentCycleDay-1)})
}

func TestMR4AnAbsentDayRangeIsNotASingleDay(t *testing.T) {
	if (DashboardCycleHeroDayRange{}).SingleDay() {
		t.Error("an absent range reads as one day")
	}
}

// The published ovulation (from the median) one day after the period is too close
// to it; the ribbon keeps its own projection (from the average) instead of hiding.
func TestMR4APublishedOvulationRightAfterThePeriodDoesNotHideTheRibbon(t *testing.T) {
	hero := heroRound4Hero(heroRound4Stats(3, 27, 26, 11, 12), dashboardcycleheroCovExactContext())
	if !hero.Visible || hero.Days[12].Phase != "ovulation" {
		t.Fatalf("want a ribbon with the ovulation on day 13, got visible %t, cards %+v", hero.Visible, hero.PhaseCards)
	}
}

func TestMR4APublishedOvulationOnTheRibbonsLastDayIsDrawnThere(t *testing.T) {
	hero := heroRound4Hero(heroRound4Stats(7, 28, 42, 5, 28), dashboardcycleheroCovExactContext())
	if !hero.Visible || hero.Days[27].Phase != "ovulation" || hero.Days[13].Phase != "follicular" {
		t.Fatalf("want a ribbon with the ovulation on day 28, got visible %t, cards %+v", hero.Visible, hero.PhaseCards)
	}
}

func TestMR4AConfirmedOvulationIsDrawnAnywhereAfterTheFirstDay(t *testing.T) {
	cycleContext := dashboardcycleheroCovExactContext()
	cycleContext.DisplayOvulationConfirmed = true
	for day, visible := range map[int]bool{1: false, 2: true, 28: true, 29: false} {
		hero := heroRound4Hero(heroRound4Stats(7, 28, 28, 5, day), cycleContext)
		if hero.Visible != visible {
			t.Errorf("confirmed on day %d: visible %t, want %t", day, hero.Visible, visible)
			continue
		}
		if visible && hero.Days[day-1].Phase != "ovulation" {
			t.Errorf("confirmed on day %d: that cell is %q", day, hero.Days[day-1].Phase)
		}
	}
}

func TestMR4AConfirmedOvulationDoesNotDrawACycleThatIsAllPeriod(t *testing.T) {
	cycleContext := dashboardcycleheroCovExactContext()
	cycleContext.DisplayOvulationConfirmed = true
	if hero := heroRound4Hero(heroRound4Stats(7, 21, 21, 21, 14), cycleContext); hero.Visible {
		t.Fatalf("the period fills the whole cycle, yet the ribbon is drawn: %+v", hero.PhaseCards)
	}
}

// Midnight of the owner's today in Kiritimati (UTC+14) is still yesterday in UTC.
func TestMR4AnEntryOfTodayIsMarkedFarEastOfUTC(t *testing.T) {
	kiritimati := time.FixedZone("UTC+14", 14*60*60)
	today := time.Date(2026, time.March, 7, 0, 0, 0, 0, kiritimati)
	hero := BuildDashboardCycleHero(dashboardcycleheroCovUser28(), heroRound4Stats(7, 28, 28, 5, 14), dashboardcycleheroCovExactContext(), dashboardCycleHeroInput{
		Logs:     []models.DailyLog{{Date: heroRound4Start.AddDate(0, 0, 6), Mood: 3}},
		Today:    today,
		Location: kiritimati,
	})
	if !hero.Visible || !hero.Days[6].IsToday || !hero.Days[6].IsLogged {
		t.Fatalf("today's entry is missing from the ribbon: visible %t, days %+v", hero.Visible, hero.Days)
	}
}

func TestMR4TheRibbonSaysItIsCutOnlyPastItsLongestAxis(t *testing.T) {
	for length, truncated := range map[int]bool{59: false, 60: false, 61: true} {
		hero := heroRound4Hero(heroRound4Stats(7, float64(length), length, 5, length-14), dashboardcycleheroCovExactContext())
		if !hero.Visible || hero.AxisTruncated != truncated || hero.AxisDays != min(length, 60) {
			t.Errorf("cycle of %d: visible %t, %d days drawn, cut %t, want cut %t", length, hero.Visible, hero.AxisDays, hero.AxisTruncated, truncated)
		}
	}
}

func TestMR4ACycleThatHasNotStartedHasNoRibbon(t *testing.T) {
	if hero := heroRound4Hero(heroRound4Stats(0, 28, 28, 5, 14), dashboardcycleheroCovExactContext()); hero.Visible {
		t.Fatal("cycle day 0 draws a ribbon")
	}
}

func TestMR4TheWithheldCardIsCurrentOnlyAfterThePeriod(t *testing.T) {
	cycleContext := dashboardcycleheroCovExactContext()
	cycleContext.FertilitySuppressed = true
	for day, want := range map[int]string{3: "menstrual", 20: phaseFertilityWithheld} {
		for _, card := range heroRound4Hero(heroRound4Stats(day, 28, 28, 5, 14), cycleContext).PhaseCards {
			if card.IsCurrent != (card.Phase == want) {
				t.Errorf("day %d: card %+v, want only %q current", day, card, want)
			}
		}
	}
}

func TestMR4TheUndeterminedDaysSitBetweenTheOvulationAndTheLutealCard(t *testing.T) {
	want := []DashboardCycleHeroPhaseCard{
		{Phase: "menstrual", StartDay: 1, EndDay: 5},
		{Phase: "follicular", StartDay: 6, EndDay: 13},
		{Phase: "ovulation", StartDay: 14, EndDay: 14},
		{Phase: "unknown", StartDay: 15, EndDay: 18, IsCurrent: true},
		{Phase: "luteal", StartDay: 19, EndDay: 30},
	}
	if got := dashboardCycleHeroPhaseCards("unknown", 5, 14, 30, false, 18); !slices.Equal(got, want) {
		t.Fatalf("cards %+v, want %+v", got, want)
	}
}

func TestMR4ASpanEndingOnTheFirstDayKeepsThatDay(t *testing.T) {
	got := dashboardCycleHeroSpanFromDates(heroRound4Start, heroRound4Start.AddDate(0, 0, -3), heroRound4Start, time.Time{})
	if want := (dashboardCycleHeroDaySpan{StartDay: 1, EndDay: 1, Present: true}); got != want {
		t.Fatalf("span %+v, want %+v", got, want)
	}
}

func TestMR4TheExpectedFlowIsTheRestOfThePeriodAfterToday(t *testing.T) {
	stats := heroRound4Stats(3, 28, 28, 5, 14)
	stats.CurrentPhase = "menstrual"
	var expected []int
	for _, day := range heroRound4Hero(stats, dashboardcycleheroCovExactContext()).Days {
		if day.IsPredictedFlow {
			expected = append(expected, day.Day)
		}
	}
	if !slices.Equal(expected, []int{4, 5}) {
		t.Fatalf("on day 3 of a 5-day period the expected days are %v, want [4 5]", expected)
	}
}
