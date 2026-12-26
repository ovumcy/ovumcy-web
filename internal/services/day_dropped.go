package services

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ErrDayFieldHidden refuses a page write that states a new value for a field
// the account has hidden since the page was rendered: the save would keep the
// stored value and the writer would be told it was saved. Nothing is written.
var ErrDayFieldHidden = errors.New("day field hidden since the page was rendered")

// ErrCycleStartAnswerOutdated refuses a page write that answered yes to the
// cycle-start question when the day can no longer be marked by that answer: the
// cycle starts moved since the page asked. Nothing is written.
var ErrCycleStartAnswerOutdated = errors.New("cycle start answer no longer applies")

// PageHiddenDay is what a page write states for the fields an account can hide.
// The zero value states nothing.
type PageHiddenDay struct {
	Values DayEntryInput
	// Posted names the fields the request carries, hidden or not.
	Posted DayEntryFields
	// WholeDay marks a full write: it states a checkbox it does not carry too.
	WholeDay bool
	// Read is what the account showed when the request was read. A field hidden
	// then was left out of the write.
	Read TrackingVisibility
}

// losesValue reports whether the request states, for a field hidden when it was
// read or hidden under now, a value other than the stored one. A base check whose
// base is the written value itself asks exactly that.
func (hidden PageHiddenDay) losesValue(existing models.DailyLog, now TrackingVisibility) bool {
	posted := func(carried bool, hiddenAtRead bool, hiddenNow bool) bool {
		return carried && (hiddenAtRead || hiddenNow)
	}
	stated := func(carried bool, hiddenAtRead bool, hiddenNow bool) bool {
		return posted(carried, hiddenAtRead, hiddenNow) || (hidden.WholeDay && !hiddenAtRead && hiddenNow)
	}
	read := hidden.Read
	fields := DayEntryFields{
		SexActivity:     posted(hidden.Posted.SexActivity, read.SexChipHidden(), now.SexChipHidden()),
		BBT:             posted(hidden.Posted.BBT, read.BBTFieldHidden(), now.BBTFieldHidden()),
		BBTExcluded:     stated(hidden.Posted.BBTExcluded, read.BBTFieldHidden(), now.BBTFieldHidden()),
		BBTTime:         posted(hidden.Posted.BBTTime, read.BBTDetailsHidden(), now.BBTDetailsHidden()),
		BBTSite:         posted(hidden.Posted.BBTSite, read.BBTDetailsHidden(), now.BBTDetailsHidden()),
		NewThermometer:  stated(hidden.Posted.NewThermometer, read.BBTDetailsHidden(), now.BBTDetailsHidden()),
		CervicalMucus:   posted(hidden.Posted.CervicalMucus, read.CervicalMucusHidden(), now.CervicalMucusHidden()),
		MucusSensation:  posted(hidden.Posted.MucusSensation, read.CervicalMucusHidden(), now.CervicalMucusHidden()),
		MucusAppearance: posted(hidden.Posted.MucusAppearance, read.CervicalMucusHidden(), now.CervicalMucusHidden()),
		LHTest:          posted(hidden.Posted.LHTest, read.LHTestHidden(), now.LHTestHidden()),
		CycleFactorKeys: stated(hidden.Posted.CycleFactorKeys, read.CycleFactorsHidden(), now.CycleFactorsHidden()),
		Notes:           posted(hidden.Posted.Notes, read.NotesFieldHidden(), now.NotesFieldHidden()),
	}
	return dayEntryPatchConflicts(existing, hidden.Values, fields, DayEntryBase{Values: hidden.Values, Fields: fields})
}

// refuseHiddenDayFields holds a page write against the settings its transaction
// reads, so a field hidden after the request was read refuses it too.
func (service *DayService) refuseHiddenDayFields(ctx context.Context, userID uint, shown *PageDayShown, existing models.DailyLog) error {
	if shown == nil || (shown.Hidden.Posted == (DayEntryFields{}) && !shown.Hidden.WholeDay) {
		return nil
	}
	settings, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return ErrDayEntryLoadFailed
	}
	if shown.Hidden.losesValue(existing, TrackingVisibilityForUser(&settings)) {
		return ErrDayFieldHidden
	}
	return nil
}

// unshownDayValues names the stored values of a day that the account hides: a
// form rendered now leaves their fields out. A full write reads a field it does
// not carry as cleared, so once the field is shown again an older page's write
// would clear a value that page never had.
func unshownDayValues(user *models.User, entry models.DailyLog) []string {
	visibility := TrackingVisibilityForUser(user)
	hidden := DayEntryFields{
		SexActivity:     visibility.SexChipHidden(),
		BBT:             visibility.BBTFieldHidden(),
		BBTExcluded:     visibility.BBTFieldHidden(),
		BBTTime:         visibility.BBTDetailsHidden(),
		BBTSite:         visibility.BBTDetailsHidden(),
		NewThermometer:  visibility.BBTDetailsHidden(),
		CervicalMucus:   visibility.CervicalMucusHidden(),
		MucusSensation:  visibility.CervicalMucusHidden(),
		MucusAppearance: visibility.CervicalMucusHidden(),
		LHTest:          visibility.LHTestHidden(),
		CycleFactorKeys: visibility.CycleFactorsHidden(),
		Notes:           visibility.NotesFieldHidden(),
	}
	stored, empty := normalizedStoredDayEntry(entry), normalizedStoredDayEntry(models.DailyLog{})
	var names []string
	for _, field := range dayFields {
		if field.named(hidden) && !field.equal(stored, empty) {
			names = append(names, field.name)
		}
	}
	return names
}

// hiddenDayKinds groups the fields unshownDayValues names into the kinds a
// person knows them by, in the order the delete question lists them.
var hiddenDayKinds = []struct {
	kind   string
	fields []string
}{
	{"sex_activity", []string{"sex_activity"}},
	{"bbt", []string{"bbt", "bbt_excluded"}},
	{"bbt_details", []string{"bbt_time", "bbt_site", "new_thermometer"}},
	{"cervical_mucus", []string{"cervical_mucus", "mucus_sensation", "mucus_appearance"}},
	{"lh_test", []string{"lh_test"}},
	{"cycle_factors", []string{"cycle_factor_keys"}},
	{"notes", []string{"notes"}},
}

// HiddenDayKinds names the kinds of data stored on a day that the account hides,
// never a value: a form of that day leaves them out, and a delete takes them
// along. entry is the day's own row, read with its note.
func HiddenDayKinds(user *models.User, entry models.DailyLog) []string {
	unshown := unshownDayValues(user, entry)
	var kinds []string
	for _, group := range hiddenDayKinds {
		if slices.ContainsFunc(group.fields, func(field string) bool { return slices.Contains(unshown, field) }) {
			kinds = append(kinds, group.kind)
		}
	}
	return kinds
}

// applyCycleStartAnswer carries out the yes of the cycle-start question. A page
// whose yes left the day unmarked is refused; a day that already is a cycle start
// is the answer carried out. Any other caller keeps the saved day and reads from
// it that the mark was left out.
func (service *DayService) applyCycleStartAnswer(ctx context.Context, userID uint, written DayEntryInput, entry models.DailyLog, dayStart time.Time, now time.Time, location *time.Location) (models.DailyLog, error) {
	entry, err := service.applyConfirmedCycleStart(ctx, userID, entry, dayStart, now, location)
	if err != nil {
		return models.DailyLog{}, err
	}
	if written.CycleStartAskedOnPage && !entry.CycleStart {
		return models.DailyLog{}, ErrCycleStartAnswerOutdated
	}
	return entry, nil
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
