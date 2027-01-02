package services

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var (
	// ErrDayPeriodOffChanged refuses an un-tick of the period whose reach, or
	// whose day's cycle-start mark, is no longer what the page showed: the
	// owner answered another question, or none. Nothing is written.
	ErrDayPeriodOffChanged = errors.New("what un-ticking the period does changed")
	// ErrDayDeleteChanged refuses a delete of a day holding something the page
	// that asked for it did not show. Nothing is deleted.
	ErrDayDeleteChanged = errors.New("day changed before delete")
)

// DayShown is the fingerprint of one day as a form showed it, in four parts,
// each judged by the writes that would lose what it covers.
type DayShown struct {
	// Content covers everything a delete or a full write replaces: every field
	// of the row, its cycle-start mark, which of its values the account hides,
	// and whether the stored onboarding start is on this date.
	Content string
	// PeriodOff covers what un-ticking the period would do: the question the
	// form asks (PeriodOffEffect), the day's mark and the stored start.
	PeriodOff string
	// Details covers the temperature's measurement details and the owner's
	// exclusion of the reading, which clearing it drops.
	Details string
	// Delete covers what deleting the day removes past it: the earlier days its
	// tick filled (PeriodOffEffect.TakenBackDays).
	Delete string
}

const dayShownSeparator = "."

// String is the form the pages carry.
func (shown DayShown) String() string {
	return shown.Content + dayShownSeparator + shown.PeriodOff + dayShownSeparator + shown.Details + dayShownSeparator + shown.Delete
}

// parseDayShown reads a sent fingerprint. A value that is not four parts is
// kept as a content that matches nothing, so a damaged field refuses rather
// than switching the check off.
func parseDayShown(sent string) DayShown {
	parts := strings.Split(sent, dayShownSeparator)
	if len(parts) != 4 {
		return DayShown{Content: sent, PeriodOff: sent, Details: sent, Delete: sent}
	}
	return DayShown{Content: parts[0], PeriodOff: parts[1], Details: parts[2], Delete: parts[3]}
}

// DayShownFor fingerprints day as a form rendered over logs shows it. The
// render and the write that checks it both call this, so they cannot disagree
// about what was shown. user supplies the stored start and the auto-fill
// settings; day is the owner's calendar day. entry is that day's own row, read
// with its note: the history in logs comes without note text.
func DayShownFor(user *models.User, logs []models.DailyLog, entry models.DailyLog, day time.Time, now time.Time, location *time.Location) DayShown {
	if location == nil {
		location = time.UTC
	}
	dayKey := CalendarDayKey(day)
	// A day with no row may arrive with the form's own tick on it.
	if entry.ID == 0 {
		entry = models.DailyLog{}
	}
	startOnDay := user != nil && user.LastPeriodStart != nil && !user.LastPeriodStart.IsZero() &&
		CalendarDayKey(dateOnly(*user.LastPeriodStart)) == dayKey
	effect := periodOffEffectFor(user, logs, day, now, location)

	return DayShown{
		Content: ShownDigest(struct {
			Fields      DayEntryInput
			CycleStart  bool
			IsUncertain bool
			StartOnDay  bool
			Unshown     []string
		}{dayShownFields(normalizedStoredDayEntry(entry)), entry.CycleStart, entry.IsUncertain, startOnDay, unshownDayValues(user, entry)}),
		PeriodOff: ShownDigest(struct {
			CycleStart      bool
			IsUncertain     bool
			StartOnDay      bool
			ClearedDays     int
			TakenBackDays   int
			MovesCycleStart bool
		}{entry.CycleStart, entry.IsUncertain, startOnDay, effect.ClearedDays, effect.TakenBackDays, effect.MovesCycleStart}),
		Details: ShownDigest(struct {
			Details  dayBBTDetails
			Excluded bool
		}{storedDayBBTDetails(entry), entry.BBTExcluded}),
		Delete: ShownDigest(effect.TakenBackDays),
	}
}

// dayShownFields puts a day's fields into one spelling: a symptom selection is
// a set, and a mood-less empty list is the same as a missing one.
func dayShownFields(fields DayEntryInput) DayEntryInput {
	fields.SymptomIDs = append([]uint{}, fields.SymptomIDs...)
	slices.Sort(fields.SymptomIDs)
	fields.CycleFactorKeys = append([]string{}, fields.CycleFactorKeys...)
	return fields
}

// PageDayShown is the fingerprint one day write or delete carries, and what the
// page should hold afterwards.
type PageDayShown struct {
	// Sent is what the request carried, empty when it carried none.
	Sent string
	// Next is set by the write: the fingerprint the page holds from now on.
	// Empty when the page keeps the one it has, because it did not show the day
	// this write replaced, or the request sent none.
	Next string
	// Hidden is what the request states for the fields an account can hide.
	Hidden PageHiddenDay
	// Symptoms is the name the page showed each symptom under (SymptomNameShown).
	Symptoms map[uint]string
	// Renamed is set by a write refused with ErrDaySymptomRenamed: every symptom
	// it changes whose name is not the one the page showed.
	Renamed []uint
}

// dayShownNow fingerprints the day as this transaction holds it.
func (service *DayService) dayShownNow(ctx context.Context, userID uint, day time.Time, now time.Time, location *time.Location) (DayShown, error) {
	settings, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return DayShown{}, ErrDayEntryLoadFailed
	}
	start, err := service.storedStart(ctx, userID)
	if err != nil {
		return DayShown{}, ErrDayEntryLoadFailed
	}
	settings.LastPeriodStart = start
	// day is the write's key, a UTC midnight: read as an instant in a zone west
	// of UTC it names the day before.
	day = CalendarDay(day, location)
	dayStart, dayEnd := DayRange(day, location)
	entry, found, err := service.logs.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
	if err != nil {
		return DayShown{}, ErrDayEntryLoadFailed
	}
	// The rest of the history says only what un-ticking the period would reach,
	// so a day without one is fingerprinted from its own row: a save runs this
	// twice while it holds the database's write lock.
	var logs []models.DailyLog
	if hasPeriodToUntick(&settings, entry, found, day, now, location) {
		if logs, err = service.logs.ListByUser(ctx, userID); err != nil {
			return DayShown{}, ErrDayEntryLoadFailed
		}
	} else if found {
		logs = []models.DailyLog{entry}
	}
	return DayShownFor(&settings, logs, entry, day, now, location), nil
}
