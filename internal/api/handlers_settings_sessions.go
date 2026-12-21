package api

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Signed-in devices (ASVS V7.5.2): the owner lists the sessions of the account
// and ends one, or every other, without ending this device. Both mutations are
// re-authenticated with the current local password through the same budgeted
// check every password-gated settings action uses; an account with no local
// password confirms through the OIDC step-up in handlers_settings_sessions_stepup.go.
const (
	sessionRevokeAction       = "settings.session_revoke"
	sessionRevokeOthersAction = "settings.session_revoke_others"
)

// RevokeAuthSession ends one of the owner's other sessions
// (DELETE /api/v1/users/current/sessions/:id). The id is the registry hash the
// settings page lists, never the session id inside any cookie, and it is always
// combined with the session user's id: another owner's hash, an unknown one and
// one already ended all answer the same 404.
func (handler *Handler) RevokeAuthSession(c fiber.Ctx) error {
	reauth, spec, cause, valid := handler.validateSettingsActionPassword(c)
	if !valid {
		handler.logSecurityError(c, sessionRevokeAction, spec, cause)
		return handler.respondMappedError(c, spec)
	}
	committed, err := handler.applySessionRevoke(c, reauth.user.ID, sessionRevokeAction, strings.TrimSpace(c.Params("id")), false)
	if committed {
		reauth.resetBudget()
	}
	return err
}

// RevokeOtherAuthSessions ends every session of the owner except the one the
// request is made from (DELETE /api/v1/users/current/sessions).
func (handler *Handler) RevokeOtherAuthSessions(c fiber.Ctx) error {
	reauth, spec, cause, valid := handler.validateSettingsActionPassword(c)
	if !valid {
		handler.logSecurityError(c, sessionRevokeOthersAction, spec, cause)
		return handler.respondMappedError(c, spec)
	}
	committed, err := handler.applySessionRevoke(c, reauth.user.ID, sessionRevokeOthersAction, "", true)
	if committed {
		// Only a revocation that committed clears the budget.
		reauth.resetBudget()
	}
	return err
}

// applySessionRevoke ends what was named and answers the request. committed
// reports that the revocation was written, whatever answering it then did.
func (handler *Handler) applySessionRevoke(c fiber.Ctx, userID uint, action string, sessionHash string, others bool) (committed bool, _ error) {
	current, ok := currentAuthSession(c)
	if !ok || current == nil {
		// codecov:ignore:start -- the usersCurrent group carries AuthRequired, so a
		// resolved session always has its claims on the request.
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, action, spec)
		return false, handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	now := time.Now()
	flash := "session_revoked"
	var err error
	if others {
		flash = "sessions_revoked"
		_, err = handler.authService.RevokeOtherAuthSessions(c.Context(), userID, current.SessionID, now)
	} else {
		err = handler.authService.RevokeAuthSession(c.Context(), userID, sessionHash, current.SessionID, now)
	}
	if errors.Is(err, services.ErrAuthSessionNotFound) {
		spec := notFoundErrorSpec()
		handler.logSecurityError(c, action, spec)
		return false, handler.respondMappedError(c, spec)
	}
	if err != nil {
		spec := settingsInvalidInputErrorSpec()
		handler.logSecurityError(c, action, spec)
		return false, handler.respondMappedError(c, spec)
	}
	handler.logSecurityEvent(c, action, "revoked")
	return true, handler.answerSessionRevoked(c, flash)
}

func (handler *Handler) answerSessionRevoked(c fiber.Ctx, flash string) error {
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: flash})
	if isHTMX(c) {
		c.Set("HX-Redirect", "/settings")
		return c.SendStatus(fiber.StatusOK)
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}
