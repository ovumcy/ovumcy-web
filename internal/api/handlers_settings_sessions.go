package api

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Signed-in devices (ASVS V7.5.2): the owner lists the sessions of the account
// and ends one, or every other, without ending this device. Both mutations are
// re-authenticated with the current local password through the same budgeted
// check every password-gated settings action uses; an account with no local
// password confirms through the OIDC step-up in handlers_settings_sessions_stepup.go.
var (
	sessionRevokeMutation       = accountMutationKind{action: "settings.session_revoke", target: "session"}
	sessionRevokeOthersMutation = accountMutationKind{action: "settings.session_revoke_others", target: "session"}
)

// sessionRevokeOutcome is the verdict of endOneDevice and endOtherDevices, typed
// for the same reason as clearDataOutcome.
type sessionRevokeOutcome int

const (
	sessionRevokeApplied sessionRevokeOutcome = iota
	// sessionRevokeRefused: the request ended nothing and touched no cookie.
	sessionRevokeRefused
	// sessionRevokeRefusedSessionOver: the same, because the session the request
	// came with was replaced or ended while it ran. The provider callback goes to
	// the sign-in page with it, which knows whether the browser holds a newer one.
	sessionRevokeRefusedSessionOver
	// sessionRevokeAppliedSignedOut: every other session was ended but this
	// device's could not be re-issued, so its cookie is cleared too.
	sessionRevokeAppliedSignedOut
)

// RevokeAuthSession ends one of the owner's other sessions
// (DELETE /api/v1/users/current/sessions/:id). The id is the registry hash the
// settings page lists, never the session id inside any cookie, and it is always
// combined with the session user's id: another owner's hash, an unknown one and
// one already ended all answer the same 404.
func (handler *Handler) RevokeAuthSession(c fiber.Ctx) error {
	return handler.revokeSessionsWithPassword(c, sessionRevokeMutation, "session_revoked", func(user *models.User) (APIErrorSpec, sessionRevokeOutcome) {
		return handler.endOneDevice(c, user, strings.TrimSpace(c.Params("id")))
	})
}

// RevokeOtherAuthSessions ends every session of the owner except the one the
// request is made from (DELETE /api/v1/users/current/sessions).
func (handler *Handler) RevokeOtherAuthSessions(c fiber.Ctx) error {
	return handler.revokeSessionsWithPassword(c, sessionRevokeOthersMutation, "sessions_revoked", func(user *models.User) (APIErrorSpec, sessionRevokeOutcome) {
		return handler.endOtherDevices(c, user)
	})
}

// revokeSessionsWithPassword runs end once the current password is verified,
// handing it the account as that check loaded it.
func (handler *Handler) revokeSessionsWithPassword(c fiber.Ctx, kind accountMutationKind, flash string, end func(*models.User) (APIErrorSpec, sessionRevokeOutcome)) error {
	reauth, spec, cause, valid := handler.validateSettingsActionPassword(c)
	if !valid {
		handler.logAccountMutationError(c, kind, spec, cause)
		return handler.respondMappedError(c, spec)
	}
	spec, outcome := end(reauth.user)
	if outcome == sessionRevokeRefused || outcome == sessionRevokeRefusedSessionOver {
		return handler.respondMappedError(c, spec)
	}
	// Only a revocation that committed clears the budget.
	reauth.resetBudget()
	if outcome == sessionRevokeAppliedSignedOut {
		return handler.respondSignedOutRefusal(c, spec)
	}
	return handler.answerSessionRevoked(c, flash)
}

// endOneDevice ends the session target names by its registry hash, for the
// password route and the step-up callback alike. user is the account as the
// re-authentication verified it: the write is refused once it, or the session
// the request is made from, was signed out since. The same holds for
// endOtherDevices.
//
// This device's own session is replaced too (ASVS V7.2.4). The replacement is
// sealed before the write and entered into the registry by it, so a sign-out
// that cannot replace the session ends nothing.
func (handler *Handler) endOneDevice(c fiber.Ctx, user *models.User, target string) (APIErrorSpec, sessionRevokeOutcome) {
	currentSessionID := ""
	if current, ok := currentAuthSession(c); ok && current != nil {
		currentSessionID = current.SessionID
	}
	pending := &models.PendingAuthSession{}
	session, err := handler.prepareRotationAuthCookie(user, sessionWasRemembered(c), pending)
	if err != nil {
		return handler.refuseSessionRevoke(c, sessionRevokeMutation, err) // codecov:ignore -- defensive: minting fails only on an AEAD seal or crypto/rand error, the account's role having admitted this request
	}
	err = handler.authService.RevokeAuthSession(models.WithPendingAuthSession(c.Context(), pending), user.ID, user.AuthSessionVersion, target, currentSessionID, time.Now())
	if errors.Is(err, services.ErrAuthSessionNotFound) {
		spec := notFoundErrorSpec()
		handler.logAccountMutationError(c, sessionRevokeMutation, spec)
		return spec, sessionRevokeRefused
	}
	if err != nil {
		return handler.refuseSessionRevoke(c, sessionRevokeMutation, err)
	}
	handler.logAccountMutationSuccess(c, sessionRevokeMutation)
	handler.installRefreshedSession(c, user, session, sessionRevokeMutation.action)
	return APIErrorSpec{}, sessionRevokeApplied
}

// endOtherDevices ends every session of the account and re-issues this device's.
func (handler *Handler) endOtherDevices(c fiber.Ctx, user *models.User) (APIErrorSpec, sessionRevokeOutcome) {
	nextVersion, err := handler.authService.RevokeOtherAuthSessions(c.Context(), user.ID, user.AuthSessionVersion)
	if err != nil {
		return handler.refuseSessionRevoke(c, sessionRevokeOthersMutation, err)
	}
	handler.logAccountMutationSuccess(c, sessionRevokeOthersMutation)
	// The write moved the version by compare-and-set, so nextVersion is exactly
	// what it left: a revocation committed after it ends the session issued here.
	reissued := *user
	reissued.AuthSessionVersion = nextVersion
	if _, ok := handler.refreshCurrentSession(c, &reissued, sessionRevokeOthersMutation.action); !ok {
		return settingsDevicesSignedOutSignInAgainErrorSpec(), sessionRevokeAppliedSignedOut
	}
	return APIErrorSpec{}, sessionRevokeApplied
}

// refuseSessionRevoke answers a sign-out that wrote nothing.
func (handler *Handler) refuseSessionRevoke(c fiber.Ctx, kind accountMutationKind, err error) (APIErrorSpec, sessionRevokeOutcome) {
	if errors.Is(err, services.ErrAuthSessionVersionChanged) {
		// refuseSessionRevokedDuring with the refusal this action answers.
		handler.logSecurityEvent(c, kind.action, "session_revoked_during_session_revoke")
		spec := settingsSessionChangedErrorSpec()
		handler.logAccountMutationError(c, kind, spec)
		return spec, sessionRevokeRefusedSessionOver
	}
	log.Printf("signed-in devices: ending a session failed: %s", SafeLogError(err))
	spec := settingsSessionFaultErrorSpec()
	handler.logAccountMutationError(c, kind, spec)
	return spec, sessionRevokeRefused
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
