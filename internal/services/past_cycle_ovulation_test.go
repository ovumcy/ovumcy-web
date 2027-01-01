package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// pastOvulationOwner tracks temperatures and asks for fertile windows on past
// cycles: the switch that lets the calendar and the cycle stack draw them.
func pastOvulationOwner() *models.User {
	return &models.User{Role: models.RoleOwner, CycleLength: 28, ShowHistoricalPhases: true, TrackBBT: true}
}

// calendarPastMarks is what the January 2026 grid draws: the ovulation days and
// the days of a fertile window, by date.
func calendarPastMarks(user *models.User, logs []models.DailyLog, stats CycleStats, location *time.Location) (ovulation []string, fertile []string) {
	monthStart := time.Date(2026, time.January, 1, 0, 0, 0, 0, location)
	now := time.Date(2026, time.March, 5, 12, 0, 0, 0, location)
	for _, day := range BuildCalendarDayStates(user, monthStart, logs, stats, now, location) {
		if day.DateString[:7] != "2026-01" {
			continue
		}
		if day.IsOvulation {
			ovulation = append(ovulation, day.DateString)
		}
		if day.IsFertility || day.IsOvulation {
			fertile = append(fertile, day.DateString)
		}
	}
	return ovulation, fertile
}

func ribbonOvulationDay(row StatsCycleRibbonRow) int {
	for _, cell := range row.Days {
		if cell.Phase == statsCycleRibbonOvulationPhase {
			return cell.Day
		}
	}
	return 0
}

// Two completed 28-day cycles whose temperatures place the ovulation on cycle
// day 18 and on cycle day 12. Their mean luteal length, 13, would put it on day
// 15 in both, a day neither cycle recorded.
func TestPastOvulationIsTheDayTheTemperaturesNamedOnEverySurface(t *testing.T) {
	zones := []string{"UTC", "America/New_York", "Pacific/Auckland"}
	for _, zone := range zones {
		t.Run(zone, func(t *testing.T) {
			location, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatalf("load %s: %v", zone, err)
			}
			origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
			logs := lutealRoundTripLogs(t, origin, 28, []int{18, 12}, lutealSignalBBT)
			stats := CycleStats{LutealPhase: 13, AveragePeriodLength: 2, CurrentCycleDay: 8}
			user := pastOvulationOwner()

			ovulation, fertile := calendarPastMarks(user, logs, stats, location)
			if len(ovulation) != 1 || ovulation[0] != "2026-01-18" {
				t.Errorf("calendar: ovulation on %v, want [2026-01-18], the day the temperatures named", ovulation)
			}
			if len(fertile) != 6 || fertile[0] != "2026-01-13" || fertile[5] != "2026-01-18" {
				t.Errorf("calendar: fertile days %v, want the six days 2026-01-13 to 2026-01-18", fertile)
			}

			spans := buildCompletedCycleSpans(logs, location, BoundaryContext{})
			ribbon := buildStatsCycleRibbon(user, stats, logs, spans)
			if len(ribbon.Rows) != 2 {
				t.Fatalf("expected two rows, got %d", len(ribbon.Rows))
			}
			for index, want := range []struct{ ovulation, fertileStart int }{{18, 13}, {12, 7}} {
				row := ribbon.Rows[index]
				if got := ribbonOvulationDay(row); got != want.ovulation || row.FertileStartDay != want.fertileStart || row.FertileEndDay != want.ovulation {
					t.Errorf("cycle stack row %d: ovulation day %d, fertile %d-%d, want day %d, fertile %d-%d",
						index, got, row.FertileStartDay, row.FertileEndDay, want.ovulation, want.fertileStart, want.ovulation)
				}
			}

			today := time.Date(2026, time.March, 5, 0, 0, 0, 0, location)
			history := buildStatsCycleHistory(user, stats, logs, spans, today, location)
			if len(history.Rows) != 2 || history.Rows[1].LutealLength != 10 || history.Rows[0].LutealLength != 16 {
				t.Errorf("cycle history: %+v, want luteal lengths 16 (newest) and 10", history.Rows)
			}
		})
	}
}

// Three 28-day cycles with ovulation on days 18, 12 and 18: their mean luteal
// length, 12, puts the estimate on day 16. A day logged on the measured ovulation
// counts as the ovulation phase, and as luteal (day 18) or follicular (day 12)
// where temperatures are not tracked.
func TestPhaseInsightsSortDaysByTheSameOvulation(t *testing.T) {
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	ovulationDays := []int{18, 12, 18}
	logs := lutealRoundTripLogs(t, origin, 28, ovulationDays, lutealSignalBBT)
	for cycle, ovulationDay := range ovulationDays {
		logs = append(logs, models.DailyLog{Date: origin.AddDate(0, 0, 28*cycle+ovulationDay-1), Mood: 5, SymptomIDs: []uint{1}})
	}
	symptomByID := map[uint]models.SymptomType{1: {ID: 1, Name: "Headache"}}
	service := NewStatsService(&stubStatsDayReader{}, &stubStatsSymptomReader{})

	for _, tc := range []struct {
		tracked                       bool
		follicular, ovulation, luteal int
	}{
		{tracked: true, ovulation: 3},
		{tracked: false, follicular: 1, luteal: 2},
	} {
		user := pastOvulationOwner()
		user.TrackBBT = tc.tracked
		want := map[string]int{"menstrual": 0, "follicular": tc.follicular, "ovulation": tc.ovulation, "luteal": tc.luteal}

		moods, _ := service.BuildPhaseMoodInsights(user, logs, time.UTC, BoundaryContext{})
		if len(moods) != 4 {
			t.Fatalf("temperatures tracked %t: %d mood phases, want 4", tc.tracked, len(moods))
		}
		for _, insight := range moods {
			if insight.EntryCount != want[insight.Phase] {
				t.Errorf("temperatures tracked %t: %d mood days in %s, want %d", tc.tracked, insight.EntryCount, insight.Phase, want[insight.Phase])
			}
		}

		symptoms, _ := buildPhaseSymptomInsightsWithMap(tc.tracked, logs, time.UTC, symptomByID, BoundaryContext{})
		if len(symptoms) != 4 {
			t.Fatalf("temperatures tracked %t: %d symptom phases, want 4", tc.tracked, len(symptoms))
		}
		for _, insight := range symptoms {
			logged := 0
			for _, item := range insight.Items {
				logged += item.Count
			}
			if logged != want[insight.Phase] {
				t.Errorf("temperatures tracked %t: %d symptom days in %s, want %d", tc.tracked, logged, insight.Phase, want[insight.Phase])
			}
		}
	}
}

// The phase cards need three cycles they can place. A flat temperature curve
// answers "no shift", so its cycle does not count towards them.
func TestPhaseInsightsLeaveOutACycleWithoutAnOvulation(t *testing.T) {
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	flat := 36.20
	service := NewStatsService(&stubStatsDayReader{}, &stubStatsSymptomReader{})

	for _, tc := range []struct {
		name          string
		ovulationDays []int
		wantMoodDays  int
	}{
		{"three cycles, one without a shift", []int{18, 18, 18}, 0},
		{"four cycles, one without a shift", []int{18, 18, 18, 18}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := lutealRoundTripLogs(t, origin, 28, tc.ovulationDays, lutealSignalBBT)
			firstNextStart := origin.AddDate(0, 0, 28)
			for index := range logs {
				if logs[index].BBT != nil && logs[index].Date.Before(firstNextStart) {
					logs[index].BBT = &flat
				}
			}
			for offset := bbtCoverlineWindow; offset < 28; offset++ {
				logs = append(logs, models.DailyLog{Date: origin.AddDate(0, 0, offset), BBT: &flat})
			}
			for cycle := range tc.ovulationDays {
				logs = append(logs, models.DailyLog{Date: origin.AddDate(0, 0, 28*cycle+7), Mood: 4})
			}

			insights, shown := service.BuildPhaseMoodInsights(pastOvulationOwner(), logs, time.UTC, BoundaryContext{})
			moodDays := 0
			for _, insight := range insights {
				moodDays += insight.EntryCount
			}
			if shown != (tc.wantMoodDays > 0) || moodDays != tc.wantMoodDays {
				t.Errorf("card shown %t with %d mood days, want %d", shown, moodDays, tc.wantMoodDays)
			}
		})
	}
}

// Without a temperature answer the estimate counts back from the next start.
func TestPastOvulationWithoutAShiftIsTheEstimate(t *testing.T) {
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	stats := CycleStats{LutealPhase: 13, AveragePeriodLength: 2, CurrentCycleDay: 8}

	cases := []struct {
		name string
		user func() *models.User
		kind lutealSignalKind
	}{
		{"temperatures are not tracked", func() *models.User {
			user := pastOvulationOwner()
			user.TrackBBT = false
			return user
		}, lutealSignalBBT},
		{"only mucus was recorded", pastOvulationOwner, lutealSignalEggWhite},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := lutealRoundTripLogs(t, origin, 28, []int{18, 12}, tc.kind)
			ovulation, _ := calendarPastMarks(tc.user(), logs, stats, time.UTC)
			if len(ovulation) != 1 || ovulation[0] != "2026-01-15" {
				t.Errorf("calendar: ovulation on %v, want [2026-01-15]", ovulation)
			}
			ribbon := buildStatsCycleRibbon(tc.user(), stats, logs, buildCompletedCycleSpans(logs, time.UTC, BoundaryContext{}))
			if len(ribbon.Rows) != 2 || ribbonOvulationDay(ribbon.Rows[0]) != 15 {
				t.Errorf("cycle stack: want the ovulation on cycle day 15, got %+v", ribbon.Rows)
			}
		})
	}
}

// A 21-day cycle leaves no room for a luteal phase of 18 days. The day the
// arithmetic then falls back to is the earliest it allows, not an estimate.
func TestPastOvulationThatDoesNotFitTheCycleIsNotDrawn(t *testing.T) {
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := make([]models.DailyLog, 0, 3)
	for cycle := range 3 {
		logs = append(logs, models.DailyLog{Date: origin.AddDate(0, 0, 21*cycle), IsPeriod: true, CycleStart: true, Flow: models.FlowMedium})
	}
	user := pastOvulationOwner()
	spans := buildCompletedCycleSpans(logs, time.UTC, BoundaryContext{})

	tooLong := CycleStats{LutealPhase: 18, AveragePeriodLength: 2, CurrentCycleDay: 8}
	if ovulation, fertile := calendarPastMarks(user, logs, tooLong, time.UTC); len(ovulation)+len(fertile) != 0 {
		t.Errorf("calendar: ovulation %v, fertile %v, want neither", ovulation, fertile)
	}
	if day := ribbonOvulationDay(buildStatsCycleRibbon(user, tooLong, logs, spans).Rows[0]); day != 0 {
		t.Errorf("cycle stack: ovulation on cycle day %d, want none", day)
	}
	today := time.Date(2026, time.March, 5, 0, 0, 0, 0, time.UTC)
	for _, row := range buildStatsCycleHistory(user, tooLong, logs, spans, today, time.UTC).Rows {
		if row.LutealLength != 0 {
			t.Errorf("cycle history: luteal length %d, want none", row.LutealLength)
		}
	}

	fits := CycleStats{LutealPhase: 14, AveragePeriodLength: 2, CurrentCycleDay: 8}
	if ovulation, _ := calendarPastMarks(user, logs, fits, time.UTC); len(ovulation) != 2 || ovulation[0] != "2026-01-07" || ovulation[1] != "2026-01-28" {
		t.Errorf("calendar: ovulation on %v, want [2026-01-07 2026-01-28] where the luteal phase fits", ovulation)
	}
}

// Three cycles with ovulation on day 18 give this owner a luteal length of 10,
// so the running cycle's ovulation is expected on 2026-04-12 (day 18), four
// days after the day a length of 14 gives. Bleeding on 2026-04-15 is three days
// after it, and bleeding on 2026-04-18 six.
func TestEarlyBleedingNoticeCountsFromThePersonalLutealLength(t *testing.T) {
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := lutealRoundTripLogs(t, origin, 28, []int{18, 18, 18}, lutealSignalBBT)
	previousStart := mustParseCycleStartPolicyDay(t, "2026-03-26")
	user := &models.User{Role: models.RoleOwner, CycleLength: 28, TrackBBT: true}

	for _, tc := range []struct {
		target  string
		wantGap int
		wantOK  bool
	}{
		{"2026-04-15", 0, false},
		{"2026-04-17", 0, false},
		{"2026-04-18", 6, true},
		{"2026-04-22", 10, true},
	} {
		target := mustParseCycleStartPolicyDay(t, tc.target)
		gap, ok := potentialImplantationGapDays(user, logs, target, previousStart)
		if gap != tc.wantGap || ok != tc.wantOK {
			t.Errorf("bleeding on %s: (%d, %t), want (%d, %t)", tc.target, gap, ok, tc.wantGap, tc.wantOK)
		}
	}
}
