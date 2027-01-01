package services

import (
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// pastCycleOvulation is where a completed cycle's ovulation is drawn.
type pastCycleOvulation struct {
	// Window is the ovulation day with its six-day window. Calculable is false
	// where the cycle locates none; no surface draws an ovulation, a window or a
	// luteal span for it then.
	Window CycleWindowPrediction
	// NoTemperatureShift is the reason a surface may state: the temperatures were
	// recorded densely enough to answer and show no shift. It describes the
	// readings and is never a diagnosis.
	NoTemperatureShift bool
}

// locatePastCycleOvulation decides the ovulation of the completed cycle
// [cycleStart, nextStart) for every surface that draws one:
//
//   - the day the cycle's own temperatures confirmed;
//   - none, where they answered "no shift";
//   - otherwise the estimate, lutealPhase days before the next start, and none
//     where that luteal phase does not fit the cycle: the clamped day is the
//     earliest the arithmetic allows, not an estimate.
//
// readTemperatures is false for an owner who does not track them. Mucus alone
// names no day here, as it names none in the running cycle; it refines
// lutealPhase only.
//
// logs must be sorted by date. Regression:
// TestPastOvulationIsTheDayTheTemperaturesNamedOnEverySurface.
func locatePastCycleOvulation(logs []models.DailyLog, cycleStart time.Time, nextStart time.Time, lutealPhase int, readTemperatures bool, location *time.Location) pastCycleOvulation {
	cycleLength := CalendarDaysBetween(cycleStart, nextStart)
	if readTemperatures {
		cycleLogs := completedCycleSpanLogs(logs, completedCycleSpan{Start: cycleStart, NextStart: nextStart})
		points := collectCycleBBTPoints(cycleLogs, cycleStart, nextStart, location)
		if day, confirmed := ovulationDateFromBBTPoints(points, cycleStart); confirmed {
			return pastCycleOvulation{Window: cycleWindowEndingAt(cycleStart, day)}
		}
		if bbtSeriesAssessable(len(points), cycleLength) {
			return pastCycleOvulation{NoTemperatureShift: true}
		}
	}

	window := PredictCycleWindow(cycleStart, cycleLength, lutealPhase)
	if !window.OvulationExact {
		return pastCycleOvulation{}
	}
	return pastCycleOvulation{Window: window}
}
