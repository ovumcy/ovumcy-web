package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ExportCycleSummary is one completed cycle in the export's optional cycle
// section (GH #1394): what the records say about it, the stats page's cycle
// history row without its inferred luteal length. A zero cycle day means none.
type ExportCycleSummary struct {
	Cycle                  int    `json:"cycle"`
	Start                  string `json:"start"`
	Length                 int    `json:"length"`
	Shift                  string `json:"shift"`
	ShiftRule              string `json:"shift_rule"`
	FirstHighCycleDay      int    `json:"first_high_cycle_day"`
	ExcludedReadings       int    `json:"excluded_readings"`
	NewThermometerCycleDay int    `json:"new_thermometer_cycle_day"`
	LastPeakMucusCycleDay  int    `json:"last_peak_mucus_cycle_day"`
}

// ExportCycles numbers the cycles that start inside an export's range, from 1,
// and summarises the completed ones that lie wholly inside it. A cycle opened
// before the range is not counted: the range limits what leaves the instance,
// and a cycle day there would date a start the file does not carry.
type ExportCycles struct {
	starts    []time.Time
	Summaries []ExportCycleSummary
}

func ExportCycleCSVHeaders() []string {
	return []string{
		"Cycle",
		"Start",
		"Length",
		"Temperature shift",
		"Shift rule",
		"First higher reading (cycle day)",
		"Excluded readings",
		"New thermometer (cycle day)",
		"Last peak-type mucus (cycle day)",
	}
}

// BuildCycles reads the whole history, because whether a period day opens a
// cycle depends on the days around it, and keeps what falls inside the range.
func (service *ExportService) BuildCycles(ctx context.Context, user *models.User, from *time.Time, to *time.Time, today time.Time, _ *time.Location) (ExportCycles, error) {
	logs, err := service.days.FetchAllLogsForUser(ctx, user.ID)
	if err != nil {
		return ExportCycles{}, err
	}
	return cyclesInRange(ctx, logs, user, from, to, today)
}

// cyclesInRange counts over the stored calendar dates, so it runs in UTC: every
// date exists there, and a file's dates are the stored ones (newDayParts).
func cyclesInRange(ctx context.Context, logs []models.DailyLog, user *models.User, from *time.Time, to *time.Time, today time.Time) (ExportCycles, error) {
	boundaryCtx := BoundaryContextFor(user, today)

	cycles := ExportCycles{}
	numbers := make(map[string]int)
	for _, boundary := range CycleBoundaries(logs, boundaryCtx) {
		start := dateOnly(boundary)
		if !exportRangeHoldsDay(from, to, start) {
			continue
		}
		cycles.starts = append(cycles.starts, start)
		numbers[start.Format(exportDateLayout)] = len(cycles.starts)
	}

	sorted := sortDailyLogs(logs)
	for _, span := range buildCompletedCycleSpans(logs, time.UTC, boundaryCtx) {
		if err := ctx.Err(); err != nil {
			return ExportCycles{}, err
		}
		number, ok := numbers[span.Start.Format(exportDateLayout)]
		lastDay := AddCalendarDays(span.NextStart, -1, time.UTC)
		if !ok || CalendarDaysBetween(span.NextStart, today) < 0 || !exportRangeHoldsDay(from, to, lastDay) {
			continue
		}
		spanLogs := completedCycleSpanLogs(sorted, span)
		row := StatsCycleHistoryRow{Start: span.Start, CycleLength: span.CycleLength}
		describeCycleHistoryTemperatures(&row, spanLogs, span, time.UTC, StatsCycleHistory{ShowBBT: true, ShowDetails: true})
		cycles.Summaries = append(cycles.Summaries, ExportCycleSummary{
			Cycle:                  number,
			Start:                  span.Start.Format(exportDateLayout),
			Length:                 span.CycleLength,
			Shift:                  row.ShiftStatus,
			ShiftRule:              row.ShiftRule,
			FirstHighCycleDay:      row.FirstHighDay,
			ExcludedReadings:       row.ExcludedReadings,
			NewThermometerCycleDay: row.NewThermometerDay,
			LastPeakMucusCycleDay:  lastPeakMucusCycleDay(spanLogs, span),
		})
	}
	return cycles, nil
}

// Position is the cycle number and cycle day of an export date, both zero
// before the first start the export carries.
func (cycles ExportCycles) Position(date string) (int, int) {
	day, err := time.Parse(exportDateLayout, date)
	if err != nil {
		return 0, 0
	}
	count := sort.Search(len(cycles.starts), func(index int) bool { return cycles.starts[index].After(day) })
	if count == 0 {
		return 0, 0
	}
	return count, CalendarDaysBetween(cycles.starts[count-1], day) + 1
}

// ExportDays is an export's days, read part by part and placed in their cycles.
type ExportDays struct {
	Cycles ExportCycles
	// CustomSymptoms are all of the person's own symptoms when the export was
	// opened, hidden and unused ones too: no range narrows them.
	CustomSymptoms []ExportCustomSymptom
	// service names the symptoms the same way in every part (exportSymptomNames).
	service *ExportService
	userID  uint
	parts   dayParts
	// pendingStart is the onboarding start until its CSV row is written.
	pendingStart string
}

// OpenDays opens the days of a range for a file. It reads the symptom names and
// the whole history once, without the notes, for the cycles and for the parts to
// read later.
func (service *ExportService) OpenDays(ctx context.Context, user *models.User, from *time.Time, to *time.Time, today time.Time, _ *time.Location) (*ExportDays, error) {
	names, ownSymptoms, err := readExportSymptomNames(ctx, service.symptoms, user.ID)
	if err != nil {
		return nil, err
	}
	logs, err := service.days.FetchAllLogsForUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	cycles, err := cyclesInRange(ctx, logs, user, from, to, today)
	if err != nil {
		return nil, err
	}
	opened := &ExportDays{
		Cycles:         cycles,
		CustomSymptoms: ownSymptoms,
		service:        &ExportService{days: service.days, symptoms: service.symptoms, names: names},
		userID:         user.ID,
		parts:          newDayParts(exportLogsInRange(logs, from, to)),
		pendingStart:   ExportOnboardingStart(user, from, to),
	}
	historygate.Release(ctx)
	return opened, nil
}

// Count is how many days the export held when it was opened.
func (opened *ExportDays) Count() int {
	return opened.parts.days
}

// NextJSONEntries returns the next days, oldest first, or io.EOF after the last
// ones.
func (opened *ExportDays) NextJSONEntries(ctx context.Context) ([]ExportJSONEntry, error) {
	from, to, err := opened.parts.next()
	if err != nil {
		return nil, err
	}
	entries, err := opened.service.BuildJSONEntries(ctx, opened.userID, &from, &to, time.UTC)
	if err != nil {
		return nil, err
	}
	for index := range entries {
		entries[index].CycleNumber, entries[index].CycleDay = opened.Cycles.Position(entries[index].Date)
	}
	return entries, nil
}

// NextCSVRows is NextJSONEntries for the CSV file, with the onboarding start's
// row (WithOnboardingStartRow) in its place among the days.
func (opened *ExportDays) NextCSVRows(ctx context.Context) ([]ExportCSVRow, error) {
	var rows []ExportCSVRow
	from, to, err := opened.parts.next()
	atEnd := errors.Is(err, io.EOF)
	if atEnd && opened.pendingStart == "" {
		return nil, io.EOF
	}
	if !atEnd {
		rows, err = opened.service.BuildCSVRows(ctx, opened.userID, &from, &to, time.UTC)
		if err != nil {
			return nil, err
		}
	}
	if atEnd || (len(rows) > 0 && rows[len(rows)-1].Date >= opened.pendingStart) {
		rows = WithOnboardingStartRow(rows, opened.pendingStart)
		opened.pendingStart = ""
	}
	for index := range rows {
		rows[index].CycleNumber, rows[index].CycleDay = opened.Cycles.Position(rows[index].Date)
	}
	return rows, nil
}

func exportLogsInRange(logs []models.DailyLog, from *time.Time, to *time.Time) []models.DailyLog {
	if from == nil && to == nil {
		return logs
	}
	kept := make([]models.DailyLog, 0, len(logs))
	for _, entry := range logs {
		if exportRangeHoldsDay(from, to, entry.Date) {
			kept = append(kept, entry)
		}
	}
	return kept
}

func (summary ExportCycleSummary) Columns() []string {
	return []string{
		csvCount(summary.Cycle),
		summary.Start,
		csvCount(summary.Length),
		csvCycleShiftLabel(summary.Shift),
		csvCycleShiftRuleLabel(summary.ShiftRule),
		csvCycleDay(summary.FirstHighCycleDay),
		csvCount(summary.ExcludedReadings),
		csvCycleDay(summary.NewThermometerCycleDay),
		csvCycleDay(summary.LastPeakMucusCycleDay),
	}
}

func lastPeakMucusCycleDay(logs []models.DailyLog, span completedCycleSpan) int {
	last := 0
	for _, entry := range logs {
		day := dateOnly(entry.Date)
		if day.Before(span.Start) || !day.Before(span.NextStart) || !DayHasPeakMucus(entry) {
			continue
		}
		if cycleDay := CalendarDaysBetween(span.Start, day) + 1; cycleDay > last {
			last = cycleDay
		}
	}
	return last
}

func exportRangeHoldsDay(from *time.Time, to *time.Time, day time.Time) bool {
	if from != nil && CalendarDaysBetween(dateOnly(*from), day) < 0 {
		return false
	}
	return to == nil || CalendarDaysBetween(dateOnly(*to), day) <= 0
}

func csvCount(value int) string {
	return fmt.Sprintf("%d", value)
}

func csvCycleDay(value int) string {
	if value <= 0 {
		return ""
	}
	return csvCount(value)
}

func csvCycleShiftLabel(value string) string {
	switch value {
	case CycleHistoryShiftConfirmed:
		return "Confirmed"
	case CycleHistoryShiftNone:
		return "None detected"
	}
	return "Not assessable"
}

func csvCycleShiftRuleLabel(value string) string {
	switch value {
	case BBTShiftRuleStandard:
		return "Standard"
	case BBTShiftRuleFourthReading:
		return "Fourth reading"
	case BBTShiftRuleOneDip:
		return "One dip"
	}
	return ""
}
