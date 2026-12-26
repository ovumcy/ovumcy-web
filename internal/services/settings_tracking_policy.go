package services

import "github.com/ovumcy/ovumcy-web/internal/models"

// TrackingSettingsUpdate is the tracking-settings save in the positive
// vocabulary: Visibility carries the three section toggles as "shown", and the
// stored inversion is applied once, in tracking_visibility.go.
type TrackingSettingsUpdate struct {
	TrackBBT             bool
	TemperatureUnit      string
	TrackCervicalMucus   bool
	TrackLHTest          bool
	TrackBBTDetails      bool
	Visibility           TrackingVisibility
	ShowHistoricalPhases bool
	WeekStartsOn         string
	// Base is what the page showed; the zero value writes the whole bundle.
	Base TrackingSettingsBase
}

// TrackingSettingsBase is what a tracking form was rendered with, member by
// member, in the same positive vocabulary; a nil member was not said.
type TrackingSettingsBase struct {
	TrackBBT             *bool
	TemperatureUnit      *string
	TrackCervicalMucus   *bool
	TrackLHTest          *bool
	TrackBBTDetails      *bool
	ShowSexChip          *bool
	ShowCycleFactors     *bool
	ShowNotesField       *bool
	ShowHistoricalPhases *bool
	WeekStartsOn         *string
}

// trackingSettingsWritten says which columns a tracking save writes.
type trackingSettingsWritten struct {
	TrackBBT             bool
	TemperatureUnit      bool
	TrackCervicalMucus   bool
	TrackLHTest          bool
	TrackBBTDetails      bool
	SexChip              bool
	CycleFactors         bool
	NotesField           bool
	ShowHistoricalPhases bool
	WeekStartsOn         bool
}

// settleTrackingSettings returns which columns a save with a base writes and
// the bundle the row holds once they are written.
func settleTrackingSettings(sent TrackingSettingsUpdate, stored models.User) (trackingSettingsWritten, TrackingSettingsUpdate, error) {
	base := sent.Base
	storedShown := TrackingVisibilityFromHiddenColumns(TrackingHiddenColumns{
		HideSexChip:      stored.HideSexChip,
		HideCycleFactors: stored.HideCycleFactors,
		HideNotesField:   stored.HideNotesField,
	})
	var baseUnit, baseWeekStart *string
	if base.TemperatureUnit != nil {
		unit := NormalizeTemperatureUnit(*base.TemperatureUnit)
		baseUnit = &unit
	}
	if base.WeekStartsOn != nil {
		weekStart := NormalizeWeekStart(*base.WeekStartsOn)
		baseWeekStart = &weekStart
	}

	var written trackingSettingsWritten
	var refused error
	saved := sent
	saved.TrackBBT = settleShownMember(&written.TrackBBT, &refused, base.TrackBBT, sent.TrackBBT, stored.TrackBBT)
	saved.TemperatureUnit = settleShownMember(&written.TemperatureUnit, &refused, baseUnit,
		NormalizeTemperatureUnit(sent.TemperatureUnit), NormalizeTemperatureUnit(stored.TemperatureUnit))
	saved.TrackCervicalMucus = settleShownMember(&written.TrackCervicalMucus, &refused, base.TrackCervicalMucus, sent.TrackCervicalMucus, stored.TrackCervicalMucus)
	saved.TrackLHTest = settleShownMember(&written.TrackLHTest, &refused, base.TrackLHTest, sent.TrackLHTest, stored.TrackLHTest)
	saved.TrackBBTDetails = settleShownMember(&written.TrackBBTDetails, &refused, base.TrackBBTDetails, sent.TrackBBTDetails, stored.TrackBBTDetails)
	saved.Visibility.ShowSexChip = settleShownMember(&written.SexChip, &refused, base.ShowSexChip, sent.Visibility.ShowSexChip, storedShown.ShowSexChip)
	saved.Visibility.ShowCycleFactors = settleShownMember(&written.CycleFactors, &refused, base.ShowCycleFactors, sent.Visibility.ShowCycleFactors, storedShown.ShowCycleFactors)
	saved.Visibility.ShowNotesField = settleShownMember(&written.NotesField, &refused, base.ShowNotesField, sent.Visibility.ShowNotesField, storedShown.ShowNotesField)
	saved.ShowHistoricalPhases = settleShownMember(&written.ShowHistoricalPhases, &refused, base.ShowHistoricalPhases, sent.ShowHistoricalPhases, stored.ShowHistoricalPhases)
	saved.WeekStartsOn = settleShownMember(&written.WeekStartsOn, &refused, baseWeekStart,
		NormalizeWeekStart(sent.WeekStartsOn), NormalizeWeekStart(stored.WeekStartsOn))
	return written, saved, refused
}

func (service *SettingsService) ApplyTrackingSettings(user *models.User, update TrackingSettingsUpdate) {
	if user == nil {
		return
	}
	user.TrackBBT = update.TrackBBT
	user.TemperatureUnit = NormalizeTemperatureUnit(update.TemperatureUnit)
	user.TrackCervicalMucus = update.TrackCervicalMucus
	user.TrackLHTest = update.TrackLHTest
	user.TrackBBTDetails = update.TrackBBTDetails
	update.Visibility.ApplyToUser(user)
	user.ShowHistoricalPhases = update.ShowHistoricalPhases
	user.WeekStartsOn = NormalizeWeekStart(update.WeekStartsOn)
}

// SettingsTrackingUpdatedStatus is the flash status emitted after a
// successful tracking-settings save (always the same outcome).
const SettingsTrackingUpdatedStatus = "tracking_updated"
