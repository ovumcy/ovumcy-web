package api

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Signed-in devices on an account that has no local password.
//
// Ending a device costs a fresh re-authentication; for an owner provisioned
// through OIDC the credential lives at the provider, so the same step-up
// primitive that gates erasure stands in for the password prompt. An account
// that HAS a local password never reaches this flow — its gate stays the
// password — and the refusals below keep that true.
const sessionRevokeStepupAction = "settings.session_revoke.step_up"

var sessionRevokeStepupMutation = accountMutationKind{action: sessionRevokeStepupAction, target: "session"}

// sessionRevokeStepupInput is the form of the start request: which session (a
// registry hash) or "others".
type sessionRevokeStepupInput struct {
	Target string `form:"target" json:"target"`
}

// StartSessionRevokeStepupReauth begins the step-up that authorizes ending one
// device, or every other device (POST /api/v1/users/current/sessions/step-up).
func (handler *Handler) StartSessionRevokeStepupReauth(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		// codecov:ignore:start -- the usersCurrent group carries AuthRequired.
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	// The no-downgrade gate: a password-holding account confirms with it.
	if user.LocalAuthEnabled {
		spec := settingsInvalidInputErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.respondMappedError(c, spec)
	}
	if handler.oidcService == nil || !handler.oidcService.Enabled() {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.respondMappedError(c, spec)
	}
	input := sessionRevokeStepupInput{}
	if err := bindRequestBody(c, &input); err != nil || strings.TrimSpace(input.Target) == "" {
		spec := settingsInvalidInputErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.respondMappedError(c, spec)
	}

	state, err := newOIDCSessionRevokeStepupState(time.Now(), user.ID, strings.TrimSpace(input.Target))
	if err != nil {
		// codecov:ignore:start -- defensive: state minting fails only on a crypto/rand error
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	if err := handler.setOIDCStepupCookie(c, state); err != nil {
		// codecov:ignore:start -- boot refuses OIDC_ENABLED=true without COOKIE_SECURE=true.
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	handler.clearOIDCStateCookie(c)

	ctx, cancel := oidcRequestContext(c)
	defer cancel()
	authURL, err := handler.oidcService.StartReauth(ctx, state.State, state.Nonce, state.CodeVerifier)
	if err != nil {
		handler.clearOIDCStepupCookie(c)
		spec := mapSettingsOIDCError(err)
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.respondMappedError(c, spec)
	}
	handler.logSecurityEvent(c, sessionRevokeStepupAction, "redirect_issued")
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true, "redirect_url": authURL})
	}
	return respondOIDCSameOriginHandoff(c, authURL)
}

// completeSessionRevokeStepup runs the callback leg: it resolves the session the
// step-up was started from, requires it to be the same account, proves the fresh
// provider authentication and then ends what the sealed state named.
func (handler *Handler) completeSessionRevokeStepup(c fiber.Ctx, state oidcStepupState, exchange oidcCallbackExchange) error {
	user, err := handler.authenticateRequest(c)
	if errors.Is(err, services.ErrAuthSessionLookupFailed) {
		return handler.redirectSettingsRefusal(c, settingsSessionFaultErrorSpec())
	}
	if err != nil || user == nil || user.ID != state.UserID {
		spec := settingsOIDCReauthMismatchErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	if handler.totpSetupRequired(user) {
		spec := totpSetupRequiredErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	if user.LocalAuthEnabled {
		spec := settingsErasureNeedsAccountPasswordErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	if exchange.Error != "" {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	ctx, cancel := oidcRequestContext(c)
	defer cancel()
	if err := handler.validateLocalPasswordSetupReauth(ctx, exchange.Code, state.CodeVerifier, state.Nonce, user.ID, time.Now()); err != nil {
		spec := mapLocalPasswordSetupReauthError(err)
		handler.logSecurityError(c, sessionRevokeStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	handler.logSecurityEvent(c, sessionRevokeStepupAction, "success")

	flash := "session_revoked"
	var spec APIErrorSpec
	var outcome sessionRevokeOutcome
	if state.SessionTarget == oidcStepupSessionTargetOthers {
		flash = "sessions_revoked"
		spec, outcome = handler.endOtherDevices(c, user)
	} else {
		spec, outcome = handler.endOneDevice(c, user, state.SessionTarget)
	}
	switch outcome {
	case sessionRevokeRefusedSessionOver, sessionRevokeAppliedSignedOut:
		return handler.redirectSignedOutRefusal(c, spec)
	case sessionRevokeRefused:
		return handler.redirectSettingsRefusal(c, spec)
	}
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: flash})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}
