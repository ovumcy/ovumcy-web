package services

import (
	"sort"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// What the detector says about a completed cycle's temperatures (GH #1394).
const (
	CycleHistoryShiftConfirmed     = "confirmed"
	CycleHistoryShiftNone          = "no_shift"
	CycleHistoryShiftNotAssessable = "not_assessable"
)

// StatsCycleHistoryRow describes one completed cycle from its records. It is
// history only: no window, no projection, and nothing summarised across
// cycles. The BBT fields are set only while the BBT field is visible, the
// measurement notes only while the details setting is on.
type StatsCycleHistoryRow struct {
	Start       time.Time
	CycleLength int
	// ShiftStatus is a statement about the recorded readings, as the cycle
	// stack's no-shift tag is, so it stays under a suppressed prediction.
	ShiftStatus string
	ShiftRule   string
	// FirstHighDay is the cycle day of the shift's first higher reading.
	FirstHighDay int
	// LutealLength counts the days after the estimated ovulation (the day
	// before the first elevated reading), as the luteal inference does. It is
	// inferred history, so it follows the inferred phases' gate
	// (PredictionsSuppressed) and renders with an estimate qualifier.
	LutealLength      int
	ExcludedReadings  int
	NewThermometerDay int
	FarFromUsualCount int
}

// StatsCycleHistory is the cycle history table of the stats page, newest
// cycle first.
type StatsCycleHistory struct {
	Rows        []StatsCycleHistoryRow
	ShowBBT     bool
	ShowDetails bool
	ShowLuteal  bool
}

func buildStatsCycleHistory(user *models.User, stats CycleStats, logs []models.DailyLog, completedCycles []completedCycleSpan, today time.Time, location *time.Location) StatsCycleHistory {
	visibility := TrackingVisibilityForUser(user)
	history := StatsCycleHistory{
		ShowBBT:     visibility.ShowBBTField,
		ShowDetails: visibility.ShowBBTField && visibility.ShowBBTDetails,
		ShowLuteal:  visibility.ShowBBTField && !PredictionsSuppressed(user, stats),
	}
	var sorted []models.DailyLog
	if history.ShowBBT {
		sorted = sortDailyLogs(logs)
	}
	for index := len(completedCycles) - 1; index >= 0; index-- {
		cycle := completedCycles[index]
		if CalendarDaysBetween(cycle.NextStart, today) < 0 {
			continue
		}
		row := StatsCycleHistoryRow{Start: cycle.Start, CycleLength: cycle.CycleLength}
		if history.ShowBBT {
			describeCycleHistoryTemperatures(&row, completedCycleSpanLogs(sorted, cycle), cycle, location, history)
		}
		history.Rows = append(history.Rows, row)
	}
	return history
}

// completedCycleSpanLogs is the part of the date-sorted logs a completed
// cycle's walks can read: its days, with two days' margin either side for a
// stored date's zone offset. Each walk still filters by the cycle's own days.
func completedCycleSpanLogs(sorted []models.DailyLog, cycle completedCycleSpan) []models.DailyLog {
	from := cycle.Start.AddDate(0, 0, -2)
	to := cycle.NextStart.AddDate(0, 0, 2)
	low := sort.Search(len(sorted), func(index int) bool { return !sorted[index].Date.Before(from) })
	high := sort.Search(len(sorted), func(index int) bool { return sorted[index].Date.After(to) })
	return sorted[low:high]
}

func describeCycleHistoryTemperatures(row *StatsCycleHistoryRow, logs []models.DailyLog, cycle completedCycleSpan, location *time.Location, history StatsCycleHistory) {
	lastDay := AddCalendarDays(cycle.NextStart, -1, location)
	points := collectCycleBBTPoints(logs, cycle.Start, cycle.NextStart, location)
	recordedDays, dayValues := bbtSeriesFromPoints(points)
	switch shift, found := detectBBTShift(recordedDays, dayValues); {
	case found:
		row.ShiftStatus = CycleHistoryShiftConfirmed
		row.ShiftRule = shift.Rule
		row.FirstHighDay = shift.FirstHighDay
		if history.ShowLuteal {
			ovulationCycleDay := CalendarDaysBetween(cycle.Start, ovulationDateForFirstHighDay(cycle.Start, shift.FirstHighDay)) + 1
			row.LutealLength = calcLutealPhase(cycle.CycleLength, ovulationCycleDay)
		}
	case bbtSeriesAssessable(len(points), cycle.CycleLength):
		row.ShiftStatus = CycleHistoryShiftNone
	default:
		row.ShiftStatus = CycleHistoryShiftNotAssessable
	}
	row.ExcludedReadings = len(currentCycleBBTExclusions(logs, cycle.Start, lastDay, location))
	if history.ShowDetails {
		describeCycleHistoryMeasurementDetails(row, logs, cycle, lastDay, location)
	}
}

// describeCycleHistoryMeasurementDetails reads the chart's own annotation over
// the completed cycle, so a note here is the note the chart drew for it.
func describeCycleHistoryMeasurementDetails(row *StatsCycleHistoryRow, logs []models.DailyLog, cycle completedCycleSpan, lastDay time.Time, location *time.Location) {
	recordedDays, _ := collectCurrentCycleBBTPoints(logs, cycle.Start, lastDay, location)
	points := make([]StatsBBTChartPointViewData, cycle.CycleLength)
	for _, day := range recordedDays {
		if index := day - 1; index >= 0 && index < len(points) {
			points[index].HasValue = true
		}
	}
	annotateCurrentCycleBBTDetails(points, logs, cycle.Start, lastDay, location)
	for index, point := range points {
		if point.NewThermometer && row.NewThermometerDay == 0 {
			row.NewThermometerDay = index + 1
		}
		if point.FarFromUsual {
			row.FarFromUsualCount++
		}
	}
}

// ShiftLabelKey names the row's temperature-shift cell.
func (row StatsCycleHistoryRow) ShiftLabelKey() string {
	switch row.ShiftStatus {
	case CycleHistoryShiftConfirmed:
		switch row.ShiftRule {
		case BBTShiftRuleFourthReading:
			return "stats.cycle_history_shift_fourth_reading"
		case BBTShiftRuleOneDip:
			return "stats.cycle_history_shift_one_dip"
		}
		return "stats.cycle_history_shift_standard"
	case CycleHistoryShiftNone:
		return "stats.cycle_history_shift_none"
	}
	return "stats.cycle_history_shift_not_assessable"
}
