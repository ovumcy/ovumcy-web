package services

import (
	"sort"
	"strconv"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const minimumBBTChartReadings = 5

type StatsBBTChartViewData struct {
	Labels         []string
	Values         []*float64
	Baseline       float64
	HasBaseline    bool
	Kind           string
	MarkerIndex    int
	MarkerLabelKey string
	HasMarker      bool
	Points         []StatsBBTChartPointViewData
	// MarkerDate is the calendar date of the marker, so the text that names the
	// probable ovulation can say which day it is.
	MarkerDate string
	// ReadingCount and ReadingsRequired are set while the cycle has fewer
	// readings than the chart needs, so the page can say how far along it is
	// instead of dropping the panel without a word.
	ReadingCount     int
	ReadingsRequired int
	// HasExcluded is set when at least one charted reading is bracketed: the
	// detector left it out (bbtDetectionExclusion), so the page explains why.
	HasExcluded bool
	// ShiftRule names the detector rule that confirmed the drawn shift
	// (BBTShiftRule*); empty whenever HasBaseline is false.
	ShiftRule string
	// ShiftNotAssessed is set while ConfirmedOvulationWithheld holds: the shift
	// is not evaluated then, so the text may claim neither a shift nor its
	// absence (WEB-375).
	ShiftNotAssessed bool
	// TemperatureUnit is the unit every number above is expressed in. The zero
	// value is storage's Celsius; inTemperatureUnit is the only way to another.
	TemperatureUnit string
	// PreviousCycleValues is the previous completed cycle's readings, aligned
	// to Labels by cycle day (withPreviousCycleOverlay); set only with
	// HasPreviousCycle. HasPreviousExcluded is HasExcluded for those readings.
	PreviousCycleValues []*float64
	HasPreviousCycle    bool
	HasPreviousExcluded bool
}

// BaselineText prints the coverline at the precision of every other reading.
func (chart StatsBBTChartViewData) BaselineText(language string) string {
	return formatBBTChartValueIn(language, chart.Baseline, chart.TemperatureUnit)
}

// ValueDecimals is the precision formatBBTChartValueIn prints in the chart's
// unit, handed to the chart script for the coverline label it draws itself.
func (chart StatsBBTChartViewData) ValueDecimals() int {
	if NormalizeTemperatureUnit(chart.TemperatureUnit) == TemperatureUnitFahrenheit {
		return 2
	}
	return numberDecimals
}

// UnitLabelKey names the catalogue entry for the unit the chart's numbers are
// in, so the axis suffix, the table and the text summary print the unit the
// values were converted to rather than a fixed one.
func (chart StatsBBTChartViewData) UnitLabelKey() string {
	if NormalizeTemperatureUnit(chart.TemperatureUnit) == TemperatureUnitFahrenheit {
		return "stats.bbt_unit_fahrenheit"
	}
	return "stats.bbt_unit"
}

// inTemperatureUnit re-expresses a chart built from stored Celsius readings in
// the owner's display unit. It runs after detection, which compares stored
// units, so the shift, the coverline day and the marker cannot move with the
// unit; only the numbers shown change. A reading converts exactly as the day
// editor shows it (FormatDayBBTForInput) and its text is re-derived from the
// converted value, so value, text, coverline and unit label stay one unit.
// Stored data is never touched.
func (chart StatsBBTChartViewData) inTemperatureUnit(language string, unit string) StatsBBTChartViewData {
	if NormalizeTemperatureUnit(unit) != TemperatureUnitFahrenheit {
		return chart
	}

	values := fahrenheitSeries(chart.Values)
	previous := fahrenheitSeries(chart.PreviousCycleValues)
	points := make([]StatsBBTChartPointViewData, len(chart.Points))
	copy(points, chart.Points)
	for index := range points {
		if points[index].HasValue && index < len(values) && values[index] != nil {
			points[index].ValueText = formatBBTChartValueIn(language, *values[index], TemperatureUnitFahrenheit)
		}
		if index < len(previous) && previous[index] != nil {
			points[index].PreviousValueText = formatBBTChartValueIn(language, *previous[index], TemperatureUnitFahrenheit)
		}
	}

	chart.Values = values
	if chart.HasPreviousCycle {
		chart.PreviousCycleValues = previous
	}
	chart.Points = points
	if chart.HasBaseline {
		chart.Baseline = roundTemperatureValue(celsiusToFahrenheit(chart.Baseline))
	}
	chart.TemperatureUnit = TemperatureUnitFahrenheit
	return chart
}

func fahrenheitSeries(celsius []*float64) []*float64 {
	if celsius == nil {
		return nil
	}
	converted := make([]*float64, len(celsius))
	for index, value := range celsius {
		if value != nil {
			fahrenheit := roundTemperatureValue(celsiusToFahrenheit(*value))
			converted[index] = &fahrenheit
		}
	}
	return converted
}

// StatsBBTChartPointViewData is one plotted day, spelled out for the surfaces
// that cannot read a canvas: the hover tooltip and the table twin under the
// chart. It restates the series the chart already draws — the same labels and
// the same values, in the same order — and adds only the calendar date the
// cycle day falls on, which the chart's x axis has no room for.
type StatsBBTChartPointViewData struct {
	Day       int
	DayLabel  string
	Date      string
	ValueText string
	HasValue  bool
	IsMarker  bool
	// ExclusionLabelKey names why the detector skipped this reading
	// (bbtDetectionExclusion); empty for a reading it read.
	ExclusionLabelKey string
	// PreviousValueText is the previous cycle's reading on the same cycle day,
	// empty when it has none or the chart carries no overlay, and
	// PreviousExclusionLabelKey is ExclusionLabelKey for that reading.
	PreviousValueText         string
	PreviousExclusionLabelKey string
	// The measurement details (annotateCurrentCycleBBTDetails), set only while
	// the owner records them. FarFromUsual is a note for the owner, never an
	// input to detection: TimeText is when this reading was taken and
	// UsualTimeText the median time of the cycle's other readings.
	FarFromUsual   bool
	TimeText       string
	UsualTimeText  string
	NewThermometer bool
}

// IsExcluded reports whether the chart brackets this reading.
func (point StatsBBTChartPointViewData) IsExcluded() bool {
	return point.ExclusionLabelKey != ""
}

type StatsSymptomPatternViewData struct {
	Name     string
	Icon     string
	Count    int
	DayStart int
	DayEnd   int
}

type completedCycleSpan struct {
	Start        time.Time
	NextStart    time.Time
	CycleLength  int
	PeriodLength int
}

func buildCompletedCycleSpans(logs []models.DailyLog, location *time.Location, ctx BoundaryContext) []completedCycleSpan {
	starts := CycleBoundaries(logs, ctx)
	if len(starts) < 2 {
		return nil
	}

	sorted := sortDailyLogs(logs)
	cycles := buildCycles(starts, sorted)
	spans := make([]completedCycleSpan, 0, len(starts)-1)
	for index := 0; index+1 < len(starts) && index < len(cycles); index++ {
		start := CalendarDay(starts[index], location)
		nextStart := CalendarDay(starts[index+1], location)
		cycleLength := CalendarDaysBetween(start, nextStart)
		if cycleLength <= 0 {
			continue
		}

		periodLength := cycles[index].PeriodLength
		if periodLength <= 0 {
			periodLength = models.DefaultPeriodLength
		}

		spans = append(spans, completedCycleSpan{
			Start:        start,
			NextStart:    nextStart,
			CycleLength:  cycleLength,
			PeriodLength: periodLength,
		})
	}

	return spans
}

func buildLastCycleSymptomCounts(language string, logs []models.DailyLog, completedCycles []completedCycleSpan, symptomByID map[uint]models.SymptomType, location *time.Location) []StatsSymptomCountViewData {
	if len(completedCycles) == 0 || len(symptomByID) == 0 {
		return nil
	}

	lastCycle := completedCycles[len(completedCycles)-1]
	counts := make(map[uint]int, len(symptomByID))
	totalLoggedDays := 0
	for _, logEntry := range logs {
		localDay := CalendarDay(logEntry.Date, location)
		if localDay.Before(lastCycle.Start) || !localDay.Before(lastCycle.NextStart) {
			continue
		}

		totalLoggedDays++
		for _, symptomID := range uniqueKnownSymptomIDs(logEntry.SymptomIDs, symptomByID) {
			counts[symptomID]++
		}
	}

	if totalLoggedDays == 0 || len(counts) == 0 {
		return nil
	}

	items := make([]StatsSymptomCountViewData, 0, len(counts))
	for symptomID, count := range counts {
		symptom := symptomByID[symptomID]
		items = append(items, StatsSymptomCountViewData{
			Name:             symptom.Name,
			Icon:             symptom.Icon,
			Count:            count,
			TotalDays:        totalLoggedDays,
			FrequencySummary: LocalizedSymptomFrequencySummary(language, count, totalLoggedDays),
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Count == items[j].Count {
			return items[i].Name < items[j].Name
		}
		return items[i].Count > items[j].Count
	})
	if len(items) > 3 {
		return items[:3]
	}
	return items
}

func buildSymptomPatternInsights(logs []models.DailyLog, completedCycles []completedCycleSpan, symptomByID map[uint]models.SymptomType, location *time.Location) []StatsSymptomPatternViewData {
	if len(completedCycles) < minimumPhaseInsightCycles || len(symptomByID) == 0 {
		return nil
	}

	type patternCounter struct {
		count    int
		dayStart int
		dayEnd   int
	}

	counters := make(map[uint]*patternCounter, len(symptomByID))
	for _, logEntry := range logs {
		dayNumber, ok := completedCycleDayNumber(logEntry.Date, completedCycles, location)
		if !ok {
			continue
		}

		for _, symptomID := range uniqueKnownSymptomIDs(logEntry.SymptomIDs, symptomByID) {
			counter, exists := counters[symptomID]
			if !exists {
				counters[symptomID] = &patternCounter{
					count:    1,
					dayStart: dayNumber,
					dayEnd:   dayNumber,
				}
				continue
			}

			counter.count++
			if dayNumber < counter.dayStart {
				counter.dayStart = dayNumber
			}
			if dayNumber > counter.dayEnd {
				counter.dayEnd = dayNumber
			}
		}
	}

	items := make([]StatsSymptomPatternViewData, 0, len(counters))
	for symptomID, counter := range counters {
		symptom := symptomByID[symptomID]
		items = append(items, StatsSymptomPatternViewData{
			Name:     symptom.Name,
			Icon:     symptom.Icon,
			Count:    counter.count,
			DayStart: counter.dayStart,
			DayEnd:   counter.dayEnd,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Count == items[j].Count {
			return items[i].Name < items[j].Name
		}
		return items[i].Count > items[j].Count
	})
	if len(items) > 2 {
		return items[:2]
	}
	return items
}

func buildCurrentCycleBBTChart(language string, stats CycleStats, logs []models.DailyLog, now time.Time, location *time.Location) StatsBBTChartViewData {
	cycleStart, today, ok := resolveCurrentCycleBBTBounds(stats, now, location)
	if !ok {
		return StatsBBTChartViewData{}
	}

	recordedDays, dayValues := collectCurrentCycleBBTPoints(logs, cycleStart, today, location)
	labels, values, ok := buildCurrentCycleBBTSeries(recordedDays, dayValues)
	if !ok {
		return StatsBBTChartViewData{ReadingCount: len(recordedDays), ReadingsRequired: minimumBBTChartReadings}
	}

	detectionDays, detectionValues := bbtSeriesFromPoints(collectCycleBBTPoints(logs, cycleStart, currentCycleDetectionBound(today, location), location))
	shift, hasShift := detectBBTShift(detectionDays, detectionValues)
	markerIndex, hasMarker := probableOvulationMarkerIndex(shift.FirstHighDay, hasShift, len(labels))
	points := buildCurrentCycleBBTChartPoints(language, cycleStart, labels, values)
	chart := newCurrentCycleBBTChartViewData(labels, values, shift.Coverline, hasShift, markerIndex, hasMarker, points)
	if chart.HasBaseline {
		chart.ShiftRule = shift.Rule
	}
	for cycleDay, reason := range currentCycleBBTExclusions(logs, cycleStart, today, location) {
		if index := cycleDay - 1; index >= 0 && index < len(chart.Points) && chart.Points[index].HasValue {
			chart.Points[index].ExclusionLabelKey = bbtExclusionLabelKey(reason)
			chart.HasExcluded = true
		}
	}
	if hasMarker {
		chart.MarkerDate = points[markerIndex].Date
		chart.Points[markerIndex].IsMarker = true
	}
	return chart
}

// buildOwnerCurrentCycleBBTChart is the chart the stats page draws. The
// probable-ovulation marker and the coverline are an interpretation of the
// readings — the day the temperatures confirmed and the threshold that
// confirmed it — so they appear only where the dashboard, the calendar and the
// JSON API would name that day, and the verdict is read from the one owner of
// it, ConfirmedCurrentCycleOvulation, rather than restated here: unpredictable
// mode, a pregnancy pause and the first-cycle floor withhold it, an overdue
// cycle does not. The readings themselves are recorded facts and stay on the
// chart under every one of them.
func buildOwnerCurrentCycleBBTChart(user *models.User, language string, stats CycleStats, logs []models.DailyLog, now time.Time, location *time.Location) StatsBBTChartViewData {
	// BBT tracking off hides the editor's field, so the chart, its readings
	// hint and its table go with it (WEB-451); stored readings stay in the
	// data and the export.
	if !TrackingVisibilityForUser(user).ShowBBTField {
		return StatsBBTChartViewData{}
	}
	chart := buildCurrentCycleBBTChart(language, stats, logs, now, location)
	if TrackingVisibilityForUser(user).ShowBBTDetails {
		if cycleStart, today, ok := resolveCurrentCycleBBTBounds(stats, now, location); ok {
			annotateCurrentCycleBBTDetails(chart.Points, logs, cycleStart, today, location)
		}
	}
	chart.ShiftNotAssessed = ConfirmedOvulationWithheld(user, stats)
	if _, confirmed := ConfirmedCurrentCycleOvulation(user, logs, stats, DateAtLocation(now, location), location); !confirmed {
		chart.Baseline, chart.HasBaseline, chart.ShiftRule = 0, false, ""
		chart.MarkerIndex, chart.HasMarker, chart.MarkerDate = 0, false, ""
		for index := range chart.Points {
			chart.Points[index].IsMarker = false
		}
	}
	if cycleStart, today, ok := resolveCurrentCycleBBTBounds(stats, now, location); ok {
		chart = chart.withPreviousCycleOverlay(user, language, logs, cycleStart, today, location)
	}
	return chart
}

// buildCurrentCycleBBTChartPoints restates the drawn series as text. Cycle day
// n is the nth day from the cycle start, which is how the labels were numbered
// in the first place, so the date is a walk along the same axis rather than a
// second derivation of it.
func buildCurrentCycleBBTChartPoints(language string, cycleStart time.Time, labels []string, values []*float64) []StatsBBTChartPointViewData {
	points := make([]StatsBBTChartPointViewData, 0, len(labels))
	for index, label := range labels {
		point := StatsBBTChartPointViewData{
			Day:      index + 1,
			DayLabel: label,
			Date:     LocalizedDateShort(language, AddCalendarDays(cycleStart, index, cycleStart.Location())),
		}
		if index < len(values) && values[index] != nil {
			point.ValueText = formatBBTChartPointValue(language, *values[index])
			point.HasValue = true
		}
		points = append(points, point)
	}
	return points
}

// formatBBTChartPointValue renders one reading to the tenth of a degree the
// chart labels its axis with. This is the only place a reading becomes text:
// the table twin prints it and the crosshair readout is handed the same string
// rather than re-rounding the float in the browser. The decimal separator and
// the rounding rule are FormatLocalizedNumber's, shared with every other
// number on the page.
func formatBBTChartPointValue(language string, value float64) string {
	return FormatLocalizedNumber(language, value)
}

// formatBBTChartValueIn is formatBBTChartPointValue for a value already in
// unit: Fahrenheit keeps the hundredth (trailing zeros trimmed, as the day
// editor shows it), since a tenth of a °F is coarser than the readings
// Fahrenheit thermometers report.
func formatBBTChartValueIn(language string, value float64, unit string) string {
	if NormalizeTemperatureUnit(unit) == TemperatureUnitFahrenheit {
		return formatLocalizedNumberAt(language, value, 2)
	}
	return formatBBTChartPointValue(language, value)
}

func resolveCurrentCycleBBTBounds(stats CycleStats, now time.Time, location *time.Location) (time.Time, time.Time, bool) {
	if stats.LastPeriodStart.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	if location == nil {
		location = time.UTC
	}

	cycleStart := CalendarDay(stats.LastPeriodStart, location)
	today := DateAtLocation(now.In(location), location)
	if today.Before(cycleStart) {
		return time.Time{}, time.Time{}, false
	}
	return cycleStart, today, true
}

func collectCurrentCycleBBTPoints(logs []models.DailyLog, cycleStart time.Time, today time.Time, location *time.Location) ([]int, map[int]float64) {
	dayValues := make(map[int]float64)
	recordedDays := make([]int, 0)
	for _, logEntry := range sortDailyLogs(filterLogsNotAfter(logs, today)) {
		localDay := CalendarDay(logEntry.Date, location)
		if localDay.Before(cycleStart) || localDay.After(today) || logEntry.BBT == nil || !IsValidDayBBT(logEntry.BBT) {
			continue
		}

		dayNumber := CalendarDaysBetween(cycleStart, localDay) + 1
		if dayNumber <= 0 {
			continue
		}
		if _, exists := dayValues[dayNumber]; !exists {
			recordedDays = append(recordedDays, dayNumber)
		}
		dayValues[dayNumber] = *logEntry.BBT
	}

	sort.Ints(recordedDays)
	return recordedDays, dayValues
}

// currentCycleBBTExclusions maps each charted cycle day whose reading the
// detector skips to the reason, by the same walk and the same latest-reading
// rule as collectCurrentCycleBBTPoints.
func currentCycleBBTExclusions(logs []models.DailyLog, cycleStart time.Time, today time.Time, location *time.Location) map[int]string {
	reasons := make(map[int]string)
	for _, logEntry := range sortDailyLogs(filterLogsNotAfter(logs, today)) {
		localDay := CalendarDay(logEntry.Date, location)
		if localDay.Before(cycleStart) || localDay.After(today) || logEntry.BBT == nil || !IsValidDayBBT(logEntry.BBT) {
			continue
		}
		cycleDay := CalendarDaysBetween(cycleStart, localDay) + 1
		if reason := bbtDetectionExclusion(logEntry); reason != BBTExclusionNone {
			reasons[cycleDay] = reason
		} else {
			delete(reasons, cycleDay)
		}
	}
	return reasons
}

// ShiftRuleLabelKey names the sentence stating which rule confirmed the drawn
// shift; empty when no shift is drawn.
func (chart StatsBBTChartViewData) ShiftRuleLabelKey() string {
	switch chart.ShiftRule {
	case BBTShiftRuleStandard:
		return "stats.bbt_shift_rule_standard"
	case BBTShiftRuleFourthReading:
		return "stats.bbt_shift_rule_fourth_reading"
	case BBTShiftRuleOneDip:
		return "stats.bbt_shift_rule_one_dip"
	}
	return ""
}

func bbtExclusionLabelKey(reason string) string {
	switch reason {
	case BBTExclusionOutOfRange:
		return "stats.bbt_excluded_out_of_range"
	case BBTExclusionManual:
		return "stats.bbt_excluded_manual"
	case BBTExclusionDisturbed:
		return "stats.bbt_excluded_disturbed"
	}
	return ""
}

// BBTDetectionRangeText prints the detection range in the chart's unit for the
// note under the chart: Celsius at the tenth the constants are written in,
// Fahrenheit at the hundredth so the converted bound is not rounded across a
// reading the detector keeps.
func (chart StatsBBTChartViewData) BBTDetectionRangeText(language string) (string, string) {
	if NormalizeTemperatureUnit(chart.TemperatureUnit) == TemperatureUnitFahrenheit {
		return formatLocalizedNumberAt(language, roundTemperatureValue(celsiusToFahrenheit(MinDetectionBBTCelsius)), 2),
			formatLocalizedNumberAt(language, roundTemperatureValue(celsiusToFahrenheit(MaxDetectionBBTCelsius)), 2)
	}
	return formatLocalizedNumberAt(language, MinDetectionBBTCelsius, 1), formatLocalizedNumberAt(language, MaxDetectionBBTCelsius, 1)
}

func buildCurrentCycleBBTSeries(recordedDays []int, dayValues map[int]float64) ([]string, []*float64, bool) {
	if len(recordedDays) < minimumBBTChartReadings {
		return nil, nil, false
	}

	maxDay := recordedDays[len(recordedDays)-1]
	labels := make([]string, maxDay)
	values := make([]*float64, maxDay)
	for dayNumber := 1; dayNumber <= maxDay; dayNumber++ {
		labels[dayNumber-1] = strconv.Itoa(dayNumber)
		value, exists := dayValues[dayNumber]
		if !exists {
			continue
		}

		pointValue := value
		values[dayNumber-1] = &pointValue
	}
	return labels, values, true
}

func newCurrentCycleBBTChartViewData(labels []string, values []*float64, coverline float64, hasCoverline bool, markerIndex int, hasMarker bool, points []StatsBBTChartPointViewData) StatsBBTChartViewData {
	return StatsBBTChartViewData{
		Labels:         labels,
		Values:         values,
		Baseline:       coverline,
		HasBaseline:    hasCoverline,
		Kind:           "line",
		MarkerIndex:    markerIndex,
		MarkerLabelKey: "stats.bbt_probable_ovulation",
		HasMarker:      hasMarker,
		Points:         points,
	}
}

// probableOvulationMarkerIndex maps the shared detector's first elevated day
// to a 0-based chart index on the day before it — the same ovulation-day
// convention inferBBTOvulationDate uses, so marker and inference agree.
func probableOvulationMarkerIndex(firstHighDay int, hasShift bool, labelCount int) (int, bool) {
	if !hasShift {
		return 0, false
	}

	markerDay := firstHighDay - 1
	if markerDay < 1 {
		markerDay = firstHighDay
	}
	markerIndex := markerDay - 1
	if markerIndex < 0 || markerIndex >= labelCount {
		return 0, false
	}
	return markerIndex, true
}

func completedCycleDayNumber(day time.Time, completedCycles []completedCycleSpan, location *time.Location) (int, bool) {
	localDay := CalendarDay(day, location)
	for _, cycle := range completedCycles {
		if localDay.Before(cycle.Start) || !localDay.Before(cycle.NextStart) {
			continue
		}
		return CalendarDaysBetween(cycle.Start, localDay) + 1, true
	}
	return 0, false
}

// uniqueKnownSymptomIDs narrows a day's symptom ids to the ones the caller's
// symptom map knows, deduplicated by uniqueSymptomIDs first so the two helpers
// cannot disagree about what "once per day" means.
func uniqueKnownSymptomIDs(symptomIDs []uint, symptomByID map[uint]models.SymptomType) []uint {
	if len(symptomIDs) == 0 || len(symptomByID) == 0 {
		return nil
	}

	deduped := uniqueSymptomIDs(symptomIDs)
	unique := make([]uint, 0, len(deduped))
	for _, symptomID := range deduped {
		if _, exists := symptomByID[symptomID]; !exists {
			continue
		}
		unique = append(unique, symptomID)
	}
	return unique
}
