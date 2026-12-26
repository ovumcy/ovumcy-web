package api

import (
	"github.com/gofiber/fiber/v3"
)

// The display name is account identity, not health data: it is not an
// observation, and nothing in the cycle math reads it. So this mutation is
// audited — an attacker renaming the account is exactly what an incident review
// looks for — but deliberately NOT under domain="health_data", because that
// filter's promise is that it selects the actions which changed the cycle
// record. Tagging a rename as health data would answer that question wrongly in
// the safe direction, which is still wrongly.
var profileSettingsMutation = accountMutationKind{action: "settings.profile_update", target: "profile"}

func (handler *Handler) UpdateProfile(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failAccountMutation(c, profileSettingsMutation, unauthorizedErrorSpec())
	}

	input := profileSettingsInput{}
	if err := c.Bind().Body(&input); err != nil {
		return handler.failAccountMutation(c, profileSettingsMutation, settingsValidationErrorSpec("invalid profile input"))
	}
	displayName, err := handler.settingsService.NormalizeDisplayName(input.DisplayName)
	if err != nil {
		return handler.failAccountMutation(c, profileSettingsMutation, mapSettingsProfileNormalizeError(err))
	}

	base := input.BaseDisplayName
	if !hasJSONBody(c) {
		base = formBase(c, "display_name")
	}
	if base == nil {
		err = handler.settingsService.UpdateDisplayName(c.Context(), user.ID, displayName)
	} else {
		err = handler.settingsService.SaveShownDisplayName(c.Context(), user.ID, *base, displayName)
	}
	if err != nil {
		return handler.failAccountMutation(c, profileSettingsMutation, mapShownSettingsSaveError(err, settingsProfileUpdateErrorSpec()))
	}

	status := handler.settingsService.ResolveProfileUpdateStatus(user.DisplayName, displayName)
	// The submitted name never reaches the audit line — the kind carries a fixed
	// target, so the event records that the profile changed, not to what.
	handler.logAccountMutationSuccess(c, profileSettingsMutation)

	if acceptsJSON(c) {
		return c.JSON(fiber.Map{
			"ok":           true,
			"display_name": displayName,
			"status":       status,
		})
	}
	if isHTMX(c) {
		return sendHTMLFragment(c, htmxSettingsSuccessMarkup(c, status, "Profile updated successfully."))
	}
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: status})
	return redirectOrJSON(c, "/settings")
}
