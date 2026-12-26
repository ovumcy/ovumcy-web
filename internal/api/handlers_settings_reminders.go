package api

import (
	"errors"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// The reminder lead window is the schedule on which cycle predictions are
// announced — the dashboard banner and, when a webhook is configured, the
// notification that leaves the host. Its 0–14 bound is the one
// NormalizeReminderLeadDays enforces for the operator CLI, and its neighbour
// (settings.webhook_update, target webhook_settings) is already in the
// health-data domain: the destination and the schedule are two halves of one
// answer, so tagging only the destination would leave the filter answering half
// the question.
var reminderSettingsMutation = healthMutationKind{action: "settings.reminders_update", target: "reminder_settings"}

// UpdateReminderSettings persists the authenticated owner's shared reminder
// lead window (users.reminder_lead_days, issue #123): how many days ahead the
// dashboard period/ovulation banner (and, when configured, the webhook
// reminder) surfaces.
//
// This is a dedicated state-mutating /api/v1 endpoint — chained behind
// handler.AuthRequired + handler.OwnerOnly and CSRF-protected by the global
// middleware (it is NOT in the CSRF exemption list). The submitted value is
// checked against the shared 0–14 bound in the service, which REFUSES an
// out-of-range value (the reminders form's own status island shows why)
// instead of clamping it. The write is scoped to
// the session user_id (user.ID from the sealed auth cookie), never an id from
// the request, and SaveReminderLeadDays skips the DB UPDATE when the value is
// unchanged. It deliberately does NOT bump auth_session_version — a
// reminder preference is not a change to the account's security posture.
func (handler *Handler) UpdateReminderSettings(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, reminderSettingsMutation, unauthorizedErrorSpec())
	}

	leadDays, shown, err := parseReminderLeadDays(c)
	if err != nil {
		return handler.failMutation(c, reminderSettingsMutation, settingsReminderLeadDaysInvalidErrorSpec())
	}

	changed := true
	if shown != nil {
		err = handler.settingsService.SaveShownReminderLeadDays(c.Context(), user.ID, *shown, leadDays)
	} else {
		changed, err = handler.settingsService.SaveReminderLeadDays(c.Context(), user.ID, user.ReminderLeadDays, leadDays)
	}
	if err != nil {
		if errors.Is(err, services.ErrReminderLeadDaysOutOfRange) {
			return handler.failMutation(c, reminderSettingsMutation, settingsReminderLeadDaysInvalidErrorSpec())
		}
		return handler.failMutation(c, reminderSettingsMutation, mapShownSettingsSaveError(err, settingsRemindersUpdateErrorSpec()))
	}
	if changed {
		user.ReminderLeadDays = leadDays
	}
	handler.logMutationSuccess(c, reminderSettingsMutation)

	status := services.SettingsReminderUpdatedStatus
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{
			"ok":                 true,
			"status":             status,
			"reminder_lead_days": user.ReminderLeadDays,
		})
	}
	if isHTMX(c) {
		return sendHTMLFragment(c, htmxSettingsSuccessMarkup(c, status, "Reminder settings updated."))
	}

	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: status})
	return redirectOrJSON(c, "/settings")
}

// parseReminderLeadDays returns the sent value and, when the caller says it,
// the one it was shown.
func parseReminderLeadDays(c fiber.Ctx) (int, *int, error) {
	if hasJSONBody(c) {
		input := reminderSettingsInput{}
		if err := c.Bind().Body(&input); err != nil {
			return 0, nil, err
		}
		if input.ReminderLeadDays == nil {
			return 0, nil, services.ErrReminderLeadDaysOutOfRange
		}
		return *input.ReminderLeadDays, input.BaseReminderLeadDays, nil
	}
	shown, ok := formBaseInt(c, "reminder_lead_days")
	if !ok {
		return 0, nil, services.ErrReminderLeadDaysOutOfRange
	}
	leadDays, err := strconv.Atoi(strings.TrimSpace(formBodyValue(c, "reminder_lead_days")))
	return leadDays, shown, err
}
