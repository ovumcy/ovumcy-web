package services

import (
	"testing"
	"time"
)

// The previous cycle needs as many readings as a chart of its own, not one more.
func TestMR4ThePreviousCycleIsDrawnFromTheReadingsAChartNeeds(t *testing.T) {
	chart, logs, cycleStart, today := bbtOverlayFixture(t, minimumBBTChartReadings)
	if overlaid := chart.withPreviousCycleOverlay(nil, "en", logs, cycleStart, today, time.UTC); !overlaid.HasPreviousCycle {
		t.Fatalf("a previous cycle with %d readings is not drawn", minimumBBTChartReadings)
	}
}
