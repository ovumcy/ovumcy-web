package api

import (
	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var trackingSettingsMutation = healthMutationKind{action: "settings.tracking_update", target: "tracking_settings"}

func (handler *Handler) UpdateTrackingSettings(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, trackingSettingsMutation, unauthorizedErrorSpec())
	}

	update, err := parseTrackingSettingsInput(c)
	if err != nil || !services.IsRecognisedTemperatureUnit(update.TemperatureUnit) {
		return handler.failMutation(c, trackingSettingsMutation, settingsInvalidInputErrorSpec())
	}

	// From here `update` is what the row holds, which the answer echoes.
	update, err = handler.settingsService.SaveTrackingSettings(c.Context(), user.ID, update)
	if err != nil {
		return handler.failMutation(c, trackingSettingsMutation, mapShownSettingsSaveError(err, settingsTrackingUpdateErrorSpec()))
	}

	handler.settingsService.ApplyTrackingSettings(user, update)
	status := services.SettingsTrackingUpdatedStatus
	handler.logMutationSuccess(c, trackingSettingsMutation)

	if acceptsJSON(c) {
		// The v1 response echoes the published (inverted) keys; the values come
		// from the services conversion point, never from a negation here.
		hidden := update.Visibility.HiddenColumns()
		return c.JSON(fiber.Map{
			"ok":                     true,
			"status":                 status,
			"track_bbt":              update.TrackBBT,
			"temperature_unit":       services.NormalizeTemperatureUnit(update.TemperatureUnit),
			"track_cervical_mucus":   update.TrackCervicalMucus,
			"track_lh_test":          update.TrackLHTest,
			"track_bbt_details":      update.TrackBBTDetails,
			"hide_sex_chip":          hidden.HideSexChip,
			"hide_cycle_factors":     hidden.HideCycleFactors,
			"hide_notes_field":       hidden.HideNotesField,
			"show_historical_phases": update.ShowHistoricalPhases,
			"week_starts_on":         services.NormalizeWeekStart(update.WeekStartsOn),
		})
	}
	if isHTMX(c) {
		return sendHTMLFragment(c, htmxSettingsSuccessMarkup(c, status, "Tracking settings updated successfully."))
	}

	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: status})
	return redirectOrJSON(c, "/settings")
}

// parseTrackingSettingsInput reads the save in whichever vocabulary its client
// speaks and returns the positive service update.
//
// The published v1 JSON body keeps the inverted hide_* keys (renaming one is a
// breaking change) and is mapped through the services conversion point. The
// settings form — where the mixed polarity was a usability defect — posts the
// positive show_* fields the toggles are now labelled with, so a checked box
// means "visible" on every row and no second negation stands between the label
// and the column.
func parseTrackingSettingsInput(c fiber.Ctx) (services.TrackingSettingsUpdate, error) {
	if hasJSONBody(c) {
		input := trackingSettingsInput{}
		if err := c.Bind().Body(&input); err != nil {
			return services.TrackingSettingsUpdate{}, err
		}
		return services.TrackingSettingsUpdate{
			TrackBBT:           input.TrackBBT,
			TemperatureUnit:    input.TemperatureUnit,
			TrackCervicalMucus: input.TrackCervicalMucus,
			TrackLHTest:        input.TrackLHTest,
			TrackBBTDetails:    input.TrackBBTDetails,
			Visibility: services.TrackingVisibilityFromHiddenColumns(services.TrackingHiddenColumns{
				HideSexChip:      input.HideSexChip,
				HideCycleFactors: input.HideCycleFactors,
				HideNotesField:   input.HideNotesField,
			}),
			ShowHistoricalPhases: input.ShowHistoricalPhases,
			WeekStartsOn:         input.WeekStartsOn,
			Base: services.TrackingSettingsBase{
				TrackBBT:             input.BaseTrackBBT,
				TemperatureUnit:      input.BaseTemperatureUnit,
				TrackCervicalMucus:   input.BaseTrackCervicalMucus,
				TrackLHTest:          input.BaseTrackLHTest,
				TrackBBTDetails:      input.BaseTrackBBTDetails,
				ShowSexChip:          services.ShownFromHidden(input.BaseHideSexChip),
				ShowCycleFactors:     services.ShownFromHidden(input.BaseHideCycleFactors),
				ShowNotesField:       services.ShownFromHidden(input.BaseHideNotesField),
				ShowHistoricalPhases: input.BaseShowHistoricalPhases,
				WeekStartsOn:         input.BaseWeekStartsOn,
			},
		}, nil
	}

	return services.TrackingSettingsUpdate{
		Base: services.TrackingSettingsBase{
			TrackBBT:             formBaseBool(c, "track_bbt"),
			TemperatureUnit:      formBase(c, "temperature_unit"),
			TrackCervicalMucus:   formBaseBool(c, "track_cervical_mucus"),
			TrackLHTest:          formBaseBool(c, "track_lh_test"),
			TrackBBTDetails:      formBaseBool(c, "track_bbt_details"),
			ShowSexChip:          formBaseBool(c, "show_sex_chip"),
			ShowCycleFactors:     formBaseBool(c, "show_cycle_factors"),
			ShowNotesField:       formBaseBool(c, "show_notes_field"),
			ShowHistoricalPhases: formBaseBool(c, "show_historical_phases"),
			WeekStartsOn:         formBase(c, "week_starts_on"),
		},
		TrackBBT:           services.ParseBoolLike(formBodyValue(c, "track_bbt")),
		TemperatureUnit:    formBodyValue(c, "temperature_unit"),
		TrackCervicalMucus: services.ParseBoolLike(formBodyValue(c, "track_cervical_mucus")),
		TrackLHTest:        services.ParseBoolLike(formBodyValue(c, "track_lh_test")),
		TrackBBTDetails:    services.ParseBoolLike(formBodyValue(c, "track_bbt_details")),
		Visibility: services.TrackingVisibility{
			ShowSexChip:      services.ParseBoolLike(formBodyValue(c, "show_sex_chip")),
			ShowCycleFactors: services.ParseBoolLike(formBodyValue(c, "show_cycle_factors")),
			ShowNotesField:   services.ParseBoolLike(formBodyValue(c, "show_notes_field")),
		},
		ShowHistoricalPhases: services.ParseBoolLike(formBodyValue(c, "show_historical_phases")),
		WeekStartsOn:         formBodyValue(c, "week_starts_on"),
	}, nil
}
