package services

import (
	"context"
	"fmt"
	"sort"
	"time"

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
func (service *ExportService) BuildCycles(ctx context.Context, user *models.User, from *time.Time, to *time.Time, today time.Time, location *time.Location) (ExportCycles, error) {
	logs, err := service.days.FetchLogsForOptionalRange(ctx, user.ID, nil, nil, location)
	if err != nil {
		return ExportCycles{}, err
	}
	boundaryCtx := BoundaryContextFor(user, today)

	cycles := ExportCycles{}
	numbers := make(map[string]int)
	for _, boundary := range CycleBoundaries(logs, boundaryCtx) {
		start := CalendarDay(boundary, location)
		if !exportRangeHoldsDay(from, to, start) {
			continue
		}
		key := start.Format(exportDateLayout)
		startDay, err := time.Parse(exportDateLayout, key)
		if err != nil {
			return ExportCycles{}, err
		}
		cycles.starts = append(cycles.starts, startDay)
		numbers[key] = len(cycles.starts)
	}

	sorted := sortDailyLogs(logs)
	for _, span := range buildCompletedCycleSpans(logs, location, boundaryCtx) {
		if err := ctx.Err(); err != nil {
			return ExportCycles{}, err
		}
		number, ok := numbers[span.Start.Format(exportDateLayout)]
		lastDay := AddCalendarDays(span.NextStart, -1, location)
		if !ok || CalendarDaysBetween(span.NextStart, today) < 0 || !exportRangeHoldsDay(from, to, lastDay) {
			continue
		}
		spanLogs := completedCycleSpanLogs(sorted, span)
		row := StatsCycleHistoryRow{Start: span.Start, CycleLength: span.CycleLength}
		describeCycleHistoryTemperatures(&row, spanLogs, span, location, StatsCycleHistory{ShowBBT: true, ShowDetails: true})
		cycles.Summaries = append(cycles.Summaries, ExportCycleSummary{
			Cycle:                  number,
			Start:                  span.Start.Format(exportDateLayout),
			Length:                 span.CycleLength,
			Shift:                  row.ShiftStatus,
			ShiftRule:              row.ShiftRule,
			FirstHighCycleDay:      row.FirstHighDay,
			ExcludedReadings:       row.ExcludedReadings,
			NewThermometerCycleDay: row.NewThermometerDay,
			LastPeakMucusCycleDay:  lastPeakMucusCycleDay(spanLogs, span, location),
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

// BuildJSONEntriesInCycles is BuildJSONEntries with each entry placed in its
// cycle; the cycles come back for the opt-in section.
func (service *ExportService) BuildJSONEntriesInCycles(ctx context.Context, user *models.User, from *time.Time, to *time.Time, today time.Time, location *time.Location) ([]ExportJSONEntry, ExportCycles, error) {
	entries, err := service.BuildJSONEntries(ctx, user.ID, from, to, location)
	if err != nil {
		return nil, ExportCycles{}, err
	}
	cycles, err := service.BuildCycles(ctx, user, from, to, today, location)
	if err != nil {
		return nil, ExportCycles{}, err
	}
	for index := range entries {
		entries[index].CycleNumber, entries[index].CycleDay = cycles.Position(entries[index].Date)
	}
	return entries, cycles, nil
}

// BuildCSVRowsInCycles is BuildCSVRows with the onboarding start's row
// (WithOnboardingStartRow) and each row placed in its cycle.
func (service *ExportService) BuildCSVRowsInCycles(ctx context.Context, user *models.User, from *time.Time, to *time.Time, today time.Time, location *time.Location) ([]ExportCSVRow, error) {
	rows, err := service.BuildCSVRows(ctx, user.ID, from, to, location)
	if err != nil {
		return nil, err
	}
	cycles, err := service.BuildCycles(ctx, user, from, to, today, location)
	if err != nil {
		return nil, err
	}
	rows = WithOnboardingStartRow(rows, ExportOnboardingStart(user, from, to))
	for index := range rows {
		rows[index].CycleNumber, rows[index].CycleDay = cycles.Position(rows[index].Date)
	}
	return rows, nil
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

func lastPeakMucusCycleDay(logs []models.DailyLog, span completedCycleSpan, location *time.Location) int {
	last := 0
	for _, entry := range logs {
		day := CalendarDay(entry.Date, location)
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
