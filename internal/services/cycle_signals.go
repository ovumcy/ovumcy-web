package services

import (
	"math"
	"sort"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

type cycleBBTPoint struct {
	Date     time.Time
	CycleDay int
	Value    float64
}

// "3-over-6" coverline rule (#249): the sliding coverline is the maximum of the
// bbtCoverlineWindow immediately preceding undisturbed recorded temperatures;
// a shift is bbtElevatedStreakDays calendar-consecutive days strictly above the
// coverline, with the third day at least bbtThirdDayMarginCelsius above it, or
// one of the two four-day exceptions (detectBBTShift).
// Ovulation is estimated as the calendar day before the first elevated day.
const (
	bbtCoverlineWindow       = 6
	bbtElevatedStreakDays    = 3
	bbtThirdDayMarginCelsius = 0.2
)

// The detection range (WEB-578): a stored reading outside it stays on the
// chart, in the table and in the export, but never enters the detection series.
// It is narrower than the input range (MinDayBBTCelsius..MaxDayBBTCelsius),
// which only rejects typing errors: a reading below 35.0 °C is a measurement
// problem rather than a basal value, and one above 37.8 °C is a fever-range
// value that would inflate the coverline or fake an elevated day.
const (
	MinDetectionBBTCelsius = 35.0
	MaxDetectionBBTCelsius = 37.8
)

// Why a stored reading is left out of the detection series; empty when it is
// not. The chart brackets an excluded reading and names the reason.
const (
	BBTExclusionNone       = ""
	BBTExclusionOutOfRange = "out_of_range"
	BBTExclusionManual     = "manual"
	BBTExclusionDisturbed  = "disturbed"
)

// bbtDetectionExclusion is the one decision of which readings the detector
// skips: collectCycleBBTPoints drops them and the stats chart brackets them,
// so the bracket can never disagree with what the detector read. Range first:
// an out-of-range reading on a tagged day is out of range whatever the tag.
// The owner's own exclusion (DailyLog.BBTExcluded) comes next and outranks a
// factor tag, since it is the more direct statement about that reading.
func bbtDetectionExclusion(logEntry models.DailyLog) string {
	if logEntry.BBT == nil {
		return BBTExclusionNone
	}
	units := bbtStoredUnits(*logEntry.BBT)
	if units < bbtStoredUnits(MinDetectionBBTCelsius) || units > bbtStoredUnits(MaxDetectionBBTCelsius) {
		return BBTExclusionOutOfRange
	}
	if logEntry.BBTExcluded {
		return BBTExclusionManual
	}
	if isBBTDisturbedLog(logEntry) {
		return BBTExclusionDisturbed
	}
	return BBTExclusionNone
}

// maxPlausibleLutealPhaseDays is the ceiling of the window the observed-luteal
// inference filters its per-cycle samples through; the floor is
// minLutealPhaseDays. Both ends are an engineering heuristic (an outlier filter), not a
// clinical boundary: a sample outside them is one this inference declines to
// average, which is not evidence that the reading was wrong. Lengths at or
// below the floor occur in ordinary cycles, so dropping a short sample says
// nothing about the owner. The window belongs to this file rather than to the
// luteal-phase const family in cycles.go because it is owned by the inference,
// not by the cycle model; the prediction-time bound is a different quantity —
// maxSupportedLutealPhase (cycles.go), computed from the cycle length. Moving
// either end is a medical-wording change as much as a numeric one: see
// docs/cycle-prediction.md, "How cycle length and luteal phase are chosen".
//
// Both ends bound the parameter in CalcOvulationDay's reading of it: the count
// of days that FOLLOW ovulation. They are NOT bounds on the calendar span from
// the ovulation date to the next period start, which is one day longer — a
// sample at this floor is an ovulation on cycle day cycleLength-10, not one
// ten calendar days before the next period.
const maxPlausibleLutealPhaseDays = 20

func InferUserLutealPhase(logs []models.DailyLog, location *time.Location, ctx BoundaryContext) (int, bool) {
	if location == nil {
		location = time.UTC
	}

	starts := CycleBoundaries(logs, ctx)
	if len(starts) < 3 {
		return defaultLutealPhaseDays, false
	}

	// Every day save runs this under the write lock, so each cycle reads its own
	// days only: whole-history reads per cycle hold up every account's saves.
	sorted := sortDailyLogs(logs)
	lutealLengths := make([]int, 0, len(starts)-1)
	for index := 0; index+1 < len(starts); index++ {
		start := CalendarDay(starts[index], location)
		nextStart := CalendarDay(starts[index+1], location)
		cycleLogs := completedCycleSpanLogs(sorted, completedCycleSpan{Start: start, NextStart: nextStart})
		ovulationDate := inferObservedOvulationDate(cycleLogs, start, nextStart, location)
		if ovulationDate.IsZero() {
			continue
		}

		// Derive the parameter through the inverse of the prediction's own
		// arithmetic rather than measuring the calendar span to nextStart. That
		// span counts the ovulation day itself, so it runs one day longer than
		// the luteal phase CalcOvulationDay consumes, and feeding it back in
		// predicted the day BEFORE the observed ovulation on an identical next
		// cycle — the personalized path shifted ovulation and both fertile-window
		// edges one day early on every surface that renders them.
		cycleLength := CalendarDaysBetween(start, nextStart)
		ovulationCycleDay := CalendarDaysBetween(start, ovulationDate) + 1
		lutealLength := calcLutealPhase(cycleLength, ovulationCycleDay)
		if lutealLength < minLutealPhaseDays || lutealLength > maxPlausibleLutealPhaseDays {
			continue
		}
		lutealLengths = append(lutealLengths, lutealLength)
	}

	if len(lutealLengths) < 2 {
		return defaultLutealPhaseDays, false
	}
	return int(math.Round(averageInts(lutealLengths))), true
}

// deriveUserLutealPhase is the single rule the derived users.luteal_phase cache
// is written by: the personalized inference when the owner's logs support one,
// and defaultLutealPhaseDays when they do not.
//
// All three writers of that column go through it — a day save
// (DayService.refreshDerivedCycleSettings), a bulk restore
// (ImportService.refreshDerivedCycleSettings) and the one-shot boot recompute
// (LutealPhaseRecomputer) — so no two of them can disagree about what the column
// should hold for the same logs. That disagreement is not hypothetical: the boot
// recompute exists because the stored values and the inference that produced
// them had drifted a day apart.
//
// Unexported on purpose. All three writers live in this package, and the column
// has no other legitimate writer: an exported derivation would let a surface
// outside the package compute the value and store it without going through one
// of them, which is the drift this function exists to close. Callers that need
// the value for DISPLAY read it through ApplyUserCycleBaseline, which re-infers
// over the log window it was handed.
//
// The today bound lives HERE, not in each writer's fetch. The column summarizes
// OBSERVED cycles, and manualCycleStartFutureDays lets an owner record a cycle
// start up to two days ahead; CycleBoundaries takes such a start as the
// boundary of the last observed cycle, so an unbounded read derives the column
// from a day that has not happened yet. Bounding one writer would be worse than
// bounding none: the boot recompute would correct the column and the next day
// save would put the future-dated value straight back, which is precisely the
// disagreement the paragraph above promises cannot happen. `now` and the
// boundary context (the owner's stored onboarding start) are required parameters
// for the same reason — a writer cannot omit either by forgetting it. Same shape as the pregnancy pause: the bound belongs to the derivation,
// never to the caller's fetch.
func deriveUserLutealPhase(logs []models.DailyLog, now time.Time, location *time.Location, ctx BoundaryContext) int {
	today := DateAtLocation(now, location)
	observed := filterLogsNotAfter(logs, today)
	ctx.Today = today
	if lutealPhase, refined := InferUserLutealPhase(observed, location, ctx); refined {
		return lutealPhase
	}
	return defaultLutealPhaseDays
}

// currentCycleDetectionBound is the exclusive upper bound of the current
// cycle's detection series, shared by the resolver and the stats chart: the
// series runs through the owner's today, never to the model's projected
// NextPeriodStart, so a shift after the projection is still this cycle's.
func currentCycleDetectionBound(today time.Time, location *time.Location) time.Time {
	return AddCalendarDays(today, 1, location)
}

// ConfirmedCurrentCycleOvulation reports the day the shared "3-over-6" thermal
// detector CONFIRMS for the owner's CURRENT cycle, and whether it found one.
//
// A detected shift names an ovulation that has already happened; it never
// predicts one. Every surface that may show a confirmed ovulation resolves it
// here — the calendar's solid marker and the dashboard's ovulation line — so the
// two cannot name different days for one shift. That divergence is not
// hypothetical: the grid and the stats chart named two days for one shift until
// the marker was moved onto the detector's own date, and the dashboard line was
// left behind on the model's date by that same change.
//
// The series ends at currentCycleDetectionBound(today, location), and that one
// bound is also what keeps a reading recorded against a future date from
// confirming an ovulation that has not happened. today is the owner's calendar
// day as every caller resolves it (DateAtLocation); the caller supplies it so
// that a surface which has already resolved it does not resolve a second,
// possibly different one.
func ConfirmedCurrentCycleOvulation(user *models.User, logs []models.DailyLog, stats CycleStats, today time.Time, location *time.Location) (time.Time, bool) {
	shift, ok := ConfirmedCurrentCycleShift(user, logs, stats, today, location)
	return shift.OvulationDate, ok
}

// ConfirmedCurrentCycleShift is ConfirmedCurrentCycleOvulation with the shift
// behind the day; both answer under the one gate below, so a surface describing
// the shift cannot show it where the confirmed day is withheld.
func ConfirmedCurrentCycleShift(user *models.User, logs []models.DailyLog, stats CycleStats, today time.Time, location *time.Location) (ConfirmedTemperatureShift, bool) {
	// The two PROJECTED dates used to stand in this gate beside the recorded
	// anchor: a projection the model withheld (no ovulation date, no next period
	// start) withheld the confirmation too — "until the window itself follows
	// the confirmed day rather than the projection". It does now
	// (ResolveConfirmedCycleStats), and a window derived from a recorded shift
	// needs no projection to exist, so an account whose median cycle leaves the
	// model no room to place an ovulation still gets the day its own
	// temperatures name instead of a silence its data does not support.
	//
	// LastPeriodStart stays: it is a RECORDED cycle start and the detection
	// series' own lower bound below, not a projection.
	if user == nil || !user.TrackBBT || stats.LastPeriodStart.IsZero() {
		return ConfirmedTemperatureShift{}, false
	}

	// The gate lives HERE rather than at each surface, so the calendar, the
	// dashboard and the JSON API cannot gate the same signal differently. It is
	// ConfirmedOvulationWithheld — unpredictable · pregnancy-paused · the
	// first-cycle floor — read once instead of restated: a surface may not
	// recombine the suppression signals itself. The overdue signal is NOT part
	// of it: that gate withholds what was rolled forward from a cycle length,
	// and this day was read off recorded temperatures instead. Every surface
	// still withholds the window and the fertility status derived from it.
	if ConfirmedOvulationWithheld(user, stats) {
		return ConfirmedTemperatureShift{}, false
	}

	cycleStart := CalendarDay(stats.LastPeriodStart, location)
	if CalendarDaysBetween(cycleStart, today) < 0 {
		return ConfirmedTemperatureShift{}, false
	}

	points := collectCycleBBTPoints(logs, cycleStart, currentCycleDetectionBound(today, location), location)
	recordedDays, dayValues := bbtSeriesFromPoints(points)
	shift, found := detectBBTShift(recordedDays, dayValues)
	if !found {
		return ConfirmedTemperatureShift{}, false
	}
	coverlineUnits := bbtStoredUnits(shift.Coverline)
	readingsAbove := 0
	for _, point := range points {
		if point.CycleDay >= shift.FirstHighDay && bbtStoredUnits(point.Value) > coverlineUnits {
			readingsAbove++
		}
	}
	return ConfirmedTemperatureShift{
		OvulationDate:          ovulationDateForFirstHighDay(cycleStart, shift.FirstHighDay),
		FirstHighDate:          cycleDayDate(cycleStart, shift.FirstHighDay),
		Rule:                   shift.Rule,
		ReadingsAboveCoverline: readingsAbove,
	}, true
}

// ConfirmedTemperatureShift is the current cycle's confirmed thermal shift:
// the ovulation day ConfirmedCurrentCycleOvulation names, the first elevated
// day, the rule that confirmed it, and how many detection readings from the
// first elevated day on stayed strictly above the coverline. It describes
// recorded readings after the fact and carries no fertility claim.
type ConfirmedTemperatureShift struct {
	OvulationDate          time.Time
	FirstHighDate          time.Time
	Rule                   string
	ReadingsAboveCoverline int
}

// ConfirmedOvulationSupersedes reports whether a PROJECTED ovulation day is one
// the owner's temperatures have already answered.
//
// The on-screen surfaces replace such a day with the one inferred from the
// temperature shift, and so does the .ics feed, which publishes the confirmed
// day as an event of its own. The webhook reminder cannot: it exists to
// announce a day that is still ahead, and a shift confirms a day that is
// behind. Announcing the projection anyway is how both egress surfaces came to
// name a different day than the dashboard and the grid for one shift, on the
// day the difference is largest: the projected day itself.
//
// The NextPeriodStart bound sorts the projection a caller passes by date: one
// before it is the model's ovulation for the CURRENT cycle (luteal days ahead
// of its own next start), one on or after it belongs to the NEXT cycle, about
// which this confirmation says nothing — suppressing that later projection
// would withhold a reminder the account is owed. Which of the two an egress
// caller holds once today has passed NextPeriodStart is its anchor's doing
// (ProjectCycleStart rolls it forward), not this predicate's. Callers pass each
// projected day they are about to announce rather than deciding per surface: a
// rule restated twice is a rule that can disagree with itself.
func ConfirmedOvulationSupersedes(user *models.User, logs []models.DailyLog, stats CycleStats, projected time.Time, today time.Time, location *time.Location) bool {
	if projected.IsZero() {
		return false
	}
	// The window bound answers first because it is the cheap half. The feed asks
	// this once per projected cycle, and only the current one can ever be the
	// subject; running the detector first re-read and re-sorted the owner's
	// whole history for every later cycle, to reach an answer this line then
	// discarded.
	if CalendarDaysBetween(projected, CalendarDay(stats.NextPeriodStart, location)) <= 0 {
		return false
	}
	_, confirmed := ConfirmedCurrentCycleOvulation(user, logs, stats, today, location)
	return confirmed
}

// A completed cycle's detection series is assessable — dense enough that "the
// detector found no shift" is an answer about the cycle rather than about gaps
// in the record — when it holds at least bbtAssessableMinReadings readings AND
// readings on at least two thirds of the cycle's days. Both are an engineering
// heuristic, not a clinical criterion: the minimum is the detector's own
// 6-reading coverline window plus a 3-day streak, and the density floor keeps a
// sparse record from reading as a cycle without a rise.
const bbtAssessableMinReadings = bbtCoverlineWindow + bbtElevatedStreakDays

func bbtSeriesAssessable(readings int, cycleLength int) bool {
	return readings >= bbtAssessableMinReadings && readings*3 >= cycleLength*2
}

// CompletedCycleWithoutTemperatureShift reports whether a completed cycle
// [cycleStart, nextStart) has an assessable detection series in which the shared
// detector confirms no shift. It is a statement about the recorded
// temperatures, never a diagnosis: such a cycle contributes no luteal sample
// and its inferred ovulation marks come off the stats stack.
func CompletedCycleWithoutTemperatureShift(logs []models.DailyLog, cycleStart time.Time, nextStart time.Time, location *time.Location) bool {
	points := collectCycleBBTPoints(logs, cycleStart, nextStart, location)
	if !bbtSeriesAssessable(len(points), CalendarDaysBetween(cycleStart, nextStart)) {
		return false
	}
	_, found := ovulationDateFromBBTPoints(points, cycleStart)
	return !found
}

// inferObservedOvulationDate is a completed cycle's observed ovulation: the
// detector's day, else the peak-type mucus day — unless the temperatures were
// recorded densely enough to answer and answered "no shift". The mucus
// fallback then stays silent: it would name an ovulation the cycle's own
// thermal record does not show.
func inferObservedOvulationDate(logs []models.DailyLog, cycleStart time.Time, nextStart time.Time, location *time.Location) time.Time {
	points := collectCycleBBTPoints(logs, cycleStart, nextStart, location)
	if bbtDate, found := ovulationDateFromBBTPoints(points, cycleStart); found {
		return bbtDate
	}
	if bbtSeriesAssessable(len(points), CalendarDaysBetween(cycleStart, nextStart)) {
		return time.Time{}
	}
	return inferPeakMucusOvulationDate(logs, cycleStart, nextStart, location)
}

// inferBBTOvulationDate reads the detection series over [cycleStart, seriesEnd)
// — seriesEnd exclusive, and the caller's to choose: the next observed start for
// a completed cycle, currentCycleDetectionBound for the current one.
func inferBBTOvulationDate(logs []models.DailyLog, cycleStart time.Time, seriesEnd time.Time, location *time.Location) time.Time {
	date, _ := ovulationDateFromBBTPoints(collectCycleBBTPoints(logs, cycleStart, seriesEnd, location), cycleStart)
	return date
}

func ovulationDateFromBBTPoints(points []cycleBBTPoint, cycleStart time.Time) (time.Time, bool) {
	recordedDays, dayValues := bbtSeriesFromPoints(points)
	firstHighDay, _, ok := detectBBTShiftFirstHighDay(recordedDays, dayValues)
	if !ok {
		return time.Time{}, false
	}
	return ovulationDateForFirstHighDay(cycleStart, firstHighDay), true
}

func ovulationDateForFirstHighDay(cycleStart time.Time, firstHighDay int) time.Time {
	// Ovulation precedes the sustained thermal shift: basal temperature rises the
	// day after ovulation, so the estimate is the day before the first elevated
	// day, clamped at the cycle start; the series' upper edge is the caller's
	// bound — the next observed start for a completed cycle,
	// currentCycleDetectionBound for the current one.
	ovulationCycleDay := firstHighDay - 1
	// codecov:ignore:start -- defensive floor: firstHighDay is at least the 7th
	// recorded cycle day (the detector requires a full 6-value coverline window
	// before it), so ovulationCycleDay is always >= 6 and this clamp never fires
	// in practice.
	if ovulationCycleDay < 1 {
		ovulationCycleDay = firstHighDay
	}
	// codecov:ignore:end

	// The day step runs over UTC-anchored days rather than from the request-zone
	// anchor cycleStart carries: where a DST jump lands on midnight
	// (America/Santiago 2026-09-06, America/Havana 2026-03-08) local midnight
	// does not exist on that date, and AddDate resolves the missing wall clock
	// BACKWARD into the previous calendar day. Stepped from the zone anchor the
	// estimate names the day BEFORE the one the detector found — and that day is
	// no longer only a luteal sample: it is also the calendar grid's solid
	// ovulation marker. calendarGridBounds leaves the zone for the same reason.
	// Every consumer reads this value as a calendar day only
	// (CalendarDaysBetween in the luteal inference, CalendarDayKey on the grid),
	// so re-anchoring it moves no date on any surface.
	return cycleDayDate(cycleStart, ovulationCycleDay)
}

// cycleDayDate is cycle day n as a UTC-anchored calendar day, for the reason
// ovulationDateForFirstHighDay gives.
func cycleDayDate(cycleStart time.Time, cycleDay int) time.Time {
	return dateOnly(cycleStart).AddDate(0, 0, cycleDay-1)
}

// detectBBTShiftFirstHighDay is the one shared "3-over-6" detector: luteal
// inference, the calendar tentative-ovulation signal, and the stats chart
// marker/coverline must all route through it so they never disagree.
//
// The sliding coverline for a candidate first elevated day is the MAX of the 6
// immediately preceding recorded temperatures (max, not mean, so ordinary
// follicular noise cannot slip past). A shift is three consecutive calendar
// days (cycle days n, n+1, n+2), all recorded, the first two strictly above
// the coverline and the third at least bbtThirdDayMarginCelsius above it — or
// one of the exceptions detectBBTShift documents.
// recordedDays must be sorted ascending; dayValues maps each recorded cycle
// day to its temperature, and every value must have passed IsValidDayBBT
// (bbtStoredUnits converts to int64 without a range check of its own).
// Returns the first elevated cycle day and the coverline in effect.
func detectBBTShiftFirstHighDay(recordedDays []int, dayValues map[int]float64) (int, float64, bool) {
	shift, ok := detectBBTShift(recordedDays, dayValues)
	return shift.FirstHighDay, shift.Coverline, ok
}

// Which rule confirmed a shift (WEB-578). The two exceptions are the published
// symptothermal ones and never combine: each needs a fourth calendar-consecutive
// recorded day after the first elevated one, so a shift they confirm is
// confirmed a day later than a standard one would be.
const (
	// BBTShiftRuleStandard: days 1–3 above the coverline, day 3 at least
	// bbtThirdDayMarginCelsius above it.
	BBTShiftRuleStandard = "standard"
	// BBTShiftRuleFourthReading: days 1–3 above, day 3 short of the margin, and
	// day 4 above the coverline too.
	BBTShiftRuleFourthReading = "fourth_reading"
	// BBTShiftRuleOneDip: day 1 above; exactly one of days 2–3 at or below the
	// coverline and not counted; the other above; day 4 at least the margin
	// above it.
	BBTShiftRuleOneDip = "one_dip"
)

const bbtExceptionStreakDays = bbtElevatedStreakDays + 1

type bbtShift struct {
	FirstHighDay int
	Coverline    float64
	Rule         string
}

// detectBBTShift is detectBBTShiftFirstHighDay with the rule that confirmed
// the shift. Candidates are tried in cycle-day order and the first that any
// rule confirms wins, standard rule first at the same candidate; an earlier
// candidate an exception confirms therefore moves the shift earlier.
func detectBBTShift(recordedDays []int, dayValues map[int]float64) (bbtShift, bool) {
	// The threshold checks run in stored units (bbtStoredUnits), where adding
	// the margin is exact.
	marginUnits := bbtStoredUnits(bbtThirdDayMarginCelsius)
	for index := bbtCoverlineWindow; index+bbtElevatedStreakDays-1 < len(recordedDays); index++ {
		run := 1
		for run < bbtExceptionStreakDays && index+run < len(recordedDays) && recordedDays[index+run] == recordedDays[index]+run {
			run++
		}
		if run < bbtElevatedStreakDays {
			continue
		}

		coverline := dayValues[recordedDays[index-bbtCoverlineWindow]]
		for windowIndex := index - bbtCoverlineWindow + 1; windowIndex < index; windowIndex++ {
			if value := dayValues[recordedDays[windowIndex]]; value > coverline {
				coverline = value
			}
		}
		coverlineUnits := bbtStoredUnits(coverline)
		above := func(offset int) bool {
			return bbtStoredUnits(dayValues[recordedDays[index+offset]]) > coverlineUnits
		}
		clears := func(offset int) bool {
			return bbtStoredUnits(dayValues[recordedDays[index+offset]]) >= coverlineUnits+marginUnits
		}

		if !above(0) {
			continue
		}
		rule := ""
		switch {
		case above(1) && clears(2):
			rule = BBTShiftRuleStandard
		case run < bbtExceptionStreakDays:
		case above(1) && above(2) && above(3):
			rule = BBTShiftRuleFourthReading
		case above(1) != above(2) && clears(3):
			rule = BBTShiftRuleOneDip
		}
		if rule != "" {
			return bbtShift{FirstHighDay: recordedDays[index], Coverline: coverline, Rule: rule}, true
		}
	}
	return bbtShift{}, false
}

// bbtSeriesFromPoints converts ordered points into the recordedDays/dayValues
// pair the shared detector consumes.
func bbtSeriesFromPoints(points []cycleBBTPoint) ([]int, map[int]float64) {
	recordedDays := make([]int, len(points))
	dayValues := make(map[int]float64, len(points))
	for index, point := range points {
		recordedDays[index] = point.CycleDay
		dayValues[point.CycleDay] = point.Value
	}
	return recordedDays, dayValues
}

// collectCycleBBTPoints builds the detection series: one undisturbed reading
// per calendar day (the latest same-day reading wins, matching the chart
// series). Readings bbtDetectionExclusion names — outside the detection range,
// excluded by the owner, or on a day tagged illness, sleep_disruption or
// alcohol — are excluded entirely: a
// fever must neither inflate the coverline nor confirm an elevated streak.
// seriesEnd is exclusive and belongs to the caller: the next observed start for
// a completed cycle, currentCycleDetectionBound for the current one.
func collectCycleBBTPoints(logs []models.DailyLog, cycleStart time.Time, seriesEnd time.Time, location *time.Location) []cycleBBTPoint {
	pointByDay := make(map[int]cycleBBTPoint)
	for _, logEntry := range sortDailyLogs(logs) {
		if logEntry.BBT == nil || !IsValidDayBBT(logEntry.BBT) || bbtDetectionExclusion(logEntry) != BBTExclusionNone {
			continue
		}

		day := CalendarDay(logEntry.Date, location)
		if day.Before(cycleStart) || !day.Before(seriesEnd) {
			continue
		}

		cycleDay := CalendarDaysBetween(cycleStart, day) + 1
		pointByDay[cycleDay] = cycleBBTPoint{
			Date:     day,
			CycleDay: cycleDay,
			Value:    *logEntry.BBT,
		}
	}

	points := make([]cycleBBTPoint, 0, len(pointByDay))
	for _, point := range pointByDay {
		points = append(points, point)
	}
	sort.Slice(points, func(i, j int) bool {
		return points[i].CycleDay < points[j].CycleDay
	})
	return points
}

// isBBTDisturbedLog reports whether the day carries a factor that distorts
// basal temperature independently of ovulation (#249 disturbance rejection;
// alcohol added by WEB-578).
func isBBTDisturbedLog(logEntry models.DailyLog) bool {
	for _, factorKey := range logEntry.CycleFactorKeys {
		switch factorKey {
		case models.CycleFactorIllness, models.CycleFactorSleepDisruption, models.CycleFactorAlcohol:
			return true
		}
	}
	return false
}

func inferPeakMucusOvulationDate(logs []models.DailyLog, cycleStart time.Time, nextStart time.Time, location *time.Location) time.Time {
	lastPeakMucus := time.Time{}
	for _, logEntry := range sortDailyLogs(logs) {
		day := CalendarDay(logEntry.Date, location)
		if day.Before(cycleStart) || !day.Before(nextStart) {
			continue
		}
		if !DayHasPeakMucus(logEntry) {
			continue
		}
		lastPeakMucus = day
	}
	if lastPeakMucus.IsZero() {
		return lastPeakMucus
	}

	// Peak-day rule: the last day of peak-type mucus — a wet or slippery
	// sensation or clear, stretchy mucus, the more fertile of the two
	// observations (IsPeakMucus) — is the peak fertility signal, and ovulation
	// most commonly follows it by about a day.
	// Estimate ovulation as the day after the peak, clamped to stay before the
	// next cycle start (a peak on the final cycle day keeps the peak day itself).
	//
	// Step and clamp both leave the request zone, for the reason spelled out in
	// inferBBTOvulationDate: stepping from the zone anchor lands on the previous
	// calendar day whenever the peak's successor is a day whose local midnight a
	// DST jump skips. Once the step is UTC-anchored the clamp has to leave the
	// zone too — compared as instants, a UTC-anchored day reads as EARLIER than
	// the same day anchored in a UTC-minus zone, so the clamp would let the
	// estimate land on the next cycle start itself.
	peakDay := dateOnly(lastPeakMucus)
	estimated := peakDay.AddDate(0, 0, 1)
	if CalendarDaysBetween(estimated, nextStart) <= 0 {
		return peakDay
	}
	return estimated
}
