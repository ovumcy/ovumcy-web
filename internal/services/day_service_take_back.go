package services

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Taking a tick back takes back what that tick filled: ticking a later day of a
// running period fills the days between it and the last period day
// (fillRunningPeriodGap), and un-ticking or deleting that day removes those
// rows again. A row is removed only when nothing about it is in doubt; the walk
// below is read by both the write and the question asked before it
// (periodOffEffectFor), so the two cannot count differently.

// filledRunLimit is the longest run a fill can leave behind a day: the longest
// accepted period length, less the ticked day itself.
const filledRunLimit = 13

// filledByTickRounding is what a database may round off a stamp: Postgres keeps
// microseconds.
const filledByTickRounding = 2 * time.Microsecond

// filledByTickStamp is the creation stamp of the row a tick fills daysBehind
// days before the ticked one: that many milliseconds after the ticked day's own
// row. No two rows share it, because rows that do read as one onboarding fill,
// which moving the start in Settings clears (oldStartFillRun). An unknown markedAt
// leaves the stamp to the write, and the row is then never taken back.
func filledByTickStamp(markedAt time.Time, daysBehind int) time.Time {
	if markedAt.IsZero() {
		return time.Time{}
	}
	return markedAt.Add(time.Duration(daysBehind) * time.Millisecond)
}

// daysFilledByTick lists the days directly behind day that day's own tick
// filled, newest first. anchor is day's row as it was before the un-tick or
// delete: a period day written by hand, with its provenance and creation stamp
// known. rowOn reads one earlier day. The walk stops at the stored onboarding
// start, which the owner named herself, and at the first day that is not such
// a row.
func daysFilledByTick(anchor models.DailyLog, day time.Time, storedStart *time.Time, location *time.Location, rowOn func(time.Time) (models.DailyLog, bool, error)) ([]time.Time, error) {
	if !anchor.IsPeriod || anchor.AutoFilled == nil || *anchor.AutoFilled || anchor.CreatedAt.IsZero() {
		return nil, nil
	}
	var days []time.Time
	for offset := 1; offset <= filledRunLimit; offset++ {
		target := AddCalendarDays(day, -offset, location)
		if storedStart != nil && CalendarDayKey(dateOnly(*storedStart)) == CalendarDayKey(target) {
			break
		}
		row, found, err := rowOn(target)
		if err != nil {
			return nil, err
		}
		if !found || !isFilledByTickOf(row, anchor, offset) {
			break
		}
		days = append(days, target)
	}
	return days, nil
}

// isFilledByTickOf is true for a bare row that carries the stamp anchor's own
// tick gives the day it fills daysBehind days before it. Merely later than anchor
// is not enough: a start ticked after it fills the days between forward. A row
// filled before these stamps existed is never matched and stays.
func isFilledByTickOf(row models.DailyLog, anchor models.DailyLog, daysBehind int) bool {
	return row.AutoFilled != nil && *row.AutoFilled &&
		row.CreatedAt.Sub(filledByTickStamp(anchor.CreatedAt, daysBehind)).Abs() <= filledByTickRounding &&
		IsAutoFilledPeriodCandidate(row, anchor.Flow)
}

// takeBackDaysFilledByTick removes the rows daysFilledByTick names. It runs
// inside the day write's transaction. The fill made these rows, so they are
// deleted rather than left behind empty.
func (service *DayService) takeBackDaysFilledByTick(ctx context.Context, userID uint, dayStart time.Time, anchor models.DailyLog, location *time.Location) error {
	start, err := service.storedStart(ctx, userID)
	if err != nil {
		return err
	}
	if location == nil {
		location = time.UTC
	}
	days, err := daysFilledByTick(anchor, dayStart, start, location, func(target time.Time) (models.DailyLog, bool, error) {
		from, to := DayRange(target, location)
		return service.logs.FindByUserAndDayRangeForUpdate(ctx, userID, from, to)
	})
	if err != nil {
		return err
	}
	for _, target := range days {
		if err := service.DeleteDailyLogByDate(ctx, userID, target, location); err != nil {
			return err
		}
	}
	return nil
}
