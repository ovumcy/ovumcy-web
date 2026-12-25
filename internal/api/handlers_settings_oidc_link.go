package api

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Linking a NEW OIDC identity to the currently authenticated account
// (issue #701).
//
// Linking is a permanent (issuer, subject) -> account binding, the same
// weight as a password change, so it is authorised the same way every other
// step-up in this file is: a fresh interactive re-authentication at the
// provider (prompt=login, max_age=0), never a form on a page reachable
// without a session. The public /auth/oidc/link-confirm route that used to
// authorise this with a password alone, on an unauthenticated page, is
// removed for good (WEB-77) — this is the replacement, and the only other
// way in is the operator CLI's `link-oidc-identity` command for the
// no-session recovery case (internal/cli).
const oidcIdentityLinkStepupAction = "settings.oidc_identity_link.step_up"

// StartOIDCIdentityLinkStepup begins the step-up that authorises linking a new
// OIDC identity to the current account. It mints a sealed step-up cookie
// carrying this account's id and hands back a redirect (or same-origin
// interstitial for a plain form submit) to the provider's authorize endpoint.
// Nothing is written to the database here — ConfirmAndLinkIdentity only runs
// once the callback proves a fresh authentication.
func (handler *Handler) StartOIDCIdentityLinkStepup(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		// codecov:ignore:start -- this route hangs off the usersCurrent group,
		// which carries AuthRequired, so a request reaching this handler always
		// has a resolved session. Kept for the same reason the sibling step-ups
		// keep it: the handler must stay safe if it is ever mounted elsewhere.
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	if handler.oidcService == nil || !handler.oidcService.Enabled() {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.respondMappedError(c, spec)
	}
	// Fresh proof of the ACCOUNT, not only of the provider account being
	// linked: the provider re-authentication below proves whoever holds this
	// session controls the identity they are about to bind — which an attacker
	// with a hijacked session does, for their own provider account. The
	// current local password (budgeted, like every re-auth) is what proves the
	// account holder is present. An account without one is refused here and
	// sets a local password first.
	reauth, spec, cause, valid := handler.validateSettingsActionPassword(c)
	if !valid {
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec, cause)
		return handler.respondMappedError(c, spec)
	}
	state, err := newOIDCIdentityLinkStepupState(time.Now(), user.ID)
	if err != nil {
		// codecov:ignore:start -- defensive: state minting fails only on a crypto/rand error
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	if err := handler.setOIDCStepupCookie(c, state); err != nil {
		// codecov:ignore:start -- the setter's only failure is a non-secure
		// cookie posture, and boot refuses OIDC_ENABLED=true without
		// COOKIE_SECURE=true, so an instance that can reach this line cannot be
		// configured to fail it.
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	// Drop any in-flight ordinary login state, exactly as the other step-ups
	// do: two competing flows for one user are confusion at best.
	handler.clearOIDCStateCookie(c)

	ctx, cancel := oidcRequestContext(c)
	defer cancel()

	authURL, err := handler.oidcService.StartReauth(ctx, state.State, state.Nonce, state.CodeVerifier)
	if err != nil {
		handler.clearOIDCStepupCookie(c)
		spec := mapSettingsOIDCError(err)
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.respondMappedError(c, spec)
	}

	// This start writes nothing to the account, and the provider callback that
	// writes the link does not re-ask the password, so the budget clears once
	// the redirect is issued.
	reauth.resetBudget()
	handler.logSecurityEvent(c, oidcIdentityLinkStepupAction, "redirect_issued")
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true, "redirect_url": authURL})
	}
	// Same reason as the sibling step-ups: the settings page CSP pins
	// form-action to 'self' across the whole redirect chain, so a form submit
	// cannot 303 straight to the provider. Hand back a same-origin interstitial.
	return respondOIDCSameOriginHandoff(c, authURL)
}

// completeOIDCIdentityLinkStepup is dispatched from CompleteOIDCLogin when the
// callback carries a step-up cookie whose purpose is identity_link. It proves
// the account that started the flow is still the one that owns this session,
// has VerifyIdentityLinkReauth check freshness, and parks the returned identity
// for the owner to confirm. ConfirmOIDCIdentityLink writes the link through
// ConfirmAndLinkIdentity — the same service method the operator CLI command
// calls for the no-session recovery case.
func (handler *Handler) completeOIDCIdentityLinkStepup(c fiber.Ctx, state oidcStepupState, exchange oidcCallbackExchange) error {
	if state.Purpose != oidcStepupPurposeIdentityLink {
		// codecov:ignore:start -- forward-compat guard: validAt already refused a
		// payload whose purpose does not match its own shape, so a mismatching
		// sealed payload cannot be minted and dispatched here.
		spec := settingsOIDCAuthenticationFailedErrorSpec()
		return handler.redirectSettingsRefusal(c, spec)
		// codecov:ignore:end
	}

	// /auth/oidc/callback runs without AuthRequired (ordinary login has to work
	// for unauthenticated visitors), so resolve the session here and require it
	// to be the same account that started the step-up.
	user, err := handler.authenticateRequest(c)
	if errors.Is(err, services.ErrAuthSessionLookupFailed) {
		return handler.redirectSettingsRefusal(c, settingsSessionFaultErrorSpec())
	}
	if err != nil || user == nil || user.ID != state.UserID {
		spec := settingsOIDCReauthMismatchErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	if handler.totpSetupRequired(user) {
		spec := totpSetupRequiredErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	// The callback state is matched at the dispatch seam every completion
	// passes through (dispatchStepupCompletion), not here: a copy per purpose
	// fixed the class at N of N+1, because the next purpose inherits nothing.
	code := exchange.Code
	if exchange.Error != "" {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	ctx, cancel := oidcRequestContext(c)
	defer cancel()
	claims, err := handler.oidcService.VerifyIdentityLinkReauth(ctx, code, state.CodeVerifier, state.Nonce, user.ID, stepupReauthMaxAge, time.Now())
	if err != nil {
		spec := mapOIDCIdentityLinkReauthError(err)
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	// Nothing is linked here (WEB-401): this callback is CSRF-exempt, so the
	// identity it carries may be one an attacker posted into the owner's
	// browser. The owner confirms it on the same-origin page first.
	if err := handler.setOIDCLinkPendingCookie(c, user.ID, user.AuthSessionVersion, claims); err != nil {
		// codecov:ignore:start -- VerifyIdentityLinkReauth returns only claims
		// carrying an (issuer, subject) and the user id is the resolved session's,
		// so the setter's refusals cannot be reached from here.
		spec := settingsOIDCAuthenticationFailedErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkStepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
		// codecov:ignore:end
	}
	handler.logSecurityEvent(c, oidcIdentityLinkStepupAction, "confirmation_pending")
	return c.Redirect().Status(fiber.StatusSeeOther).To(oidcLinkConfirmPagePath)
}

const oidcIdentityLinkConfirmAction = "settings.oidc_identity_link.confirm"

// ShowOIDCIdentityLinkConfirmPage names the provider and the identity a
// finished link step-up returned, and asks the owner to confirm the link. With
// no pending link for this account it lands on /settings.
func (handler *Handler) ShowOIDCIdentityLinkConfirmPage(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		// codecov:ignore:start -- mounted behind AuthRequired, which always resolves the user.
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
		// codecov:ignore:end
	}
	if handler.oidcService == nil || !handler.oidcService.Enabled() {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}
	pending, err := handler.parseOIDCLinkPendingCookie(c, user.ID)
	if err != nil {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}
	// A link parked before a revocation this session survived can only be
	// refused as stale on confirm, so the page offers no form for it.
	if !services.AuthSessionVersionsMatch(pending.SessionVersion, user.AuthSessionVersion) {
		handler.clearOIDCLinkPendingCookie(c)
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}
	messages := currentMessages(c)
	return handler.render(c, "settings_oidc_link_confirm", fiber.Map{
		"Title":       brandedPageTitle(messages, "settings.oidc_link.confirm.title", "Ovumcy | Link sign-in"),
		"CurrentUser": user,
		"LinkIssuer":  pending.Issuer,
		"LinkEmail":   pending.Email,
		"LinkSubject": pending.Subject,
		"LinkShown":   oidcLinkShown(pending),
	})
}

// ConfirmOIDCIdentityLink writes the link the owner confirmed on the
// interstitial. The identity comes only from the owner-bound sealed pending
// cookie, never from the request body, and the route is CSRF-protected, so a
// cross-site post cannot complete it.
func (handler *Handler) ConfirmOIDCIdentityLink(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		// codecov:ignore:start -- mounted on the usersCurrent group behind AuthRequired.
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkConfirmAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	if handler.oidcService == nil || !handler.oidcService.Enabled() {
		handler.clearOIDCLinkPendingCookie(c)
		spec := mapOIDCIdentityLinkReauthError(services.ErrOIDCDisabled)
		handler.logSecurityError(c, oidcIdentityLinkConfirmAction, spec)
		return handler.respondMappedError(c, spec)
	}
	pending, err := handler.parseOIDCLinkPendingCookie(c, user.ID)
	if err != nil {
		// Expired, foreign or absent: the step-up has to be run again.
		spec := settingsOIDCReauthStaleErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkConfirmAction, spec)
		return handler.respondMappedError(c, spec)
	}
	// AuthRequired admitted this session at the stored version, so a pending
	// link parked at another one predates a revocation this device survived:
	// stale, not a reason to sign it out. The write's own compare-and-set still
	// catches a revocation that lands after this read.
	if !services.AuthSessionVersionsMatch(pending.SessionVersion, user.AuthSessionVersion) {
		handler.clearOIDCLinkPendingCookie(c)
		spec := settingsOIDCReauthStaleErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkConfirmAction, spec)
		return handler.respondMappedError(c, spec)
	}
	// A second link flow replaces the pending identity, and a page still showing
	// the first one must not link the second. The pending link is dropped, so
	// nothing is left to be confirmed unseen.
	if !oidcLinkPageShows(c, pending) {
		handler.clearOIDCLinkPendingCookie(c)
		spec := settingsOIDCLinkIdentityChangedErrorSpec()
		handler.logSecurityError(c, oidcIdentityLinkConfirmAction, spec)
		return handler.respondMappedError(c, spec)
	}
	linkedSessionVersion, err := handler.oidcService.ConfirmAndLinkIdentity(c.Context(), user.ID, pending.SessionVersion, pending.claims(), time.Now())
	// A storage fault leaves the confirmation in place for a retry; every
	// other outcome spends it.
	if !errors.Is(err, services.ErrOIDCIdentityResolveFailed) {
		handler.clearOIDCLinkPendingCookie(c)
	}
	if errors.Is(err, services.ErrAuthSessionVersionChanged) {
		return handler.respondSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, oidcIdentityLinkConfirmAction, "link"))
	}
	if err != nil {
		spec := mapOIDCIdentityLinkReauthError(err)
		handler.logSecurityError(c, oidcIdentityLinkConfirmAction, spec)
		return handler.respondMappedError(c, spec)
	}

	handler.logSecurityEvent(c, oidcIdentityLinkConfirmAction, "linked")
	// A link bumps AuthSessionVersion in the same write, revoking every earlier
	// session; this device keeps signing in on a re-issued one. An identity the
	// account already held writes nothing and revokes nothing, so the session
	// the request came with stands: a new one would sign a device ended since
	// back in. Every refusal reissueSessionAfterIdentityChange returns means the
	// session the request came with is over.
	if !services.AuthSessionVersionsMatch(linkedSessionVersion, pending.SessionVersion) {
		if spec, ok := handler.reissueSessionAfterIdentityChange(c, user.ID, linkedSessionVersion, oidcIdentityLinkConfirmAction, "link"); !ok {
			return handler.respondSignedOutRefusal(c, spec)
		}
	}
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "oidc_identity_linked"})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

// oidcLinkShownField is the optional form field of the confirmation page: a
// fingerprint of the identity it showed. It is only compared; the identity to
// link still comes from the sealed cookie alone.
const oidcLinkShownField = "shown_identity"

func oidcLinkShown(pending oidcLinkPendingCookiePayload) string {
	return services.ShownDigest([]string{pending.Issuer, pending.Subject})
}

// oidcLinkPageShows reports whether every fingerprint the request carries is the
// pending identity's. A request carrying none passes.
func oidcLinkPageShows(c fiber.Ctx, pending oidcLinkPendingCookiePayload) bool {
	presented := c.RequestCtx().PostArgs().PeekMulti(oidcLinkShownField)
	if form, err := c.MultipartForm(); err == nil && form != nil {
		for _, value := range form.Value[oidcLinkShownField] {
			presented = append(presented, []byte(value))
		}
	}
	for _, value := range presented {
		if !services.ShownHolds(string(value), oidcLinkShown(pending)) {
			return false
		}
	}
	return true
}

const oidcIdentityLinkCancelAction = "settings.oidc_identity_link.cancel"

// CancelOIDCIdentityLink is the interstitial's Cancel: it retracts the pending
// link, so the identity the owner declined cannot be linked by a later visit
// to the page within the cookie's lifetime.
func (handler *Handler) CancelOIDCIdentityLink(c fiber.Ctx) error {
	handler.clearOIDCLinkPendingCookie(c)
	handler.logSecurityEvent(c, oidcIdentityLinkCancelAction, "cancelled")
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "oidc_link_cancelled"})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

const oidcIdentityUnlinkAction = "settings.oidc_identity_unlink"

// UnlinkOIDCIdentity removes one OIDC identity from the current account
// (DELETE /api/v1/users/current/oidc/identities/:id). It requires the current
// local password — the same budgeted re-auth every password-gated settings
// action uses — and the service refuses to remove the account's last way in.
// The delete bumps AuthSessionVersion in the same write, so every earlier
// session (including one the removed identity minted) is revoked; this device
// is re-issued a session.
func (handler *Handler) UnlinkOIDCIdentity(c fiber.Ctx) error {
	if handler.oidcService == nil || !handler.oidcService.Enabled() {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, oidcIdentityUnlinkAction, spec)
		return handler.respondMappedError(c, spec)
	}
	identityID, err := parseRequestUint(c.Params("id"))
	if err != nil || identityID == 0 {
		spec := notFoundErrorSpec()
		handler.logSecurityError(c, oidcIdentityUnlinkAction, spec)
		return handler.respondMappedError(c, spec)
	}
	reauth, spec, cause, valid := handler.validateSettingsActionPassword(c)
	if !valid {
		handler.logSecurityError(c, oidcIdentityUnlinkAction, spec, cause)
		return handler.respondMappedError(c, spec)
	}
	user := reauth.user
	unlinkedSessionVersion, err := handler.oidcService.UnlinkIdentity(c.Context(), *user, identityID)
	if errors.Is(err, services.ErrAuthSessionVersionChanged) {
		return handler.respondSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, oidcIdentityUnlinkAction, "unlink"))
	}
	if err != nil {
		spec := mapOIDCIdentityUnlinkError(err)
		handler.logSecurityError(c, oidcIdentityUnlinkAction, spec)
		return handler.respondMappedError(c, spec)
	}
	// Only an unlink that committed clears settings.reauth: a correct password
	// whose unlink was refused (the last way in, a revocation) keeps the count.
	reauth.resetBudget()
	handler.logSecurityEvent(c, oidcIdentityUnlinkAction, "unlinked")
	if spec, ok := handler.reissueSessionAfterIdentityChange(c, user.ID, unlinkedSessionVersion, oidcIdentityUnlinkAction, "unlink"); !ok {
		return handler.respondSignedOutRefusal(c, spec)
	}
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "oidc_identity_unlinked"})
	if isHTMX(c) {
		c.Set("HX-Redirect", "/settings")
		return c.SendStatus(fiber.StatusOK)
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

// reissueSessionAfterIdentityChange reloads the account after a link or unlink
// bumped its AuthSessionVersion and re-issues this device's session at the new
// version. It reloads rather than incrementing in memory: the stored version is
// the only one a session can be checked against.
//
// changedSessionVersion is the version the link or unlink left the account at.
// The session is re-issued only while the reload still shows it: a revocation
// committed after that write would otherwise be carried into the new session
// and outlived by it, so the device is signed out instead.
func (handler *Handler) reissueSessionAfterIdentityChange(c fiber.Ctx, userID uint, changedSessionVersion int, scope string, action string) (APIErrorSpec, bool) {
	fresh, err := handler.authService.FindByID(c.Context(), userID)
	if err != nil {
		// codecov:ignore:start -- the account was resolved by this same request;
		// only a storage fault between the two reads reaches this line.
		// The link or unlink has already committed, so the fault is logged as
		// the session failure it is while the owner is told the change landed.
		handler.clearAuthCookie(c)
		handler.logSecurityError(c, scope, authSessionCreateErrorSpec())
		return authIdentityChangeAppliedSignInAgainErrorSpec(), false
		// codecov:ignore:end
	}
	if !services.AuthSessionVersionsMatch(changedSessionVersion, fresh.AuthSessionVersion) {
		// The link or unlink committed at changedSessionVersion, but a later
		// write moved the version again before this reload could see it, so the
		// pre-existing sign-out-everywhere event has to win. refuseSessionRevokedDuring
		// logs session_revoked_during_<action> exactly
		// as it does for every other caller; only the spec answered to THIS
		// caller differs, because unlike a refused password change or 2FA
		// toggle, the identity change here already committed — "failed to
		// create session" would tell the owner nothing happened, which is false.
		handler.refuseSessionRevokedDuring(c, scope, action)
		return authIdentityChangeAppliedSignInAgainErrorSpec(), false
	}
	if _, ok := handler.refreshCurrentSession(c, &fresh, scope); !ok {
		// refreshCurrentSession has already cleared the cookie and logged the
		// underlying failure under scope; the change itself still committed,
		// so the caller answers with the dedicated spec above instead of the
		// generic session-create failure logged internally.
		return authIdentityChangeAppliedSignInAgainErrorSpec(), false
	}
	return APIErrorSpec{}, true
}
