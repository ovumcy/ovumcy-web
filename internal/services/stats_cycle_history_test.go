package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// cycleHistoryFixture is noShiftFixture with an owner-excluded reading in the
// first cycle, an out-of-range one in the second, and measurement details on
// the first cycle's readings: 06:00 except an 08:00 reading on the first
// elevated day, and a new thermometer on cycle day 3.
func cycleHistoryFixture(t *testing.T, flatDays int) ([]models.DailyLog, time.Time) {
	t.Helper()
	logs, third := noShiftFixture(t, flatDays)
	origin := third.AddDate(0, 0, -56)
	for index := range logs {
		offset := CalendarDaysBetween(origin, logs[index].Date)
		if logs[index].BBT == nil || offset < 0 || offset >= 28 {
			continue
		}
		minutes := 6 * 60
		if offset == 15 {
			minutes = 8 * 60
		}
		logs[index].BBTTimeMinutes = &minutes
		logs[index].NewThermometer = offset == 2
	}
	logs = append(logs,
		models.DailyLog{Date: origin.AddDate(0, 0, 10), BBT: new(37.00), BBTExcluded: true},
		models.DailyLog{Date: origin.AddDate(0, 0, 38), BBT: new(38.20)},
	)
	return logs, third
}

func buildCycleHistoryForTest(user *models.User, logs []models.DailyLog, today time.Time) StatsCycleHistory {
	spans := buildCompletedCycleSpans(logs, time.UTC, BoundaryContext{Today: today})
	return buildStatsCycleHistory(user, CycleStats{}, logs, spans, today, time.UTC)
}

func TestCycleHistoryDescribesEachCompletedCycleNewestFirst(t *testing.T) {
	logs, third := cycleHistoryFixture(t, 19)
	user := &models.User{Role: models.RoleOwner, TrackBBT: true, TrackBBTDetails: true}
	history := buildCycleHistoryForTest(user, logs, third.AddDate(0, 0, 30))

	if !history.ShowBBT || !history.ShowLuteal || !history.ShowDetails || len(history.Rows) != 3 {
		t.Fatalf("expected three rows with every column, got %+v", history)
	}
	newest, middle, oldest := history.Rows[0], history.Rows[1], history.Rows[2]
	if !newest.Start.Equal(third) || newest.CycleLength != 28 || newest.ShiftStatus != CycleHistoryShiftNone || newest.LutealLength != 0 {
		t.Fatalf("expected the flat third cycle first, as no shift and no luteal length, got %+v", newest)
	}
	for _, row := range []StatsCycleHistoryRow{middle, oldest} {
		if row.ShiftStatus != CycleHistoryShiftConfirmed || row.ShiftRule != BBTShiftRuleStandard || row.LutealLength != 13 {
			t.Fatalf("expected a standard-rule shift with a 13-day luteal phase, got %+v", row)
		}
		if row.ExcludedReadings != 1 {
			t.Fatalf("expected one excluded reading per shifted cycle, got %+v", row)
		}
	}
	if oldest.NewThermometerDay != 3 || oldest.FarFromUsualCount != 1 {
		t.Fatalf("expected the oldest cycle to note the day-3 thermometer and one far reading, got %+v", oldest)
	}
	if middle.NewThermometerDay != 0 || middle.FarFromUsualCount != 0 {
		t.Fatalf("expected no notes on an untimed cycle, got %+v", middle)
	}
}

func TestCycleHistoryCallsASparseCycleNotAssessable(t *testing.T) {
	logs, third := cycleHistoryFixture(t, 18)
	user := &models.User{Role: models.RoleOwner, TrackBBT: true}
	history := buildCycleHistoryForTest(user, logs, third.AddDate(0, 0, 30))
	if len(history.Rows) != 3 || history.Rows[0].ShiftStatus != CycleHistoryShiftNotAssessable {
		t.Fatalf("expected 18 readings over 28 days to read as not assessable, got %+v", history.Rows)
	}
	if history.ShowDetails || history.Rows[2].NewThermometerDay != 0 || history.Rows[2].FarFromUsualCount != 0 {
		t.Fatal("expected no measurement notes while the details setting is off")
	}
}

func TestCycleHistoryLeavesOutACycleWhoseNextStartIsAhead(t *testing.T) {
	logs, third := cycleHistoryFixture(t, 19)
	user := &models.User{Role: models.RoleOwner, TrackBBT: true}
	history := buildCycleHistoryForTest(user, logs, third.AddDate(0, 0, 26))
	if len(history.Rows) != 2 || !history.Rows[0].Start.Equal(third.AddDate(0, 0, -28)) {
		t.Fatalf("expected only the two cycles closed by today, got %+v", history.Rows)
	}
}

// The luteal length is read off an estimated ovulation, so it follows the
// inferred phases' gate; the shift itself is a statement about the readings.
func TestCycleHistoryWithholdsTheLutealLengthWhilePredictionsAreSuppressed(t *testing.T) {
	logs, third := cycleHistoryFixture(t, 19)
	user := &models.User{Role: models.RoleOwner, TrackBBT: true, UnpredictableCycle: true}
	history := buildCycleHistoryForTest(user, logs, third.AddDate(0, 0, 30))
	if history.ShowLuteal {
		t.Fatal("expected the luteal column withheld in unpredictable mode")
	}
	for _, row := range history.Rows {
		if row.LutealLength != 0 {
			t.Fatalf("expected no luteal length in unpredictable mode, got %+v", row)
		}
	}
	if history.Rows[1].ShiftStatus != CycleHistoryShiftConfirmed {
		t.Fatalf("expected the recorded shift to stay, got %+v", history.Rows[1])
	}
}

func TestCycleHistoryCarriesNoTemperatureColumnWithBBTOff(t *testing.T) {
	logs, third := cycleHistoryFixture(t, 19)
	user := &models.User{Role: models.RoleOwner, TrackBBTDetails: true}
	history := buildCycleHistoryForTest(user, logs, third.AddDate(0, 0, 30))
	if history.ShowBBT || history.ShowLuteal || history.ShowDetails || len(history.Rows) != 3 {
		t.Fatalf("expected start and length only, got %+v", history)
	}
	for _, row := range history.Rows {
		if row.ShiftStatus != "" || row.ExcludedReadings != 0 || row.LutealLength != 0 {
			t.Fatalf("expected no temperature fields with BBT off, got %+v", row)
		}
	}
}

func TestCycleHistoryShiftLabelKeyNamesEveryState(t *testing.T) {
	cases := map[string]StatsCycleHistoryRow{
		"stats.cycle_history_shift_standard":       {ShiftStatus: CycleHistoryShiftConfirmed, ShiftRule: BBTShiftRuleStandard},
		"stats.cycle_history_shift_fourth_reading": {ShiftStatus: CycleHistoryShiftConfirmed, ShiftRule: BBTShiftRuleFourthReading},
		"stats.cycle_history_shift_one_dip":        {ShiftStatus: CycleHistoryShiftConfirmed, ShiftRule: BBTShiftRuleOneDip},
		"stats.cycle_history_shift_none":           {ShiftStatus: CycleHistoryShiftNone},
		"stats.cycle_history_shift_not_assessable": {ShiftStatus: CycleHistoryShiftNotAssessable},
	}
	for want, row := range cases {
		if got := row.ShiftLabelKey(); got != want {
			t.Fatalf("ShiftLabelKey(%+v) = %q, want %q", row, got, want)
		}
	}
}
