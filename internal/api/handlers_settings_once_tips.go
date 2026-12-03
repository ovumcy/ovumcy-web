package api

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

type onceTipInput struct {
	Tip string `json:"tip" form:"tip"`
}

// MarkOnceTipShown records that the session's own account has been shown one
// once-tip, so no later page renders it as revealable. Unaudited, like the
// interface preferences: it is presentation state, not health data or a
// security posture change. Always 204 on success, the tip already marked
// included.
func (handler *Handler) MarkOnceTipShown(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.respondMappedError(c, unauthorizedErrorSpec()) // codecov:ignore -- OwnerOnly precedes this on the one route that mounts it
	}

	input := onceTipInput{}
	if err := c.Bind().Body(&input); err != nil {
		return handler.respondMappedError(c, settingsInvalidInputErrorSpec())
	}

	err := handler.settingsService.MarkOnceTipShown(c.Context(), user.ID, strings.TrimSpace(input.Tip))
	switch {
	case errors.Is(err, services.ErrUnknownOnceTip):
		return handler.respondMappedError(c, settingsInvalidInputErrorSpec())
	case err != nil:
		return handler.respondMappedError(c, ownerSessionRefusalOrSpec(err, settingsInterfaceUpdateErrorSpec()))
	}
	return c.SendStatus(fiber.StatusNoContent)
}
