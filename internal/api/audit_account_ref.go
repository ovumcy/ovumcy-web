package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const auditAccountRefLocalKey = "audit_account_ref"

// auditAccountUnknown is the account_ref of an event in
// accountStatingAuthActions whose request resolved to no account. It cannot be
// taken for a reference, which is 16 hex characters.
const auditAccountUnknown = "unknown"

// accountStatingAuthActions are the sign-in steps whose request names no
// address of its own, so a line without a reference would not say whether the
// account was unknown or left out (ASVS V16.2.1).
var accountStatingAuthActions = map[string]bool{
	"auth.2fa":           true,
	"auth.oidc_callback": true,
	"auth.oidc_start":    true,
}

// noteAuditAccount remembers the keyed pseudonym of the login email a
// pre-session request names, so every `auth.*` security event that request
// emits carries `account_ref` (see emitSecurityEvent). It computes nothing when
// the audit stream is off: the value exists only on that stream, never on an
// always-on line.
func (handler *Handler) noteAuditAccount(c fiber.Ctx, normalizedEmail string) {
	if !handler.auditLogEnabled || strings.TrimSpace(normalizedEmail) == "" {
		return
	}
	ref, err := security.AuditAccountRef(handler.secretKey, normalizedEmail)
	if err != nil {
		return
	}
	c.Locals(auditAccountRefLocalKey, ref)
}

// noteAuditAccountByID is noteAuditAccount for a request that names its account
// by id, in a sealed grant. It reads the account for the reference alone, and
// only when the audit stream is on; an account it cannot read stays unknown.
func (handler *Handler) noteAuditAccountByID(c fiber.Ctx, userID uint) {
	if !handler.auditLogEnabled {
		return
	}
	user, found, err := handler.authService.FindByIDOptional(c.Context(), userID)
	if err != nil || !found {
		return
	}
	handler.noteAuditAccount(c, services.NormalizeAuthEmail(user.Email))
}

// auditAccountRefField is the field an `auth.*` event with no session carries,
// when the request named an account or the action states that none is known.
func auditAccountRefField(c fiber.Ctx, action string) (SecurityEventField, bool) {
	action = strings.TrimSpace(action)
	if !strings.HasPrefix(action, "auth.") {
		return SecurityEventField{}, false
	}
	if ref, ok := c.Locals(auditAccountRefLocalKey).(string); ok && ref != "" {
		return securityEventField("account_ref", ref), true
	}
	if accountStatingAuthActions[action] {
		return securityEventField("account_ref", auditAccountUnknown), true
	}
	return SecurityEventField{}, false
}
