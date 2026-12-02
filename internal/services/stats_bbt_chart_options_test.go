package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func bbtOverlayPeriodLog(t *testing.T, day string) models.DailyLog {
	t.Helper()
	return models.DailyLog{Date: statscycleinsightsCovDay(t, day), IsPeriod: true, CycleStart: true}
}

// bbtOverlayFixture is a previous cycle opened on 2025-12-04 with a reading
// on every one of its first 20 days, then the current cycle opened on
// 2026-01-01 with readings on days 1-10.
func bbtOverlayFixture(t *testing.T, previousReadings int) (StatsBBTChartViewData, []models.DailyLog, time.Time, time.Time) {
	t.Helper()

	previousStart := statscycleinsightsCovDay(t, "2025-12-04")
	cycleStart := statscycleinsightsCovDay(t, "2026-01-01")
	today := statscycleinsightsCovDay(t, "2026-01-12")
	logs := []models.DailyLog{bbtOverlayPeriodLog(t, "2025-12-04"), bbtOverlayPeriodLog(t, "2026-01-01")}
	for offset := range previousReadings {
		logs = append(logs, models.DailyLog{Date: previousStart.AddDate(0, 0, offset), BBT: new(36.00 + float64(offset)/100)})
	}
	for offset := range 10 {
		logs = append(logs, models.DailyLog{Date: cycleStart.AddDate(0, 0, offset), BBT: new(36.40)})
	}

	chart := buildCurrentCycleBBTChart("en", CycleStats{LastPeriodStart: cycleStart}, logs, today, time.UTC)
	if len(chart.Labels) != 10 {
		t.Fatalf("fixture premise: expected a 10-day current chart, got %d", len(chart.Labels))
	}
	return chart, logs, cycleStart, today
}

// TestBBTChartOverlayStopsAtTheDaysThisCycleHasCharted pins the medical-safety
// half of the previous-cycle overlay: it is aligned by cycle day and clipped to
// the current chart's axis, so the previous cycle's days 11-20 — days this
// cycle has not reached — are never handed to the page, where they would read
// as a forecast for this cycle.
func TestBBTChartOverlayStopsAtTheDaysThisCycleHasCharted(t *testing.T) {
	chart, logs, cycleStart, today := bbtOverlayFixture(t, 20)

	overlaid := chart.withPreviousCycleOverlay(nil, "en", logs, cycleStart, today, time.UTC)

	if !overlaid.HasPreviousCycle {
		t.Fatal("expected an overlay from a previous cycle with 20 readings")
	}
	if len(overlaid.PreviousCycleValues) != len(chart.Labels) {
		t.Fatalf("overlay spans %d days, want the current axis of %d", len(overlaid.PreviousCycleValues), len(chart.Labels))
	}
	for index, value := range overlaid.PreviousCycleValues {
		want := roundTemperatureValue(36.00 + float64(index)/100)
		if value == nil || roundTemperatureValue(*value) != want {
			t.Fatalf("overlay day %d = %v, want the previous cycle's day %d reading %v", index+1, value, index+1, want)
		}
		if overlaid.Points[index].PreviousValueText == "" {
			t.Fatalf("table point for day %d lost the previous cycle's reading text", index+1)
		}
	}
	if overlaid.HasBaseline != chart.HasBaseline || overlaid.HasMarker != chart.HasMarker {
		t.Fatal("the overlay changed the current cycle's coverline or marker")
	}
	if chart.HasPreviousCycle || chart.Points[0].PreviousValueText != "" {
		t.Fatal("the overlay rewrote the chart it started from")
	}
}

// TestBBTChartOverlayNeedsAsManyReadingsAsAChartOfItsOwn keeps a sparse
// previous cycle off the chart: below minimumBBTChartReadings it would not get
// a chart of its own either.
func TestBBTChartOverlayNeedsAsManyReadingsAsAChartOfItsOwn(t *testing.T) {
	chart, logs, cycleStart, today := bbtOverlayFixture(t, minimumBBTChartReadings-1)

	if overlaid := chart.withPreviousCycleOverlay(nil, "en", logs, cycleStart, today, time.UTC); overlaid.HasPreviousCycle || overlaid.PreviousCycleValues != nil {
		t.Fatalf("expected no overlay from %d previous readings", minimumBBTChartReadings-1)
	}

	first := buildCurrentCycleBBTChart("en", CycleStats{LastPeriodStart: cycleStart}, logs[1:], today, time.UTC)
	if overlaid := first.withPreviousCycleOverlay(nil, "en", logs[1:], cycleStart, today, time.UTC); overlaid.HasPreviousCycle {
		t.Fatal("expected no overlay without an earlier cycle start")
	}
}

// TestBBTChartOverlayWithNoReadingInsideTheAxisDrawsNothing covers a previous
// cycle charted only on days past the current axis: clipping leaves nothing,
// and an empty overlay is no overlay.
func TestBBTChartOverlayWithNoReadingInsideTheAxisDrawsNothing(t *testing.T) {
	chart, logs, cycleStart, today := bbtOverlayFixture(t, 0)
	previousStart := statscycleinsightsCovDay(t, "2025-12-04")
	for offset := 10; offset < 20; offset++ {
		logs = append(logs, models.DailyLog{Date: previousStart.AddDate(0, 0, offset), BBT: new(36.20)})
	}

	if overlaid := chart.withPreviousCycleOverlay(nil, "en", logs, cycleStart, today, time.UTC); overlaid.HasPreviousCycle || overlaid.PreviousCycleValues != nil {
		t.Fatal("expected no overlay when every previous reading falls past the current axis")
	}
}

// TestBBTChartFahrenheitKeepsTheHundredth pins the °F precision: a reading,
// its table text, the overlay and the coverline label keep two decimals (a
// tenth of a °F is coarser than a Fahrenheit thermometer reads), while Celsius
// stays at the tenth.
func TestBBTChartFahrenheitKeepsTheHundredth(t *testing.T) {
	chart, logs, cycleStart, today := bbtOverlayFixture(t, 20)
	chart.Baseline, chart.HasBaseline = 36.45, true
	overlaid := chart.withPreviousCycleOverlay(nil, "en", logs, cycleStart, today, time.UTC)

	fahrenheit := overlaid.inTemperatureUnit("en", TemperatureUnitFahrenheit)
	if got := fahrenheit.ValueDecimals(); got != 2 {
		t.Fatalf("°F value decimals = %d, want 2", got)
	}
	if got := fahrenheit.BaselineText("en"); got != "97.61" {
		t.Fatalf("°F coverline text = %q, want 97.61", got)
	}
	// Previous day 2 is 36.01 °C = 96.818 °F.
	if fahrenheit.PreviousCycleValues[1] == nil || *fahrenheit.PreviousCycleValues[1] != 96.82 || fahrenheit.Points[1].PreviousValueText != "96.82" {
		t.Fatalf("°F overlay day 2 = %v / %q, want 96.82", fahrenheit.PreviousCycleValues[1], fahrenheit.Points[1].PreviousValueText)
	}
	// 36.40 °C = 97.52 °F.
	if got := fahrenheit.Points[0].ValueText; got != "97.52" {
		t.Fatalf("°F reading text = %q, want 97.52", got)
	}

	if got := overlaid.ValueDecimals(); got != 1 {
		t.Fatalf("°C value decimals = %d, want 1", got)
	}
	if got := overlaid.BaselineText("en"); got != "36.5" {
		t.Fatalf("°C coverline text = %q, want 36.5", got)
	}
}
