package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

const auditAccountRefLocalKey = "audit_account_ref"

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

// auditAccountRefField is the field an `auth.*` event with no session carries,
// when the request named an account.
func auditAccountRefField(c fiber.Ctx, action string) (SecurityEventField, bool) {
	if !strings.HasPrefix(strings.TrimSpace(action), "auth.") {
		return SecurityEventField{}, false
	}
	ref, ok := c.Locals(auditAccountRefLocalKey).(string)
	if !ok || ref == "" {
		return SecurityEventField{}, false
	}
	return securityEventField("account_ref", ref), true
}
