package api

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Erasure on an account that has no local password.
//
// Erasing health data costs a fresh re-authentication — that requirement is not
// relaxed here. What changes is which credential can satisfy it: an owner
// provisioned through OIDC has no local password to confirm with, so the same
// step-up primitive that gates local-password enrollment stands in for the
// password prompt. An account that HAS a local password never reaches this
// flow; its gate stays the password, and the refusal below is what keeps that
// true. Without it a hijacked session on a password-holding account with a
// linked identity could erase everything without ever knowing the password —
// the SSO path would become a way around the password gate rather than a
// substitute for owners who have none.
const (
	clearDataStepupAction     = "settings.clear_data.step_up"
	deleteAccountStepupAction = "settings.delete_account.step_up"
)

// clearDataOutcome is applyClearData's verdict. It is typed rather than read
// back off the spec's key because the two refusals differ in whether this
// device still has a session, and that decides which page can still show them.
type clearDataOutcome int

const (
	clearDataApplied clearDataOutcome = iota
	// clearDataRefused: nothing was erased and this device's session is intact.
	clearDataRefused
	// clearDataRefusedSignedOut: a revocation refused the wipe and this device's
	// auth cookie is already cleared, so the refusal leaves through
	// redirectSignedOutRefusal.
	clearDataRefusedSignedOut
	// clearDataAppliedSignedOut: the wipe committed but no session could be
	// re-issued past it. It leaves like clearDataRefusedSignedOut, but the data
	// is gone, so whatever the wipe was gated on counts as spent.
	clearDataAppliedSignedOut
)

// deleteAccountOutcome is applyDeleteAccount's verdict, typed for the same
// reason as clearDataOutcome.
type deleteAccountOutcome int

const (
	deleteAccountApplied deleteAccountOutcome = iota
	// deleteAccountRefused: nothing was erased and this device's session is
	// intact.
	deleteAccountRefused
	// deleteAccountRefusedSignedOut: a revocation that committed after the
	// re-auth refused the erasure and this device's auth cookie is cleared.
	deleteAccountRefusedSignedOut
)

// erasureStepupFlow binds one erasure operation to the audit identities it logs
// under, so neither the start nor the completion handler re-derives which
// mutation it is performing from anything except the sealed state.
type erasureStepupFlow struct {
	kind         healthMutationKind
	stepupAction string
}

func erasureStepupFlowFor(operation oidcStepupErasureOperation) (erasureStepupFlow, bool) {
	switch operation {
	case oidcStepupErasureClearData:
		return erasureStepupFlow{kind: clearDataMutation, stepupAction: clearDataStepupAction}, true
	case oidcStepupErasureDeleteAccount:
		return erasureStepupFlow{kind: deleteAccountMutation, stepupAction: deleteAccountStepupAction}, true
	default:
		return erasureStepupFlow{}, false
	}
}

// StartClearDataStepupReauth begins the step-up that authorizes a data wipe.
func (handler *Handler) StartClearDataStepupReauth(c fiber.Ctx) error {
	return handler.startErasureStepupReauth(c, oidcStepupErasureClearData)
}

// StartDeleteAccountStepupReauth begins the step-up that authorizes an account
// deletion.
func (handler *Handler) StartDeleteAccountStepupReauth(c fiber.Ctx) error {
	return handler.startErasureStepupReauth(c, oidcStepupErasureDeleteAccount)
}

func (handler *Handler) startErasureStepupReauth(c fiber.Ctx, operation oidcStepupErasureOperation) error {
	flow, known := erasureStepupFlowFor(operation)
	if !known {
		// codecov:ignore:start -- both exported entry points pass a known
		// operation; this guards a future third one added without a flow.
		spec := settingsInvalidInputErrorSpec()
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}

	user, ok := currentUser(c)
	if !ok {
		// codecov:ignore:start -- both routes hang off the usersCurrent group,
		// which carries AuthRequired, so a request reaching this handler always
		// has a resolved session. Kept because the handler must stay safe if it
		// is ever mounted elsewhere; same shape as StartLocalPasswordSetupReauth.
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	// The no-downgrade gate. See the file comment: an account with a local
	// password confirms an erasure with that password, never with SSO.
	if user.LocalAuthEnabled {
		spec := settingsInvalidInputErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.respondMappedError(c, spec)
	}
	if handler.oidcService == nil || !handler.oidcService.Enabled() {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.respondMappedError(c, spec)
	}

	state, err := newOIDCErasureStepupState(time.Now(), user.ID, operation)
	if err != nil {
		// codecov:ignore:start -- defensive: state minting fails only on a crypto/rand error
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	if err := handler.setOIDCStepupCookie(c, state); err != nil {
		// codecov:ignore:start -- the setter's only failure is a non-secure
		// cookie posture, and boot refuses OIDC_ENABLED=true without
		// COOKIE_SECURE=true, so an instance that can reach this line cannot be
		// configured to fail it.
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	// Drop any in-flight ordinary login state, exactly as the local-password
	// step-up does: two competing flows for one user are confusion at best.
	handler.clearOIDCStateCookie(c)

	ctx, cancel := oidcRequestContext(c)
	defer cancel()

	authURL, err := handler.oidcService.StartReauth(ctx, state.State, state.Nonce, state.CodeVerifier)
	if err != nil {
		handler.clearOIDCStepupCookie(c)
		spec := mapSettingsOIDCError(err)
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.respondMappedError(c, spec)
	}

	handler.logSecurityEvent(c, flow.stepupAction, "redirect_issued")
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true, "redirect_url": authURL})
	}
	// Same reason as the local-password step-up: the settings page CSP pins
	// form-action to 'self' across the whole redirect chain, so a form submit
	// cannot 303 straight to the provider. Hand back a same-origin interstitial.
	return respondOIDCSameOriginHandoff(c, authURL)
}

// completeErasureStepupReauth is dispatched from CompleteOIDCLogin when the
// callback carries a step-up cookie whose purpose is erasure. It executes the
// operation the owner confirmed BEFORE leaving for the provider: the operation
// rides in the sealed payload, never in the callback request, which arrives
// from the provider carrying no body of its own.
func (handler *Handler) completeErasureStepupReauth(c fiber.Ctx, state oidcStepupState, exchange oidcCallbackExchange) error {
	flow, known := erasureStepupFlowFor(state.Operation)
	if state.Purpose != oidcStepupPurposeErasure || !known {
		// codecov:ignore:start -- validAt already refused a payload whose purpose
		// and operation do not agree; this is the dispatch-side half of that check.
		spec := settingsOIDCAuthenticationFailedErrorSpec()
		return handler.redirectSettingsRefusal(c, spec)
		// codecov:ignore:end
	}

	// /auth/oidc/callback runs without AuthRequired (ordinary login has to work
	// for unauthenticated visitors), so resolve the session here and require it
	// to be the account the flow was started for.
	user, err := handler.authenticateRequest(c)
	if errors.Is(err, services.ErrAuthSessionLookupFailed) {
		return handler.redirectSettingsRefusal(c, settingsSessionFaultErrorSpec())
	}
	if err != nil || user == nil || user.ID != state.UserID {
		spec := settingsOIDCReauthMismatchErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	// The provider step-up completions resolve the session here, outside
	// AuthRequired, so each refuses an account held at two-factor setup itself.
	if handler.totpSetupRequired(user) {
		spec := totpSetupRequiredErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	// A local password enrolled between start and callback moves this account
	// back onto the password gate, so the step-up no longer authorizes anything.
	// This refusal carries its own spec rather than the start handler's
	// settingsInvalidInputErrorSpec: the start answers an API caller with a
	// mapped 400, while this arm only flashes copy onto the settings page, and
	// "invalid settings input" is the change-password form's key — its sentence
	// asks for current/new/confirmation passwords, which describes neither what
	// happened nor what to do next after returning from the provider.
	if user.LocalAuthEnabled {
		spec := settingsErasureNeedsAccountPasswordErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	// The callback state is matched at the dispatch seam every completion
	// passes through (dispatchStepupCompletion), not here: a copy per purpose
	// fixed the class at N of N+1, because the next purpose inherits nothing.
	code := exchange.Code
	if exchange.Error != "" {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	ctx, cancel := oidcRequestContext(c)
	defer cancel()
	if err := handler.validateLocalPasswordSetupReauth(ctx, code, state.CodeVerifier, state.Nonce, user.ID, time.Now()); err != nil {
		spec := mapLocalPasswordSetupReauthError(err)
		handler.logSecurityError(c, flow.stepupAction, spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	handler.logSecurityEvent(c, flow.stepupAction, "success")
	switch state.Operation {
	case oidcStepupErasureClearData:
		spec, outcome := handler.applyClearData(c, user)
		switch outcome {
		case clearDataRefusedSignedOut, clearDataAppliedSignedOut:
			return handler.redirectSignedOutRefusal(c, spec)
		case clearDataRefused:
			return handler.redirectSettingsRefusal(c, spec)
		}
		handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "data_cleared"})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	default:
		spec, outcome := handler.applyDeleteAccount(c, user)
		switch outcome {
		case deleteAccountRefusedSignedOut:
			return handler.redirectSignedOutRefusal(c, spec)
		case deleteAccountRefused:
			return handler.redirectSettingsRefusal(c, spec)
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
}

// applyClearData performs the wipe and re-issues this device's session. It is
// the single implementation shared by the password-gated handler and the
// step-up callback: the auth_session_version bump below has to happen exactly
// once and identically on both paths, and two copies of it would drift.
func (handler *Handler) applyClearData(c fiber.Ctx, user *models.User) (APIErrorSpec, clearDataOutcome) {
	if err := handler.settingsService.ClearAllData(c.Context(), user.ID, user.AuthSessionVersion); err != nil {
		if errors.Is(err, services.ErrAuthSessionVersionChanged) {
			// Nothing was erased: the session that passed the erasure re-auth
			// was revoked in between, so the wipe is refused with it — and
			// refuseSessionRevokedDuring clears this device's cookie.
			return handler.refuseSessionRevokedDuring(c, clearDataMutation.action, "clear_data"), clearDataRefusedSignedOut
		}
		spec := settingsClearDataErrorSpec()
		handler.logMutationError(c, clearDataMutation, spec)
		return spec, clearDataRefused
	}

	// The wipe committed, so the browser is told to drop this origin's storage
	// whatever happens to the session below. Both clear-data paths (password and
	// OIDC step-up) end here; no refusal above reaches it.
	c.Set(headerClearSiteData, clearSiteDataStorage)

	// ClearAllDataAndResetSettings bumps auth_session_version atomically;
	// mirror the bump in memory and re-issue the auth cookie so this device
	// stays signed in while every other session that existed before the wipe is
	// invalidated on its next request. Matches the contract used by password
	// change, recovery-code regen, and 2FA toggle.
	user.AuthSessionVersion = services.NormalizeAuthSessionVersion(user.AuthSessionVersion) + 1
	// The session-refresh failures are auth-plumbing events, not the erasure
	// itself, so they keep the plain path under the same action name. The wipe
	// has already happened and the version bump is already in the row, so a
	// refusal reported as ok=true would flash `data_cleared` at an owner whose
	// cookie was never re-issued past the bump — the session dies on the next
	// request. refreshCurrentSession has already cleared the cookie and logged
	// its own failure under clearDataMutation.action; the caller answers with
	// the dedicated "data cleared, sign in again" spec instead of that internal
	// spec, because unlike settingsClearDataErrorSpec above (nothing erased),
	// the data here is already gone.
	if _, ok := handler.refreshCurrentSession(c, user, clearDataMutation.action); !ok {
		return settingsDataClearedSignInAgainErrorSpec(), clearDataAppliedSignedOut
	}

	handler.logMutationSuccess(c, clearDataMutation)
	return APIErrorSpec{}, clearDataApplied
}

// applyDeleteAccount removes the account and retracts this device's session.
// Shared by the password-gated handler and the step-up callback for the same
// reason as applyClearData.
func (handler *Handler) applyDeleteAccount(c fiber.Ctx, user *models.User) (APIErrorSpec, deleteAccountOutcome) {
	if err := handler.settingsService.DeleteAccount(c.Context(), user.ID, user.AuthSessionVersion); err != nil {
		if errors.Is(err, services.ErrAuthSessionVersionChanged) {
			return handler.refuseSessionRevokedDuring(c, deleteAccountMutation.action, "delete_account"), deleteAccountRefusedSignedOut
		}
		spec := settingsDeleteAccountErrorSpec()
		handler.logMutationError(c, deleteAccountMutation, spec)
		return spec, deleteAccountRefused
	}

	// The account the language cache mirrored no longer exists, so the cache is
	// retracted with the session rather than left on the browser.
	handler.clearSessionEndCookies(c)
	// The account is gone: tell the browser to drop what it cached and stored
	// for this origin (no "cookies": that directive is domain-wide, and the
	// session-end cookies above are expired by name). Both success paths (password and OIDC
	// step-up) end here; no failure return above reaches it.
	c.Set(headerClearSiteData, clearSiteDataErasure)
	handler.logMutationSuccess(c, deleteAccountMutation)
	return APIErrorSpec{}, deleteAccountApplied
}
