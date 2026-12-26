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

// settleTrackingSettings returns the columns a save with a base writes and the
// bundle the row holds once they are written.
func settleTrackingSettings(sent TrackingSettingsUpdate, stored models.User) (map[string]any, TrackingSettingsUpdate, error) {
	base := sent.Base
	settings := &shownSettings{columns: map[string]any{}}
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

	saved := sent
	saved.TrackBBT = settleShownColumn(settings, "track_bbt", base.TrackBBT, sent.TrackBBT, stored.TrackBBT)
	saved.TemperatureUnit = settleShownColumn(settings, "temperature_unit", baseUnit,
		NormalizeTemperatureUnit(sent.TemperatureUnit), NormalizeTemperatureUnit(stored.TemperatureUnit))
	saved.TrackCervicalMucus = settleShownColumn(settings, "track_cervical_mucus", base.TrackCervicalMucus, sent.TrackCervicalMucus, stored.TrackCervicalMucus)
	saved.TrackLHTest = settleShownColumn(settings, "track_lh_test", base.TrackLHTest, sent.TrackLHTest, stored.TrackLHTest)
	saved.TrackBBTDetails = settleShownColumn(settings, "track_bbt_details", base.TrackBBTDetails, sent.TrackBBTDetails, stored.TrackBBTDetails)
	saved.ShowHistoricalPhases = settleShownColumn(settings, "show_historical_phases", base.ShowHistoricalPhases, sent.ShowHistoricalPhases, stored.ShowHistoricalPhases)
	saved.WeekStartsOn = settleShownColumn(settings, "week_starts_on", baseWeekStart,
		NormalizeWeekStart(sent.WeekStartsOn), NormalizeWeekStart(stored.WeekStartsOn))

	// The three sections are settled as shown and stored as hidden.
	shown := &shownSettings{columns: map[string]any{}}
	saved.Visibility.ShowSexChip = settleShownColumn(shown, "hide_sex_chip", base.ShowSexChip, sent.Visibility.ShowSexChip, storedShown.ShowSexChip)
	saved.Visibility.ShowCycleFactors = settleShownColumn(shown, "hide_cycle_factors", base.ShowCycleFactors, sent.Visibility.ShowCycleFactors, storedShown.ShowCycleFactors)
	saved.Visibility.ShowNotesField = settleShownColumn(shown, "hide_notes_field", base.ShowNotesField, sent.Visibility.ShowNotesField, storedShown.ShowNotesField)
	hidden := saved.Visibility.HiddenColumns()
	for column, value := range map[string]bool{
		"hide_sex_chip":      hidden.HideSexChip,
		"hide_cycle_factors": hidden.HideCycleFactors,
		"hide_notes_field":   hidden.HideNotesField,
	} {
		if _, written := shown.columns[column]; written {
			settings.columns[column] = value
		}
	}
	if settings.err == nil {
		settings.err = shown.err
	}
	return settings.columns, saved, settings.err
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
