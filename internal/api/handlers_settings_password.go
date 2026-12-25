package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// stepupReauthMaxAge is the maximum acceptable age of an OIDC ID token's
// auth_time claim relative to the moment we finish the step-up callback.
// 5 minutes is long enough for an interactive sign-in (typically 30-60 seconds)
// but short enough that a captured ID token from an earlier session cannot be
// replayed to bypass the re-auth requirement.
const stepupReauthMaxAge = 5 * time.Minute

func (handler *Handler) ChangePassword(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, "auth.password_change", spec)
		return handler.respondMappedError(c, spec)
	}

	input, err := parseChangePasswordInput(c)
	if err != nil {
		spec := settingsInvalidInputErrorSpec()
		handler.logSecurityError(c, "auth.password_change", spec)
		return handler.respondMappedError(c, spec)
	}

	if !user.LocalAuthEnabled {
		// CVE-class issue #3: previously this branch silently enabled a fresh
		// local password without any re-authentication, so a hijacked
		// OIDC-only session became permanent. The dedicated step-up flow at
		// StartLocalPasswordSetupReauth performs a fresh OIDC sign-in before
		// committing the new password.
		spec := settingsOIDCReauthRequiredErrorSpec()
		handler.logSecurityError(c, "auth.password_change", spec)
		return handler.respondMappedError(c, spec)
	}

	attempt := services.ReauthAttempt{ClientKey: requestClientKey(c), UserID: user.ID, Now: time.Now()}
	if err := handler.settingsService.ChangePassword(c.Context(), attempt, user, input.CurrentPassword, input.NewPassword, input.ConfirmPassword); err != nil {
		if errors.Is(err, services.ErrAuthSessionVersionChanged) {
			return handler.respondSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, "auth.password_change", "password_change"))
		}
		return handler.respondPasswordChangeError(c, err)
	}

	// Logged before the reissue attempt below: ChangePassword has already
	// committed, so the event is true either way (precedent: "unlinked" before
	// UnlinkOIDCIdentity's reissue).
	handler.logSecurityEvent(c, "auth.password_change", "success")
	if _, ok := handler.refreshPasswordChangeSession(c, user); !ok {
		// The auth cookie is already cleared, so the refusal goes out on the
		// signed-out channel; returning is what makes it the answer, since
		// respondPasswordChanged below would otherwise write `{"ok":true}` over it.
		// The change already committed, so the caller is told to sign in again
		// (with the new password) rather than that it failed;
		// refreshCurrentSession still logs authSessionCreateErrorSpec internally
		// under this scope.
		//
		// codecov:ignore:start -- owner-only route behind AuthRequired, so only
		// the AEAD seal error is left and no request-shaped input provokes it.
		return handler.respondSignedOutRefusal(c, passwordChangedSignInAgainErrorSpec())
		// codecov:ignore:end
	}

	return handler.respondPasswordChanged(c)
}

// localPasswordSetupStartAction is the audit action of a local-password setup start.
const localPasswordSetupStartAction = "auth.local_password_setup.start" // #nosec G101 -- an audit action name, not a credential.

// StartLocalPasswordSetupReauth begins the OIDC step-up flow that lets an
// OIDC-only account enroll a local password. It validates the new password
// pair, prepares the bcrypt hash, stashes it in a sealed step-up cookie, and
// returns a redirect URL pointing at the provider authorize endpoint with
// prompt=login + max_age=0 so the provider is forced to re-authenticate the
// user interactively. The only writes are the second factor's own: the TOTP
// step an authenticator code claims, or the spend of a recovery code (below).
func (handler *Handler) StartLocalPasswordSetupReauth(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		// codecov:ignore:start -- mounted on the usersCurrent group behind AuthRequired.
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, localPasswordSetupStartAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	if user.LocalAuthEnabled {
		spec := settingsInvalidInputErrorSpec()
		handler.logSecurityError(c, localPasswordSetupStartAction, spec)
		return handler.respondMappedError(c, spec)
	}
	if handler.oidcService == nil || !handler.oidcService.Enabled() {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, localPasswordSetupStartAction, spec)
		return handler.respondMappedError(c, spec)
	}

	input, err := parseChangePasswordInput(c)
	if err != nil {
		spec := settingsInvalidInputErrorSpec()
		handler.logSecurityError(c, localPasswordSetupStartAction, spec)
		return handler.respondMappedError(c, spec)
	}

	preparedHash, err := handler.settingsService.PrepareLocalPasswordHash(user, input.NewPassword, input.ConfirmPassword)
	if err != nil {
		return handler.respondPasswordChangeError(c, err)
	}

	// With 2FA on, the enrollment takes the second factor too: it mints a
	// recovery code, and a recovery code turns 2FA off, so the provider
	// sign-in alone would strip the factor (WEB-626; the state is reachable
	// after a backup restore). Checked after the password pair, so a refused
	// pair spends no code, and before the provider hop, which carries no body.
	// A recovery code presented here is spent at once, by compare-and-set from
	// the version it was verified against, not at the finalize: an abandoned
	// start (the owner leaves at the provider) would otherwise leave the code
	// valid for the next attempt. The spend advances the session version, so
	// this device's session is re-issued at the version it left and the step-up
	// state is bound to that same version; the finalize replaces the (now empty)
	// recovery code from there. An authenticator code spends nothing here.
	// Everything that can fail on the network (the provider's discovery and the
	// authorize URL) runs BEFORE the spend, so a provider outage leaves the code
	// standing. What cannot be seen early — a provider that answers without
	// auth_time, a cancel at the provider, a step-up cookie that lapses —
	// leaves the code spent. This account has no local password, so it cannot
	// regenerate the code: an owner who also lost the authenticator is
	// recovered by the operator's `reset-password --full`.
	secondFactor := false
	spendRecoveryCode := false
	var proof services.TOTPDisableProof
	boundVersion := services.NormalizeAuthSessionVersion(user.AuthSessionVersion)
	if user.TOTPEnabled {
		codeInput := secondFactorCodeInput{}
		if err := bindRequestBody(c, &codeInput); err != nil {
			return handler.respondMappedError(c, recoveryCodeSecondFactorErrorSpec(services.ErrTOTPDisableCodeMalformed))
		}
		attempt := services.ReauthAttempt{ClientKey: requestClientKey(c), UserID: user.ID, Now: time.Now()}
		var err error
		proof, err = handler.totpService.VerifySecondFactor(c.Context(), handler.secretKey, attempt, *user, strings.TrimSpace(codeInput.Code))
		if err != nil {
			spec := recoveryCodeSecondFactorErrorSpec(err)
			if !errors.Is(err, services.ErrTOTPDisableCodeMalformed) {
				handler.logSecurityError(c, localPasswordSetupStartAction, spec)
			}
			return handler.respondMappedError(c, spec)
		}
		secondFactor = true
		spendRecoveryCode = proof.RecoveryCodeUsed()
	}

	state, err := newOIDCStepupState(time.Now(), oidcStepupPurposeLocalPasswordSetup, user.ID, preparedHash, boundVersion, secondFactor)
	if err != nil {
		// codecov:ignore:start -- defensive: state minting fails only on a crypto/rand error
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, localPasswordSetupStartAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}

	ctx, cancel := oidcRequestContext(c)
	defer cancel()

	authURL, err := handler.oidcService.StartReauth(ctx, state.State, state.Nonce, state.CodeVerifier)
	if err != nil {
		spec := mapSettingsOIDCError(err)
		handler.logSecurityError(c, localPasswordSetupStartAction, spec)
		return handler.respondMappedError(c, spec)
	}

	if spendRecoveryCode {
		// The provider hop can outlast the session: one that ended meanwhile
		// could not be re-issued past the spend, so nothing is spent for it.
		keptTTL, live := handler.currentSessionKeptTTL(c)
		if !live {
			handler.clearAuthCookie(c)
			handler.logSecurityEvent(c, localPasswordSetupStartAction, "session_expired_before_recovery_code_spend")
			spec := authSessionCreateErrorSpec()
			handler.logSecurityError(c, localPasswordSetupStartAction, spec)
			return handler.respondSignedOutRefusal(c, spec)
		}
		spentVersion, err := handler.totpService.SpendRecoveryCodeForForcedReset(c.Context(), user.ID, boundVersion, proof)
		if err != nil {
			if errors.Is(err, services.ErrAuthSessionVersionChanged) {
				return handler.respondSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, localPasswordSetupStartAction, "local_password_setup"))
			}
			spec := totpInternalErrorSpec()
			handler.logSecurityError(c, localPasswordSetupStartAction, spec)
			return handler.respondMappedError(c, spec)
		}
		// Logged before the reissue attempt: the spend has committed either way.
		handler.logSecurityEvent(c, localPasswordSetupStartAction, "recovery_code_consumed")
		state.SessionVersion = spentVersion
		user.AuthSessionVersion = spentVersion
		user.RecoveryCodeHash = ""
		user.RecoveryCodeRevealedAt = nil
		if _, ok := handler.refreshCurrentSessionKeepingExpiry(c, user, localPasswordSetupStartAction, keptTTL); !ok {
			// The spend has committed: the device is signed out with the code
			// spent (TestLocalPasswordSetupStartReissueFailureSignsTheDeviceOut).
			return handler.respondSignedOutRefusal(c, settingsOIDCReauthStaleErrorSpec())
		}
	}

	if err := handler.setOIDCStepupCookie(c, state); err != nil {
		// codecov:ignore:start -- the setter's only failure is a non-secure
		// cookie posture, and boot refuses OIDC_ENABLED=true without
		// COOKIE_SECURE=true, so an instance that can reach this line cannot be
		// configured to fail it.
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, localPasswordSetupStartAction, spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	// Drop any in-flight ordinary login state — at the callback we will look
	// for the stepup cookie first, but two competing flows for the same user
	// are an indicator of confusion at best and CSRF at worst.
	handler.clearOIDCStateCookie(c)

	handler.logSecurityEvent(c, localPasswordSetupStartAction, "redirect_issued")
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true, "redirect_url": authURL})
	}
	// A plain HTML form submit cannot 303 straight to the cross-origin provider
	// authorize endpoint: the settings page CSP pins form-action to 'self' and
	// Chromium enforces that across the form navigation's redirect chain, so the
	// cross-origin hop aborts client-side (net::ERR_ABORTED). Hand back a
	// same-origin interstitial whose meta-refresh performs the hop instead.
	return respondOIDCSameOriginHandoff(c, authURL)
}

// completeLocalPasswordSetupReauth is dispatched from CompleteOIDCLogin when
// the request carries a valid step-up cookie instead of (or in preference to)
// the ordinary login state cookie. It must verify the OIDC exchange against
// the same user that initiated the flow before committing the prepared
// password.
func (handler *Handler) completeLocalPasswordSetupReauth(c fiber.Ctx, state oidcStepupState, exchange oidcCallbackExchange) error {
	if state.Purpose != oidcStepupPurposeLocalPasswordSetup {
		// codecov:ignore:start -- forward-compat guard: local_password_setup is the only stepup
		// purpose value today, so a mismatching sealed payload cannot be minted.
		spec := settingsOIDCAuthenticationFailedErrorSpec()
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec)
		return handler.redirectSettingsRefusal(c, spec)
		// codecov:ignore:end
	}

	// /auth/oidc/callback runs without AuthRequired middleware (the ordinary
	// login path needs to work for unauthenticated visitors), so we resolve
	// the current session from the auth cookie ourselves.
	user, err := handler.authenticateRequest(c)
	if errors.Is(err, services.ErrAuthSessionLookupFailed) {
		return handler.redirectSettingsRefusal(c, settingsSessionFaultErrorSpec())
	}
	if err != nil || user == nil || user.ID != state.UserID {
		spec := settingsOIDCReauthMismatchErrorSpec()
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	if user.LocalAuthEnabled {
		// Another flow finished first; nothing left to do.
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}
	// The start verified its second factor against the session version it
	// bound; any credential or posture write since (2FA turned on, the recovery
	// code rotated or spent) moved it, so that check no longer stands. Every
	// recovery_code_hash writer bumps the version.
	if services.NormalizeAuthSessionVersion(user.AuthSessionVersion) != state.SessionVersion ||
		(user.TOTPEnabled && !state.SecondFactor) {
		spec := settingsOIDCReauthStaleErrorSpec()
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	// The callback state is matched at the dispatch seam every completion
	// passes through (dispatchStepupCompletion), not here: a copy per purpose
	// fixed the class at N of N+1, because the next purpose inherits nothing.
	code := exchange.Code
	if exchange.Error != "" {
		spec := settingsOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	ctx, cancel := oidcRequestContext(c)
	defer cancel()
	if err := handler.validateLocalPasswordSetupReauth(ctx, code, state.CodeVerifier, state.Nonce, user.ID, time.Now()); err != nil {
		spec := mapLocalPasswordSetupReauthError(err)
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	// The enrollment revokes every session, this one included, so the device
	// is re-issued one at the version the write stored. That session and the
	// new code's reveal are sealed before the write commits: if either cannot
	// be, nothing is enrolled and the owner keeps the session she is using, with
	// no recovery code minted that nobody was shown (WEB-58). With local
	// sign-in off nothing can redeem a code, so none is minted and only the
	// session is sealed (WEB-340).
	localSignInEnabled := handler.localPublicAuthEnabled()
	var deliver services.RecoveryCodeDelivery
	var delivery *recoveryCodeRotationDelivery
	if localSignInEnabled {
		deliver, delivery = handler.newRecoveryCodeDelivery(sessionWasRemembered(c), settingsContinuePath, recoveryCodeSurfaceDedicated)
	} else {
		deliver, delivery = handler.newSessionOnlyDelivery(sessionWasRemembered(c))
	}
	_, err = handler.settingsService.FinalizeLocalPasswordSetup(delivery.registering(c.Context()), user, state.PasswordHash, localSignInEnabled, state.SecondFactor, deliver)
	if errors.Is(err, services.ErrLocalPasswordSetupSecondFactorRequired) {
		// codecov:ignore:start -- the version and second-factor check above
		// refuses first; this is the service's own fail-closed floor.
		spec := settingsOIDCReauthStaleErrorSpec()
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec)
		return handler.redirectSettingsRefusal(c, spec)
		// codecov:ignore:end
	}
	if delivery.failure != nil {
		spec := mapRecoveryCodeDeliveryError(delivery.failure)
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec)
		return handler.redirectSettingsRefusal(c, spec)
	}
	// The enrollment is written only from the version this session carries: a
	// revocation committed since the request was authenticated refuses it, and
	// this device is signed out rather than re-issued past that revocation.
	if errors.Is(err, services.ErrAuthSessionVersionChanged) {
		return handler.redirectSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, "auth.local_password_setup.callback", "local_password_setup"))
	}
	if err != nil {
		// The commit's refusals leave the same way the re-auth refusals above
		// do. respondPasswordChangeError is the CHANGE-PASSWORD FORM's
		// transport: respondSettingsError only flash-redirects to /settings for
		// paths under /api/v1/users/current, and this handler runs on
		// /auth/oidc/callback with neither HTMX nor a JSON Accept, so it fell
		// through to the JSON envelope — rendered as the page to a browser
		// returning from the identity provider.
		//
		// Where each mapped key lands is deliberate. Past the revoked-session
		// refusal answered above, Finalize can raise exactly three more:
		// ErrSettingsPasswordChangeInvalidInput carries
		// services.SettingsPasswordChangeKeyInvalidInput, which
		// IsChangePasswordErrorMessage attaches to the enrollment form rather
		// than to the page banner, and that is the right place here too — it
		// means the prepared pair no longer applies (a password appeared on the
		// account, or the sealed hash was empty) and the form is where the owner
		// re-enters one. The other two — "failed to secure password" and
		// "failed to update password" — are general settings errors: nothing
		// about the submitted passwords was refused, the write was, so pinning
		// them to the form would point the owner at fields that are not the
		// problem. No other services.SettingsPasswordChange* key can arrive
		// here: the rest are raised by PrepareLocalPasswordHash, which runs on
		// the form's own route.
		spec := mapSettingsPasswordChangeError(err)
		handler.logSecurityError(c, "auth.local_password_setup.callback", spec, settingsReauthCauseField(err))
		return handler.redirectSettingsRefusal(c, spec)
	}
	if state.SecondFactor {
		handler.totpService.ResetSecondFactorAttempts(handler.secretKey, services.ReauthAttempt{ClientKey: requestClientKey(c), UserID: user.ID, Now: time.Now()})
	}
	handler.installRefreshedSession(c, user, delivery.session, "auth.local_password_setup.callback")
	if !localSignInEnabled {
		handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "local_password_set"})
		handler.logSecurityEvent(c, "auth.local_password_setup.callback", "success")
		return respondOIDCSameOriginHandoff(c, "/settings")
	}
	handler.writeSealed(c, delivery.reveal)

	// The reveal surface spends the account's one-time reveal mark, so it is
	// guarded on Fetch Metadata: only a same-origin initiator may claim it
	// (firstPartyRequestRefusal). Sec-Fetch-Site describes the whole redirect
	// CHAIN, and this callback is a cross-site POST the provider makes, so a 303
	// from here reaches /recovery-code still labelled off-origin and the owner's
	// freshly minted code is refused on the one navigation entitled to it —
	// silently, landing her on the dashboard with no code and no way back to it.
	// Handing over a same-origin document instead breaks the chain: the
	// interstitial's own navigation is initiated by this origin, so the label
	// becomes true rather than excused, and an attacker's page still cannot
	// produce one. Same primitive as the outbound hop in
	// StartLocalPasswordSetupReauth above.
	handler.logSecurityEvent(c, "auth.local_password_setup.callback", "success")
	return respondOIDCSameOriginHandoff(c, delivery.nextPath)
}

func (handler *Handler) validateLocalPasswordSetupReauth(ctx context.Context, code, codeVerifier, nonce string, userID uint, now time.Time) error {
	return handler.oidcService.ValidateReauthExchange(ctx, code, codeVerifier, nonce, userID, stepupReauthMaxAge, now)
}

func parseChangePasswordInput(c fiber.Ctx) (changePasswordInput, error) {
	input := changePasswordInput{}
	if err := bindRequestBody(c, &input); err != nil {
		return changePasswordInput{}, err
	}
	return input, nil
}

func (handler *Handler) refreshPasswordChangeSession(c fiber.Ctx, user *models.User) (APIErrorSpec, bool) {
	return handler.refreshCurrentSession(c, user, "auth.password_change")
}

func (handler *Handler) respondPasswordChangeError(c fiber.Ctx, err error) error {
	spec := mapSettingsPasswordChangeError(err)
	handler.logSecurityError(c, "auth.password_change", spec, settingsReauthCauseField(err))
	return handler.respondMappedError(c, spec)
}

func (handler *Handler) respondPasswordChanged(c fiber.Ctx) error {
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	if isHTMX(c) {
		// The status declares that it clears its form: the client empties the
		// current, new and confirmation fields on this answer, so no password the
		// owner typed outlives the change in the page. Nothing typed is echoed.
		messages := currentMessages(c)
		message, translated := lookupMessage(messages, services.SettingsStatusTranslationKey("password_changed"))
		if !translated {
			message = "Password changed successfully."
		}
		return sendHTMLFragment(c, httpx.DismissibleStatusOKMarkupOfKind(message, localizedStatusDismissLabel(messages), httpx.StatusKindClearsFields))
	}
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "password_changed"})
	return redirectOrJSON(c, "/settings")
}
