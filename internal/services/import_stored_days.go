package services

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// storedImportDays are the planned days the account already holds, by calendar
// day: the kept ones stay as they are, and a placeholder is a row nobody wrote
// anything into, whose place the file's record takes.
type storedImportDays struct {
	kept         map[string]struct{}
	placeholders map[string]models.DailyLog
}

func (stored storedImportDays) keeps(day time.Time) bool {
	_, found := stored.kept[CalendarDayKey(day)]
	return found
}

// storedDaysOf reads which of the planned dates the owner already has. It issues
// one range read covering the min..max planned day and looks only at the days
// actually planned, so a sparse import that spans a wide range never mistakes an
// unrelated in-between day for a conflict.
func (service *ImportService) storedDaysOf(ctx context.Context, logs DayLogRepository, userID uint, planned []plannedImportDay) (storedImportDays, error) {
	minDay, maxDay := planned[0].dayStart, planned[0].dayStart
	byKey := make(map[string]plannedImportDay, len(planned))
	for _, day := range planned {
		byKey[CalendarDayKey(day.dayStart)] = day
		if day.dayStart.Before(minDay) {
			minDay = day.dayStart
		}
		if day.dayStart.After(maxDay) {
			maxDay = day.dayStart
		}
	}

	// The planned dates can span the whole history, so this is the read that
	// leaves the notes out.
	end := maxDay.AddDate(0, 0, 1)
	rows, err := logs.ListByUserRange(ctx, userID, &minDay, &end)
	if err != nil {
		return storedImportDays{}, err
	}

	stored := storedImportDays{
		kept:         make(map[string]struct{}, len(rows)),
		placeholders: make(map[string]models.DailyLog),
	}
	for _, row := range rows {
		key := CalendarDayKey(CalendarDay(row.Date, time.UTC))
		day, wanted := byKey[key]
		if !wanted {
			continue
		}
		placeholder, err := service.isPlaceholderFor(ctx, logs, userID, row, day)
		if err != nil {
			return storedImportDays{}, err
		}
		if placeholder {
			stored.placeholders[key] = row
			continue
		}
		stored.kept[key] = struct{}{}
	}
	return stored, nil
}

// isPlaceholderFor reports whether the file's day may take row's place: the row
// carries nothing a person recorded.
//
// A day a period fill wrote and nobody saved since is one. So is the day of the
// start named in the setup or in Settings, unless the file has no period there:
// then the two contradict each other and the answer given to this account stays.
//
// With auto-fill off that start day carries the same provenance mark as a day
// written by hand (recordOnboardingCycleStart, markNewPeriodStart). It is told
// by being written once, mark included, on the date the account names as its
// start: by hand the day is saved first and marked second, and any later save
// moves UpdatedAt too. A bare start day an earlier restore created reads the same;
// a file that says more about it takes nothing away. A row of unknown origin
// (AutoFilled nil) is a person's.
//
// A file that says no more than the row leaves it alone: un-ticking a period
// takes its filled days back by their mark, which a replaced day has lost.
func (service *ImportService) isPlaceholderFor(ctx context.Context, logs DayLogRepository, userID uint, row models.DailyLog, day plannedImportDay) (bool, error) {
	if row.AutoFilled == nil || (day.isBarePeriodDay() && (row.CycleStart || !day.cycleStart)) {
		return false, nil
	}
	if !row.CycleStart {
		return *row.AutoFilled && IsAutoFilledPeriodCandidate(row), nil
	}
	if row.IsUncertain || !day.input.IsPeriod || !isBareLoggedStartDay(row) {
		return false, nil
	}
	if *row.AutoFilled {
		return true, nil
	}
	if row.CreatedAt.IsZero() || !row.CreatedAt.Equal(row.UpdatedAt) {
		return false, nil
	}
	start, err := service.storedStartOn(ctx, logs, userID)
	if err != nil || start == nil {
		return false, err
	}
	return CalendarDayKey(dateOnly(*start)) == CalendarDayKey(day.dayStart), nil
}

// isBarePeriodDay reports whether the file's record says only that the day was a
// period day, or a certain start of one.
func (day plannedImportDay) isBarePeriodDay() bool {
	if day.isUncertain || day.flags != (ExportSymptomFlags{}) || day.otherNames.lines != "" {
		return false
	}
	return isBareLoggedStartDay(models.DailyLog{
		IsPeriod:        day.input.IsPeriod,
		Flow:            day.input.Flow,
		Mood:            day.input.Mood,
		SexActivity:     day.input.SexActivity,
		BBT:             day.input.BBT,
		CervicalMucus:   day.input.CervicalMucus,
		MucusSensation:  day.input.MucusSensation,
		MucusAppearance: day.input.MucusAppearance,
		PregnancyTest:   day.input.PregnancyTest,
		LHTest:          day.input.LHTest,
		CycleFactorKeys: day.input.CycleFactorKeys,
		Notes:           day.input.Notes,
	})
}

func (service *ImportService) storedStartOn(ctx context.Context, logs DayLogRepository, userID uint) (*time.Time, error) {
	if reader, ok := logs.(lastPeriodStartReader); ok {
		return reader.LoadLastPeriodStartForUpdate(ctx, userID)
	}
	if service.users == nil {
		return nil, nil
	}
	owner, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	return owner.LastPeriodStart, nil
}

// takePlaceOf puts entry, the file's record, in the place of row. The day is the
// owner's own from here on (takeOverFilledDay), and a start the account already
// holds on it stays one.
func takePlaceOf(row models.DailyLog, entry models.DailyLog) models.DailyLog {
	takeOverFilledDay(&row)
	entry.ID = row.ID
	entry.CreatedAt = row.CreatedAt
	entry.CycleStart = entry.CycleStart || row.CycleStart
	return entry
}
