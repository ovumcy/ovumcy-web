package services

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// exportCyclesFixture is cycleHistoryFixture (whose third cycle logs peak-type
// mucus on day 10) with stretchy mucus on the second cycle's day 12, a wet
// sensation on day 13 and creamy mucus on day 14.
func exportCyclesFixture(t *testing.T) ([]models.DailyLog, time.Time, time.Time) {
	t.Helper()
	logs, third := cycleHistoryFixture(t, 19)
	second := third.AddDate(0, 0, -28)
	logs = append(logs,
		models.DailyLog{Date: second.AddDate(0, 0, 11), MucusAppearance: models.MucusAppearanceStretchy},
		models.DailyLog{Date: second.AddDate(0, 0, 12), MucusSensation: models.MucusSensationWet},
		models.DailyLog{Date: second.AddDate(0, 0, 13), MucusAppearance: models.MucusAppearanceCreamy},
	)
	return logs, second.AddDate(0, 0, -28), third
}

func buildExportCyclesForTest(t *testing.T, logs []models.DailyLog, from *time.Time, to *time.Time, today time.Time) (ExportCycles, *stubExportDayReader) {
	t.Helper()
	reader := &stubExportDayReader{logs: logs}
	service := NewExportService(reader, &stubExportSymptomReader{})
	cycles, err := service.BuildCycles(context.Background(), &models.User{ID: 42, Role: models.RoleOwner}, from, to, today, time.UTC)
	if err != nil {
		t.Fatalf("BuildCycles() unexpected error: %v", err)
	}
	return cycles, reader
}

func TestExportCyclesSummariseTheCompletedCyclesOldestFirst(t *testing.T) {
	logs, first, third := exportCyclesFixture(t)
	cycles, reader := buildExportCyclesForTest(t, logs, nil, nil, third.AddDate(0, 0, 30))

	if !slices.Equal(reader.ownerIDs, []uint{42}) {
		t.Fatalf("expected one read under the owner's id, got %v", reader.ownerIDs)
	}
	want := []ExportCycleSummary{
		{Cycle: 1, Start: first.Format(exportDateLayout), Length: 28, Shift: CycleHistoryShiftConfirmed, ShiftRule: BBTShiftRuleStandard, FirstHighCycleDay: 16, ExcludedReadings: 1, NewThermometerCycleDay: 3},
		{Cycle: 2, Start: first.AddDate(0, 0, 28).Format(exportDateLayout), Length: 28, Shift: CycleHistoryShiftConfirmed, ShiftRule: BBTShiftRuleStandard, FirstHighCycleDay: 16, ExcludedReadings: 1, LastPeakMucusCycleDay: 13},
		{Cycle: 3, Start: third.Format(exportDateLayout), Length: 28, Shift: CycleHistoryShiftNone, LastPeakMucusCycleDay: 10},
	}
	if !slices.Equal(cycles.Summaries, want) {
		t.Fatalf("expected summaries\n%+v\ngot\n%+v", want, cycles.Summaries)
	}
	if got := cycles.Summaries[1].Columns(); !slices.Equal(got, []string{"2", want[1].Start, "28", "Confirmed", "Standard", "16", "1", "", "13"}) {
		t.Fatalf("unexpected cycle CSV columns %v", got)
	}
	if len(ExportCycleCSVHeaders()) != len(cycles.Summaries[0].Columns()) {
		t.Fatal("expected one cycle CSV header per column")
	}
}

func TestExportCyclesPlaceEachDayInItsCycle(t *testing.T) {
	logs, first, third := exportCyclesFixture(t)
	cycles, _ := buildExportCyclesForTest(t, logs, nil, nil, third.AddDate(0, 0, 30))

	for _, tc := range []struct {
		date        time.Time
		number, day int
		description string
	}{
		{first.AddDate(0, 0, -1), 0, 0, "a day before the first start"},
		{first, 1, 1, "the first start"},
		{first.AddDate(0, 0, 27), 1, 28, "the first cycle's last day"},
		{third.AddDate(0, 0, 29), 4, 2, "a day of the running cycle"},
	} {
		number, day := cycles.Position(tc.date.Format(exportDateLayout))
		if number != tc.number || day != tc.day {
			t.Fatalf("%s: expected cycle %d day %d, got %d day %d", tc.description, tc.number, tc.day, number, day)
		}
	}
}

func TestExportCyclesCountOnlyTheCyclesTheRangeCarries(t *testing.T) {
	logs, first, third := exportCyclesFixture(t)
	from := first.AddDate(0, 0, 10)
	to := third.AddDate(0, 0, 10)
	cycles, _ := buildExportCyclesForTest(t, logs, &from, &to, third.AddDate(0, 0, 30))

	if len(cycles.Summaries) != 1 || cycles.Summaries[0].Cycle != 1 || cycles.Summaries[0].Start != first.AddDate(0, 0, 28).Format(exportDateLayout) {
		t.Fatalf("expected only the second cycle, numbered 1, got %+v", cycles.Summaries)
	}
	if number, day := cycles.Position(from.Format(exportDateLayout)); number != 0 || day != 0 {
		t.Fatalf("expected a day of a cycle opened before the range to carry no position, got %d/%d", number, day)
	}
	if number, day := cycles.Position(third.AddDate(0, 0, 4).Format(exportDateLayout)); number != 2 || day != 5 {
		t.Fatalf("expected the third cycle to be the range's second, got %d/%d", number, day)
	}
}

func TestExportCyclesLeaveOutACycleWhoseNextStartIsAhead(t *testing.T) {
	logs, _, third := exportCyclesFixture(t)
	cycles, _ := buildExportCyclesForTest(t, logs, nil, nil, third.AddDate(0, 0, 26))
	if len(cycles.Summaries) != 2 {
		t.Fatalf("expected only the two cycles closed by today, got %+v", cycles.Summaries)
	}
}

// failingSecondReadDayReader serves the first read and fails every later one,
// the cycle read that follows the range read.
type failingSecondReadDayReader struct {
	logs  []models.DailyLog
	reads int
}

func (reader *failingSecondReadDayReader) FetchLogsForOptionalRange(context.Context, uint, *time.Time, *time.Time, *time.Location) ([]models.DailyLog, error) {
	reader.reads++
	if reader.reads > 1 {
		return nil, context.DeadlineExceeded
	}
	return reader.logs, nil
}

func TestExportBuildsInCyclesFailWhenTheCycleReadFails(t *testing.T) {
	user := &models.User{ID: 42}
	today := time.Now().UTC()
	service := NewExportService(&failingSecondReadDayReader{}, &stubExportSymptomReader{})
	if _, _, err := service.BuildJSONEntriesInCycles(context.Background(), user, nil, nil, today, time.UTC); err == nil {
		t.Fatal("expected the JSON build to fail with the cycle read")
	}
	service = NewExportService(&failingSecondReadDayReader{}, &stubExportSymptomReader{})
	if _, err := service.BuildCSVRowsInCycles(context.Background(), user, nil, nil, today, time.UTC); err == nil {
		t.Fatal("expected the CSV build to fail with the cycle read")
	}
	service = NewExportService(&stubExportDayReader{err: context.Canceled}, &stubExportSymptomReader{})
	if _, _, err := service.BuildJSONEntriesInCycles(context.Background(), user, nil, nil, today, time.UTC); err == nil {
		t.Fatal("expected the JSON build to fail with the range read")
	}
	if _, err := service.BuildCSVRowsInCycles(context.Background(), user, nil, nil, today, time.UTC); err == nil {
		t.Fatal("expected the CSV build to fail with the range read")
	}
}

func TestExportCycleCSVLabelsNameEveryVerdictAndRule(t *testing.T) {
	for value, want := range map[string]string{
		CycleHistoryShiftConfirmed:     "Confirmed",
		CycleHistoryShiftNone:          "None detected",
		CycleHistoryShiftNotAssessable: "Not assessable",
	} {
		if got := csvCycleShiftLabel(value); got != want {
			t.Fatalf("csvCycleShiftLabel(%q) = %q, want %q", value, got, want)
		}
	}
	for value, want := range map[string]string{
		BBTShiftRuleStandard:      "Standard",
		BBTShiftRuleFourthReading: "Fourth reading",
		BBTShiftRuleOneDip:        "One dip",
		"":                        "",
	} {
		if got := csvCycleShiftRuleLabel(value); got != want {
			t.Fatalf("csvCycleShiftRuleLabel(%q) = %q, want %q", value, got, want)
		}
	}
	if number, day := (ExportCycles{starts: []time.Time{time.Date(2026, time.January, 5, 0, 0, 0, 0, time.UTC)}}).Position("not-a-date"); number != 0 || day != 0 {
		t.Fatalf("expected no position for a malformed date, got %d/%d", number, day)
	}
}

func TestExportCyclesStopOnACancelledRequest(t *testing.T) {
	logs, _, third := exportCyclesFixture(t)
	service := NewExportService(&stubExportDayReader{logs: logs}, &stubExportSymptomReader{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.BuildCycles(ctx, &models.User{ID: 42, Role: models.RoleOwner}, nil, nil, third.AddDate(0, 0, 30), time.UTC); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the cancelled request to stop the cycle walk, got %v", err)
	}
}

func TestExportCyclesPassTheReadErrorOn(t *testing.T) {
	service := NewExportService(&stubExportDayReader{err: context.Canceled}, &stubExportSymptomReader{})
	if _, err := service.BuildCycles(context.Background(), &models.User{ID: 42}, nil, nil, time.Now().UTC(), time.UTC); err == nil {
		t.Fatal("expected the read error")
	}
}
