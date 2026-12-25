package api

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var webhookSettingsMutation = healthMutationKind{action: "settings.webhook_update", target: "webhook_settings"}

// UpdateWebhookSettings persists an owner's webhook notification settings
// (issue #124): the enable toggle, the two per-kind notify toggles, and the
// WRITE-ONLY endpoint URL. The URL is a secret (it can embed an ntfy/Gotify
// token), so this handler treats it like a password field:
//
//   - it never renders the stored URL back (the settings page shows only
//     status + host);
//   - a blank URL means "leave the stored endpoint unchanged"; a distinct
//     remove affordance clears it;
//   - all validation, the keep/replace/remove decision, and encryption live in
//     WebhookSettingsService — the transport layer only parses and forwards;
//   - nothing about the URL is logged (the mutation audit records action +
//     outcome only, never the value).
//
// It is OwnerOnly + CSRF-protected at the route/middleware layer and scoped to
// the authenticated session's user id. It does not bump auth_session_version:
// a notification-preference change is not a security-posture change.
func (handler *Handler) UpdateWebhookSettings(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, webhookSettingsMutation, unauthorizedErrorSpec())
	}

	input, err := parseWebhookSettingsInput(c)
	if err != nil {
		return handler.failEgressMutation(c, webhookSettingsMutation, user, settingsInvalidInputErrorSpec(), egressResultWebhook, "")
	}

	form := services.WebhookSettingsFormUpdate{
		Enabled:         input.Enabled,
		NotifyPeriod:    input.NotifyPeriod,
		NotifyOvulation: input.NotifyOvulation,
		URL:             input.URL,
		// Trimmed as the service trims: a whitespace-only field is the blank
		// "keep" field, never a replacement that stores no endpoint.
		URLProvided: strings.TrimSpace(input.URL) != "",
		RemoveURL:   input.RemoveURL,
		Shown:       input.Shown,
	}
	sentLabels := handler.ownerSendsAReminderLabel(c, user)
	if err := handler.webhookSettingsSvc.SaveWebhookSettingsFromForm(c.Context(), user.ID, form); err != nil {
		// The typed URL is handed back only when the service refused it as a URL,
		// so the owner can correct it in place; any other refusal says nothing
		// about the field and echoes nothing. An address the scheme and port
		// policy refuses is a working one that may carry a token, so it is not
		// echoed either.
		draft := ""
		if errors.Is(err, services.ErrWebhookURLInvalid) {
			draft = input.URL
		}
		return handler.failEgressMutation(c, webhookSettingsMutation, user, mapSettingsWebhookSaveError(err), egressResultWebhook, draft)
	}

	status := services.SettingsWebhookUpdatedStatus
	handler.logMutationSuccess(c, webhookSettingsMutation, securityEventField("endpoint_change", webhookEndpointChange(user, form)))

	if acceptsJSON(c) {
		// The three flags come from a read issued after the write, never from the
		// request: the service normalises what it is asked to store (a removal
		// forces delivery off whatever `webhook_enabled` said), and an answer built
		// from the request reports a state the row does not hold. The read is the
		// one the browser path rebuilds its card from; the endpoint is not part of
		// what it hands back, so nothing new can leave through this answer.
		ledger, err := handler.settingsViewService.BuildSettingsEgressViewData(c.Context(), user)
		if err != nil {
			// The write has committed, so the honest answer is a failure rather than
			// a body built from the request.
			return handler.respondMappedError(c, settingsLoadErrorSpec())
		}
		return c.JSON(fiber.Map{
			"ok":               true,
			"status":           status,
			"webhook_enabled":  ledger.Webhook.Enabled,
			"notify_period":    ledger.Webhook.NotifyPeriod,
			"notify_ovulation": ledger.Webhook.NotifyOvulation,
		})
	}
	// The save is the fifth mutation on the egress card and answers like the
	// other four. It used to return a bare status toast, which was right while
	// the form targeted its own island; the card now replaces itself, so a toast
	// alone would swap the whole section -- states, controls and payload lists --
	// out of the page. Rebuilding from a read after the write is also what stops
	// the freshly saved endpoint being described by the state it had before.
	if sentLabels && !handler.ownerSendsAReminderLabel(c, user) {
		status = services.SettingsWebhookUpdatedLabelsOffStatus
	}
	return handler.respondEgressMutationHTML(c, user, egressResultWebhook, status)
}

// webhookEndpointChange names what a committed save did to the stored endpoint,
// for the audit line: `remove` (a withdrawal), `set` (a first endpoint),
// `replace` (a new one over a stored one) or `unchanged` (the toggles only).
// Whether an endpoint was stored is read from the account the request resolved
// — the ciphertext's presence only, never a value. The service applies the same
// precedence: a withdrawal outranks a typed URL.
func webhookEndpointChange(user *models.User, form services.WebhookSettingsFormUpdate) string {
	switch {
	case form.RemoveURL:
		return "remove"
	case form.URLProvided && strings.TrimSpace(form.URL) != "":
		if strings.TrimSpace(user.WebhookURL) != "" {
			return "replace"
		}
		return "set"
	default:
		return "unchanged"
	}
}

func parseWebhookSettingsInput(c fiber.Ctx) (webhookSettingsInput, error) {
	input := webhookSettingsInput{}
	if hasJSONBody(c) {
		if err := c.Bind().Body(&input); err != nil {
			return webhookSettingsInput{}, err
		}
		return input, nil
	}

	return webhookSettingsInput{
		Enabled:         services.ParseBoolLike(formBodyValue(c, "webhook_enabled")),
		URL:             formBodyValue(c, "webhook_url"),
		NotifyPeriod:    services.ParseBoolLike(formBodyValue(c, "webhook_notify_period")),
		NotifyOvulation: services.ParseBoolLike(formBodyValue(c, "webhook_notify_ovulation")),
		RemoveURL:       services.ParseBoolLike(formBodyValue(c, "webhook_remove_url")),
		Shown:           formBodyValue(c, "shown_webhook"),
	}, nil
}
