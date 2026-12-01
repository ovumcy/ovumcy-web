package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// WEB-578: a reading outside 35.0–37.8 °C stays stored and charted but never
// enters the detection series, so a fever-range value can neither lift the
// coverline over a real shift nor count as an elevated day.
func TestBBTDetectionRangeBoundsAreInclusive(t *testing.T) {
	cases := []struct {
		value float64
		want  string
	}{
		{34.99, BBTExclusionOutOfRange},
		{35.0, BBTExclusionNone},
		{37.8, BBTExclusionNone},
		{37.81, BBTExclusionOutOfRange},
		{(100.04 - 32) * 5 / 9, BBTExclusionNone},
		{(100.1 - 32) * 5 / 9, BBTExclusionOutOfRange},
	}
	for _, tc := range cases {
		logEntry := models.DailyLog{BBT: new(tc.value)}
		if got := bbtDetectionExclusion(logEntry); got != tc.want {
			t.Fatalf("bbtDetectionExclusion(%.4f) = %q, want %q", tc.value, got, tc.want)
		}
	}

	if got := bbtDetectionExclusion(models.DailyLog{CycleFactorKeys: []string{models.CycleFactorIllness}}); got != BBTExclusionNone {
		t.Fatalf("expected a day with no reading to have nothing to exclude, got %q", got)
	}
	if got := bbtExclusionLabelKey(BBTExclusionNone); got != "" {
		t.Fatalf("expected no label for a reading the detector read, got %q", got)
	}

	tagged := models.DailyLog{BBT: new(38.4), CycleFactorKeys: []string{models.CycleFactorIllness}}
	if got := bbtDetectionExclusion(tagged); got != BBTExclusionOutOfRange {
		t.Fatalf("expected the range to name an out-of-range reading on a tagged day, got %q", got)
	}
	tagged.BBT = new(36.5)
	if got := bbtDetectionExclusion(tagged); got != BBTExclusionDisturbed {
		t.Fatalf("expected an in-range reading on a tagged day to be disturbed, got %q", got)
	}
}

func TestBBTDetectionRangeKeepsAnUntaggedFeverReadingOutOfTheCoverline(t *testing.T) {
	cycleStart := cyclesignalsCovDay(t, "2025-01-01")
	nextStart := cyclesignalsCovDay(t, "2025-01-29")
	logs := []models.DailyLog{
		cyclesignalsCovBBTLog(t, "2025-01-01", 36.00),
		cyclesignalsCovBBTLog(t, "2025-01-02", 36.00),
		cyclesignalsCovBBTLog(t, "2025-01-03", 38.20),
		cyclesignalsCovBBTLog(t, "2025-01-04", 36.00),
		cyclesignalsCovBBTLog(t, "2025-01-05", 36.00),
		cyclesignalsCovBBTLog(t, "2025-01-06", 36.00),
		cyclesignalsCovBBTLog(t, "2025-01-07", 36.00),
		cyclesignalsCovBBTLog(t, "2025-01-08", 36.40),
		cyclesignalsCovBBTLog(t, "2025-01-09", 36.40),
		cyclesignalsCovBBTLog(t, "2025-01-10", 36.40),
	}

	got := inferBBTOvulationDate(logs, cycleStart, nextStart, time.UTC)
	if got.Format("2006-01-02") != "2025-01-07" {
		t.Fatalf("expected the shift found once the 38.2 °C reading leaves the window (ovulation 2025-01-07), got %v", got)
	}
}

func TestBBTDetectionRangeKeepsAFeverRunFromConfirmingAShift(t *testing.T) {
	cycleStart := cyclesignalsCovDay(t, "2025-01-01")
	nextStart := cyclesignalsCovDay(t, "2025-01-29")
	var logs []models.DailyLog
	for _, day := range []string{"2025-01-01", "2025-01-02", "2025-01-03", "2025-01-04", "2025-01-05", "2025-01-06"} {
		logs = append(logs, cyclesignalsCovBBTLog(t, day, 36.20))
	}
	logs = append(logs,
		cyclesignalsCovBBTLog(t, "2025-01-07", 37.90),
		cyclesignalsCovBBTLog(t, "2025-01-08", 38.10),
		cyclesignalsCovBBTLog(t, "2025-01-09", 38.30),
	)

	if got := inferBBTOvulationDate(logs, cycleStart, nextStart, time.UTC); !got.IsZero() {
		t.Fatalf("expected no shift from three fever-range readings, got %v", got)
	}
}

// The chart brackets exactly the readings the detector skipped, keeps their
// values, and names the reason per point.
func TestStatsBBTChartBracketsEveryReadingTheDetectorSkips(t *testing.T) {
	stats := CycleStats{LastPeriodStart: statscycleinsightsCovDay(t, "2026-01-01")}
	now := statscycleinsightsCovDay(t, "2026-01-08")
	disturbed := statscycleinsightsCovBBTLog(t, "2026-01-04", 36.60)
	disturbed.CycleFactorKeys = []string{models.CycleFactorSleepDisruption}
	logs := []models.DailyLog{
		statscycleinsightsCovBBTLog(t, "2026-01-01", 36.20),
		statscycleinsightsCovBBTLog(t, "2026-01-02", 34.60),
		statscycleinsightsCovBBTLog(t, "2026-01-03", 36.25),
		disturbed,
		statscycleinsightsCovBBTLog(t, "2026-01-05", 38.10),
		statscycleinsightsCovBBTLog(t, "2026-01-06", 36.30),
	}

	chart := buildCurrentCycleBBTChart("en", stats, logs, now, time.UTC)
	if !chart.HasExcluded {
		t.Fatalf("expected the chart to report bracketed readings")
	}
	want := map[int]string{
		2: "stats.bbt_excluded_out_of_range",
		4: "stats.bbt_excluded_disturbed",
		5: "stats.bbt_excluded_out_of_range",
	}
	for _, point := range chart.Points {
		if point.ExclusionLabelKey != want[point.Day] {
			t.Fatalf("cycle day %d: exclusion %q, want %q", point.Day, point.ExclusionLabelKey, want[point.Day])
		}
		if !point.HasValue {
			t.Fatalf("cycle day %d: an excluded reading must stay on the chart", point.Day)
		}
	}

	clean := buildCurrentCycleBBTChart("en", stats, append(logs[:1:1], logs[2], logs[5], statscycleinsightsCovBBTLog(t, "2026-01-07", 36.3), statscycleinsightsCovBBTLog(t, "2026-01-08", 36.3)), now, time.UTC)
	if clean.HasExcluded {
		t.Fatalf("expected no brackets when every reading was read")
	}
}

func TestStatsBBTDetectionRangeTextFollowsTheChartUnit(t *testing.T) {
	low, high := StatsBBTChartViewData{}.BBTDetectionRangeText("en")
	if low != "35" || high != "37.8" {
		t.Fatalf("Celsius range text = %s–%s, want 35–37.8", low, high)
	}
	low, high = StatsBBTChartViewData{TemperatureUnit: TemperatureUnitFahrenheit}.BBTDetectionRangeText("ru")
	if low != "95" || high != "100,04" {
		t.Fatalf("Fahrenheit range text = %s–%s, want 95–100,04", low, high)
	}
}
