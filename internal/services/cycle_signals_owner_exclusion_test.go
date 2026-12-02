package services

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// WEB-578 unit 7: the owner can leave one reading out of the shift detection.
// The reading leaves the detection series through bbtDetectionExclusion, and
// the chart keeps it, bracketed with its own reason.

func TestBBTOwnerExclusionReasonOrder(t *testing.T) {
	if got := bbtDetectionExclusion(models.DailyLog{BBT: new(36.5), BBTExcluded: true}); got != BBTExclusionManual {
		t.Fatalf("an excluded in-range reading: %q, want %q", got, BBTExclusionManual)
	}
	if got := bbtDetectionExclusion(models.DailyLog{BBT: new(38.4), BBTExcluded: true}); got != BBTExclusionOutOfRange {
		t.Fatalf("an excluded out-of-range reading: %q, want the range to name it", got)
	}
	tagged := models.DailyLog{BBT: new(36.5), BBTExcluded: true, CycleFactorKeys: []string{models.CycleFactorIllness}}
	if got := bbtDetectionExclusion(tagged); got != BBTExclusionManual {
		t.Fatalf("an excluded reading on a tagged day: %q, want the owner's own reason", got)
	}
	if got := bbtDetectionExclusion(models.DailyLog{BBTExcluded: true}); got != BBTExclusionNone {
		t.Fatalf("a flag without a reading excludes nothing, got %q", got)
	}
	if got := bbtExclusionLabelKey(BBTExclusionManual); got != "stats.bbt_excluded_manual" {
		t.Fatalf("label key = %q", got)
	}
}

// One warm in-range reading on cycle day 3 holds the coverline above the later
// rise, so no shift is found. Excluded by the owner, it leaves the window and
// the shift is found, ovulation on day 7.
func TestBBTOwnerExclusionLeavesDetectionButStaysOnTheChartBracketed(t *testing.T) {
	cycleStart := cyclesignalsCovDay(t, "2025-01-01")
	nextStart := cyclesignalsCovDay(t, "2025-01-29")
	build := func(excluded bool) []models.DailyLog {
		logs := []models.DailyLog{}
		for day := 1; day <= 10; day++ {
			value := 36.00
			if day == 3 {
				value = 36.50
			}
			if day >= 8 {
				value = 36.40
			}
			entry := cyclesignalsCovBBTLog(t, cycleStart.AddDate(0, 0, day-1).Format("2006-01-02"), value)
			entry.BBTExcluded = excluded && day == 3
			logs = append(logs, entry)
		}
		return logs
	}

	if got := inferBBTOvulationDate(build(false), cycleStart, nextStart, time.UTC); !got.IsZero() {
		t.Fatalf("control: the counted warm reading should hold the coverline above the rise, got a shift at %v", got)
	}
	got := inferBBTOvulationDate(build(true), cycleStart, nextStart, time.UTC)
	if got.Format("2006-01-02") != "2025-01-07" {
		t.Fatalf("with the warm reading excluded, want ovulation 2025-01-07, got %v", got)
	}

	stats := CycleStats{LastPeriodStart: cycleStart}
	chart := buildCurrentCycleBBTChart("en", stats, build(true), cyclesignalsCovDay(t, "2025-01-10"), time.UTC)
	if !chart.HasExcluded {
		t.Fatal("the chart reports no bracketed reading")
	}
	seenDay3 := false
	for _, point := range chart.Points {
		want := ""
		if point.Day == 3 {
			want = "stats.bbt_excluded_manual"
			seenDay3 = true
			if !point.HasValue || point.ValueText == "" {
				t.Fatal("the excluded reading left the chart; it must stay drawn")
			}
		}
		if point.ExclusionLabelKey != want {
			t.Fatalf("cycle day %d: exclusion %q, want %q", point.Day, point.ExclusionLabelKey, want)
		}
	}
	if !seenDay3 {
		t.Fatal("the chart has no point for cycle day 3")
	}
}

func TestBBTExclusionNeedsAReadingOnEveryWritePath(t *testing.T) {
	reading := new(36.5)

	normalized, err := NormalizeDayEntryInput(DayEntryInput{Flow: models.FlowNone, BBTExcluded: true})
	if err != nil || normalized.BBTExcluded {
		t.Fatalf("a save without a reading kept the flag: %v %v", normalized.BBTExcluded, err)
	}
	normalized, err = NormalizeDayEntryInput(DayEntryInput{Flow: models.FlowNone, BBT: reading, BBTExcluded: true})
	if err != nil || !normalized.BBTExcluded {
		t.Fatalf("a save with a reading dropped the flag: %v %v", normalized.BBTExcluded, err)
	}

	stored := models.DailyLog{BBT: reading, BBTExcluded: true}
	if merged := mergeDayEntryPatch(stored, DayEntryInput{Notes: "x"}, DayEntryFields{Notes: true}); !merged.BBTExcluded {
		t.Fatal("a patch that does not name the flag cleared it")
	}
	if merged := mergeDayEntryPatch(stored, DayEntryInput{}, DayEntryFields{BBT: true}); merged.BBTExcluded {
		t.Fatal("a patch removing the reading kept its exclusion")
	}
	if merged := mergeDayEntryPatch(stored, DayEntryInput{}, DayEntryFields{BBTExcluded: true}); merged.BBTExcluded {
		t.Fatal("a patch stating false kept the flag")
	}

	hidden := mergePreservedDayEntryInput(stored, DayEntryInput{PreserveBBT: true})
	if !hidden.BBTExcluded || hidden.BBT == nil {
		t.Fatal("a form that hides the temperature changed the stored exclusion")
	}

	if !dayEntryPatchConflicts(models.DailyLog{BBT: reading, BBTExcluded: true}, DayEntryInput{BBT: reading, BBTExcluded: false},
		DayEntryFields{BBTExcluded: true}, DayEntryBase{Values: DayEntryInput{BBT: reading, BBTExcluded: false}, Fields: DayEntryFields{BBTExcluded: true}}) {
		t.Fatal("a patch based on a flag another write has since changed was not refused")
	}
}

// The flag survives the owner's export and import, and a file written before
// the flag existed imports with every reading counted.
func TestBBTExclusionRoundTripsThroughTheExportAndImportsFalseFromAnOldFile(t *testing.T) {
	stored := models.DailyLog{BBT: new(36.55), BBTExcluded: true}
	raw, err := json.Marshal(ExportJSONEntry{Date: "2026-03-04", BBT: normalizeExportBBT(stored.BBT), BBTExcluded: exportBBTExcluded(stored)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded ExportJSONEntry
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if input := normalizeImportEntryInput(decoded); !input.BBTExcluded || input.BBT == nil {
		t.Fatalf("the exported flag did not import: %+v (file %s)", input, raw)
	}

	if exportBBTExcluded(models.DailyLog{BBTExcluded: true}) {
		t.Fatal("the export stated an exclusion beside no reading")
	}

	var legacy ExportJSONEntry
	if err := json.Unmarshal([]byte(`{"date":"2026-03-04","period":false,"bbt":36.55}`), &legacy); err != nil {
		t.Fatalf("unmarshal legacy: %v", err)
	}
	if input := normalizeImportEntryInput(legacy); input.BBTExcluded || input.BBT == nil {
		t.Fatalf("an old export without the key must import the reading counted: %+v", input)
	}

	if input := normalizeImportEntryInput(ExportJSONEntry{BBTExcluded: true}); input.BBTExcluded {
		t.Fatal("an imported flag beside no reading was kept")
	}

	row := ExportCSVRow{BBT: new(36.55), BBTExcluded: true}
	columns, headers := row.Columns(), ExportCSVHeaders()
	if len(columns) != len(headers) || headers[len(headers)-1] != "BBT excluded" || columns[len(columns)-1] != "Yes" {
		t.Fatalf("CSV column: header %q value %q (%d/%d)", headers[len(headers)-1], columns[len(columns)-1], len(headers), len(columns))
	}
}
