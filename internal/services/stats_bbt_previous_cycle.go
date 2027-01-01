package services

import (
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// withPreviousCycleOverlay lays the previous completed cycle's recorded
// readings over the current chart, by cycle day. The overlay is clipped to the
// days the current chart already spans, so it never reaches a day this cycle
// has not lived yet: past readings drawn ahead of today would read as a
// forecast for this cycle. It carries readings only — no coverline, no marker,
// no shift verdict — and the previous cycle must hold as many readings as a
// chart of its own needs (minimumBBTChartReadings). A reading the shift check
// left out carries its reason, as one of the current cycle does.
func (chart StatsBBTChartViewData) withPreviousCycleOverlay(user *models.User, language string, logs []models.DailyLog, cycleStart time.Time, today time.Time, location *time.Location) StatsBBTChartViewData {
	if len(chart.Labels) == 0 || cycleStart.IsZero() {
		return chart
	}
	previousStart, ok := previousCycleStart(user, logs, cycleStart, today, location)
	if !ok {
		return chart
	}

	previousEnd := AddCalendarDays(cycleStart, -1, location)
	recordedDays, dayValues := collectCurrentCycleBBTPoints(logs, previousStart, previousEnd, location)
	if len(recordedDays) < minimumBBTChartReadings {
		return chart
	}

	values := make([]*float64, len(chart.Labels))
	inAxis := false
	for index := range values {
		if value, exists := dayValues[index+1]; exists {
			reading := value
			values[index] = &reading
			inAxis = true
		}
	}
	if !inAxis {
		return chart
	}

	points := make([]StatsBBTChartPointViewData, len(chart.Points))
	copy(points, chart.Points)
	exclusions := currentCycleBBTExclusions(logs, previousStart, previousEnd, location)
	for index := range points {
		if index >= len(values) || values[index] == nil {
			continue
		}
		points[index].PreviousValueText = formatBBTChartPointValue(language, *values[index])
		if reason, excluded := exclusions[index+1]; excluded {
			points[index].PreviousExclusionLabelKey = bbtExclusionLabelKey(reason)
			chart.HasPreviousExcluded = true
		}
	}
	chart.Points = points
	chart.PreviousCycleValues = values
	chart.HasPreviousCycle = true
	return chart
}

// previousCycleStart is the latest cycle boundary strictly before the current
// cycle's start, on the owner's calendar.
func previousCycleStart(user *models.User, logs []models.DailyLog, cycleStart time.Time, today time.Time, location *time.Location) (time.Time, bool) {
	var previous time.Time
	found := false
	for _, start := range CycleBoundaries(logs, statsBoundaryContextFor(user, today)) {
		day := CalendarDay(start, location)
		if day.Before(cycleStart) {
			previous, found = day, true
		}
	}
	return previous, found
}
