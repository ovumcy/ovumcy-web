package services

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Taking a tick back takes back what that tick filled, and nothing else. Ticking
// a period start fills the days after it, and ticking a later day of a running
// period fills the days between it and the last period day
// (fillRunningPeriodGap). Un-ticking clears the former and removes the latter; a
// delete removes the latter alone. A row is touched only when nothing about it
// is in doubt: one of unknown origin (AutoFilled nil), or filled before fills
// carried a stamp, stays. The two walks below are read by both the write and the
// question asked before it (periodOffEffectFor), so the two cannot count
// differently.

// filledRunLimit is the longest run a fill can leave behind a day: the longest
// accepted period length, less the ticked day itself.
const filledRunLimit = MaxOnboardingPeriodLength - 1

// filledByTickRounding is what a database may round off a stamp: Postgres keeps
// microseconds.
const filledByTickRounding = 2 * time.Microsecond

// filledAfterStampBase and filledBehindStampBase set the two directions of a fill
// apart. Both exceed the spread of the days within one fill, so a stamp derived
// from a row that was itself filled never equals one derived from that row's own
// tick.
const (
	filledAfterStampBase  = 100 * time.Millisecond
	filledBehindStampBase = 300 * time.Millisecond
)

// filledByTickStamp is the creation stamp of the row a tick fills dayOffset days
// after the ticked one, negative for a day before it: the ticked day's own stamp,
// plus the direction's base and a millisecond for each day of distance. No two
// rows share it, because rows that do read as one onboarding fill, which moving
// the start in Settings clears (oldStartFillRun). An unknown markedAt leaves the
// stamp to the write, and the row is then never taken back.
func filledByTickStamp(markedAt time.Time, dayOffset int) time.Time {
	if markedAt.IsZero() {
		return time.Time{}
	}
	if dayOffset < 0 {
		return markedAt.Add(filledBehindStampBase + time.Duration(-dayOffset)*time.Millisecond)
	}
	return markedAt.Add(filledAfterStampBase + time.Duration(dayOffset)*time.Millisecond)
}

// takeOverFilledDay makes a day the owner's own. The stamp of a day a fill wrote
// belongs to another day's tick; the days this one fills from now on are told by
// its own. A logged cycle start keeps its stamp: the days onboarding filled
// behind it share it.
func takeOverFilledDay(entry *models.DailyLog) {
	if entry.AutoFilled != nil && *entry.AutoFilled && !entry.CycleStart {
		entry.CreatedAt = time.Now()
	}
	entry.AutoFilled = autoFilledMark(false)
}

// lockedDayReader reads one day of the owner with the locking read the write
// merges onto.
func (service *DayService) lockedDayReader(ctx context.Context, userID uint, location *time.Location) func(time.Time) (models.DailyLog, bool, error) {
	return func(target time.Time) (models.DailyLog, bool, error) {
		from, to := DayRange(target, location)
		return service.logs.FindByUserAndDayRangeForUpdate(ctx, userID, from, to)
	}
}

// daysFilledAfterTick lists the rows directly after day that day's own tick
// filled, within periodLength days, oldest first. anchor is day's row as it was
// before the un-tick. The walk stops at the first day that is not such a row.
func daysFilledAfterTick(anchor models.DailyLog, day time.Time, periodLength int, location *time.Location, rowOn func(time.Time) (models.DailyLog, bool, error)) ([]models.DailyLog, error) {
	if !anchor.IsPeriod {
		return nil, nil
	}
	var rows []models.DailyLog
	for offset := 1; offset < periodLength; offset++ {
		row, found, err := rowOn(AddCalendarDays(day, offset, location))
		if err != nil {
			return nil, err
		}
		if !found || (!isFilledByTickOf(row, anchor, offset) && !isFilledWithStart(row, anchor)) {
			break
		}
		rows = append(rows, row)
	}
	return rows, nil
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
		if !found || !isFilledByTickOf(row, anchor, -offset) {
			break
		}
		days = append(days, target)
	}
	return days, nil
}

// isFilledByTickOf is true for a bare row that carries the stamp anchor's own
// tick gives the day it fills dayOffset days after it (negative: before it).
// anchor must be a day ticked by hand: a filled day filled nothing. Merely later
// than anchor is not enough, since another day's tick may fill the same days. A
// row filled before these stamps existed is never matched and stays.
func isFilledByTickOf(row models.DailyLog, anchor models.DailyLog, dayOffset int) bool {
	return anchor.AutoFilled != nil && !*anchor.AutoFilled &&
		isUntouchedFill(row, anchor.CreatedAt, filledByTickStamp(anchor.CreatedAt, dayOffset))
}

// isFilledWithStart is true for a bare row the onboarding fill wrote together
// with the logged start anchor: that one write gives all its rows one stamp.
func isFilledWithStart(row models.DailyLog, anchor models.DailyLog) bool {
	return anchor.CycleStart && isUntouchedFill(row, anchor.CreatedAt, anchor.CreatedAt)
}

func isUntouchedFill(row models.DailyLog, markedAt time.Time, stamp time.Time) bool {
	return !markedAt.IsZero() && row.AutoFilled != nil && *row.AutoFilled &&
		row.CreatedAt.Sub(stamp).Abs() <= filledByTickRounding &&
		IsAutoFilledPeriodCandidate(row)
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
	days, err := daysFilledByTick(anchor, dayStart, start, location, service.lockedDayReader(ctx, userID, location))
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
