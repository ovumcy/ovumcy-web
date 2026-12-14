package api

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var webhookTestMutation = healthMutationKind{action: "settings.webhook_test", target: "webhook"}

// webhookTestNotDeliveredErrorKey is the no-JavaScript answer for a test the
// endpoint did not take. The reason itself rides the HTMX and JSON answers.
const webhookTestNotDeliveredErrorKey = "webhook test not delivered"

func webhookTestUnavailableErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "webhook test unavailable")
}

func webhookTestRateLimitedErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "webhook test rate limited")
}

func webhookTestFailedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to send webhook test")
}

func mapWebhookTestError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrWebhookTestUnavailable):
		return webhookTestUnavailableErrorSpec()
	case errors.Is(err, services.ErrWebhookTestRateLimited):
		return webhookTestRateLimitedErrorSpec()
	}
	return webhookTestFailedErrorSpec()
}

// SendWebhookTestMessage sends the fixed test message to the session owner's
// STORED endpoint (WEB-613). The request carries no destination and no payload:
// the body is read for nothing but the CSRF token and the form-account binding
// the route middleware checks. OwnerOnly + CSRF at the route layer.
func (handler *Handler) SendWebhookTestMessage(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, webhookTestMutation, unauthorizedErrorSpec())
	}

	outcome, err := handler.webhookTestSvc.Send(c.Context(), user.ID, time.Now())
	if err != nil {
		return handler.failEgressMutation(c, webhookTestMutation, user, mapWebhookTestError(err), egressResultWebhook, "")
	}
	handler.logMutationSuccess(c, webhookTestMutation)

	if acceptsJSON(c) {
		answer := fiber.Map{"ok": true, "delivered": outcome.Delivered}
		if !outcome.Delivered {
			answer["reason"] = string(outcome.Reason)
		}
		return c.JSON(answer)
	}
	if isHTMX(c) {
		status := ""
		if outcome.Delivered {
			status = services.SettingsWebhookTestDeliveredStatus
		}
		data, err := handler.buildSettingsEgressBlockData(c, user, egressResultWebhook, status)
		if err != nil {
			return handler.respondMappedError(c, settingsLoadErrorSpec())
		}
		if !outcome.Delivered {
			data["EgressErrorKey"] = egressErrorMessageKey(webhookTestNotDeliveredErrorKey)
			data["EgressTestReasonKey"] = egressWebhookFailureReasonMessageKey(outcome.Reason)
		}
		c.Status(fiber.StatusOK)
		return handler.renderPartial(c, "settings_egress_section", data)
	}
	if outcome.Delivered {
		handler.setFlashCookie(c, FlashPayload{SettingsSuccess: services.SettingsWebhookTestDeliveredStatus})
	} else {
		handler.setFlashCookie(c, FlashPayload{SettingsError: webhookTestNotDeliveredErrorKey})
	}
	return redirectOrJSON(c, "/settings")
}
