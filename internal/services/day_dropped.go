package services

import (
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ErrDayFieldHidden refuses a page write that states a new value for a field
// the account has hidden since the page was rendered: the save would keep the
// stored value and the writer would be told it was saved. Nothing is written.
var ErrDayFieldHidden = errors.New("day field hidden since the page was rendered")

// PageHiddenDay is what a page write states for fields the account now hides.
// The zero value states nothing.
type PageHiddenDay struct {
	Values DayEntryInput
	Fields DayEntryFields
}

// changes reports whether a stated hidden value differs from the stored one. A
// base check whose base is the written value itself asks exactly that.
func (hidden PageHiddenDay) changes(existing models.DailyLog) bool {
	return dayEntryPatchConflicts(existing, hidden.Values, hidden.Fields, DayEntryBase{Values: hidden.Values, Fields: hidden.Fields})
}

// dayEntryDropsDependent reports whether a partial write states a value that
// normalising removed because the day it merges onto no longer has its parent
// (the period, or the temperature reading), and does not state that parent
// itself. Written equals stored there, so the base check sees no conflict and
// the writer would be told the value was saved.
func dayEntryDropsDependent(patch DayEntryInput, written DayEntryInput, fields DayEntryFields) bool {
	if !fields.IsPeriod && !written.IsPeriod &&
		((fields.Flow && NormalizeDayFlow(patch.Flow) != models.FlowNone) || patch.ConfirmCycleStart) {
		return true
	}
	return !fields.BBT && written.BBT == nil &&
		((fields.BBTExcluded && patch.BBTExcluded) ||
			(fields.BBTTime && patch.BBTTimeMinutes != nil) ||
			(fields.BBTSite && NormalizeDayBBTSite(patch.BBTSite) != "") ||
			(fields.NewThermometer && patch.NewThermometer))
}
