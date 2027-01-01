package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// WEB-578: a completed cycle whose temperatures were recorded densely enough to
// answer, and answered "no shift", names no ovulation — not even through the
// egg-white fallback — so it contributes no luteal sample.

func TestBBTSeriesAssessableNeedsBothCountAndDensity(t *testing.T) {
	cases := []struct {
		readings, cycleLength int
		want                  bool
	}{
		{8, 12, false},
		{9, 13, true},
		{9, 14, false},
		{19, 28, true},
		{18, 28, false},
		{18, 27, true},
	}
	for _, tc := range cases {
		if got := bbtSeriesAssessable(tc.readings, tc.cycleLength); got != tc.want {
			t.Fatalf("bbtSeriesAssessable(%d, %d) = %v, want %v", tc.readings, tc.cycleLength, got, tc.want)
		}
	}
}

// noShiftFixture is three completed 28-day cycles and the running fourth: the
// first two carry a thermal shift on cycle day 16 (luteal sample 13); the third
// carries an egg-white peak on cycle day 10 (fallback sample 17) and flat
// temperatures on its first flatDays days.
func noShiftFixture(t *testing.T, flatDays int) ([]models.DailyLog, time.Time) {
	t.Helper()
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := lutealRoundTripLogs(t, origin, 28, []int{15, 15}, lutealSignalBBT)
	third := origin.AddDate(0, 0, 56)
	fourth := origin.AddDate(0, 0, 84)
	logs = append(logs,
		models.DailyLog{Date: fourth, IsPeriod: true, CycleStart: true, Flow: models.FlowMedium},
		models.DailyLog{Date: fourth.AddDate(0, 0, 1), IsPeriod: true, Flow: models.FlowMedium},
		models.DailyLog{Date: third.AddDate(0, 0, 9), CervicalMucus: models.CervicalMucusEggWhite},
	)
	for offset := range flatDays {
		logs = append(logs, models.DailyLog{Date: third.AddDate(0, 0, offset), BBT: new(36.20)})
	}
	return logs, third
}

func TestNoShiftCompletedCycleContributesNoLutealSample(t *testing.T) {
	logs, third := noShiftFixture(t, 19)
	if !locatePastCycleOvulation(sortDailyLogs(logs), third, third.AddDate(0, 0, 28), 14, true, time.UTC).NoTemperatureShift {
		t.Fatal("expected 19 flat readings over 28 days to read as a cycle without a shift")
	}
	luteal, refined := InferUserLutealPhase(logs, time.UTC, BoundaryContext{})
	if !refined || luteal != 13 {
		t.Fatalf("expected the no-shift cycle to drop out (luteal 13 from the two shifted cycles), got %d refined=%v", luteal, refined)
	}
}

func TestSparseCompletedCycleKeepsTheEggWhiteFallback(t *testing.T) {
	logs, third := noShiftFixture(t, 18)
	if locatePastCycleOvulation(sortDailyLogs(logs), third, third.AddDate(0, 0, 28), 14, true, time.UTC).NoTemperatureShift {
		t.Fatal("18 readings over 28 days are too sparse to call the cycle shift-free")
	}
	luteal, refined := InferUserLutealPhase(logs, time.UTC, BoundaryContext{})
	if !refined || luteal != 14 {
		t.Fatalf("expected the egg-white sample to stay (mean of 13, 13, 17 = 14), got %d refined=%v", luteal, refined)
	}
}

func TestShiftedCycleIsNeverCalledShiftFree(t *testing.T) {
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := lutealRoundTripLogs(t, origin, 13, []int{8}, lutealSignalBBT)
	for offset := 6; offset < 8; offset++ {
		logs = append(logs, models.DailyLog{Date: origin.AddDate(0, 0, offset), BBT: new(36.20)})
	}
	if locatePastCycleOvulation(sortDailyLogs(logs), origin, origin.AddDate(0, 0, 13), 14, true, time.UTC).NoTemperatureShift {
		t.Fatal("a dense cycle with a confirmed shift must not read as shift-free")
	}
}

func TestStatsCycleRibbonLabelsTheNoShiftCycleAndDropsItsInferredMarks(t *testing.T) {
	logs, third := noShiftFixture(t, 19)
	spans := buildCompletedCycleSpans(logs, time.UTC, BoundaryContext{})
	owner := &models.User{Role: models.RoleOwner, CycleLength: 28, ShowHistoricalPhases: true, TrackBBT: true}

	ribbon := buildStatsCycleRibbon(owner, CycleStats{LutealPhase: 14}, logs, spans)
	if len(ribbon.Rows) != 3 || !ribbon.HasNoTemperatureShift {
		t.Fatalf("expected three rows and the stack-level note, got %d rows, note=%v", len(ribbon.Rows), ribbon.HasNoTemperatureShift)
	}
	for _, row := range ribbon.Rows {
		noShift := CalendarDaysBetween(row.Start, third) == 0
		if row.NoTemperatureShift != noShift {
			t.Fatalf("row %s: NoTemperatureShift = %v, want %v", row.Start.Format("2006-01-02"), row.NoTemperatureShift, noShift)
		}
		if !noShift {
			if row.FertileStartDay == 0 {
				t.Fatalf("row %s: a shifted cycle keeps its estimated window", row.Start.Format("2006-01-02"))
			}
			continue
		}
		if row.FertileStartDay != 0 {
			t.Fatalf("no-shift row must carry no fertile window, got day %d", row.FertileStartDay)
		}
		for _, cell := range row.Days {
			if cell.IsFertile || cell.IsFertilePeak {
				t.Fatalf("no-shift row day %d carries a fertility mark", cell.Day)
			}
			if cell.InCycle && cell.Phase != "" && cell.Phase != "menstrual" {
				t.Fatalf("no-shift row day %d carries inferred phase %q", cell.Day, cell.Phase)
			}
		}
	}

	ovulation := map[string]bool{}
	appendHistoricalCycles(map[string]bool{}, map[string]bool{}, map[string]bool{}, ovulation, logs, CycleStats{LutealPhase: 14}, owner, BoundaryContext{}, time.UTC)
	if len(ovulation) != 2 || ovulation[third.AddDate(0, 0, 13).Format("2006-01-02")] {
		t.Fatalf("expected the calendar to shade the two shifted cycles only, got %v", ovulation)
	}

	owner.TrackBBT = false
	hidden := buildStatsCycleRibbon(owner, CycleStats{LutealPhase: 14}, logs, spans)
	if hidden.HasNoTemperatureShift || hidden.Rows[2].NoTemperatureShift {
		t.Fatal("with the BBT field hidden the stack names no temperature verdict")
	}
}
