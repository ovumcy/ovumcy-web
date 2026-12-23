package api

import (
	"context"
	"errors"
	"html"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const oidcExternalRequestTimeout = 10 * time.Second

func (handler *Handler) StartOIDCLogin(c fiber.Ctx) error {
	// Any site can navigate the owner here, and a new state would replace the
	// one a sign-in in progress is waiting for. The state cookie is scoped to
	// the callback path and never reaches this route; the binder does, and it
	// outlives every flow minted with it. /login offers the start as a click.
	// An embed never gets here: RefuseEmbeddedSSORequests answers it the same
	// way with and without a binder.
	reason, ownPage := ownPageRequestRefusal(c)
	if !ownPage && handler.requestOIDCBinder(c, time.Now()) != "" {
		handler.logSecurityEvent(c, "auth.oidc_start", "denied", securityEventField("reason", reason))
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	state, err := newOIDCAuthState(time.Now())
	if err != nil {
		// codecov:ignore:start -- defensive: newOIDCAuthState fails only on a crypto/rand error
		spec := authOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, "auth.oidc_start", spec)
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
		// codecov:ignore:end
	}
	if err := handler.setOIDCStateCookie(c, state); err != nil {
		spec := authOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, "auth.oidc_start", spec)
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	// Drop any in-flight step-up, the mirror of what the three step-up starts
	// already do to this flow's own state cookie. The callback dispatches on
	// the step-up cookie's PRESENCE and spends it only for a callback whose
	// state matches, so a step-up the owner abandoned at the provider takes
	// every sign-in return for its own and refuses it — for the cookie's whole
	// ten minutes, on a flash channel /login does not render.
	//
	// The hand-off parked by a cross-site return goes with it. It cannot take
	// this callback — it is scoped to the continue route — but it carries the
	// same owner and an unspent code, and a session that lapsed rather than
	// being signed out never passed through clearSessionEndCookies. Without
	// this, signing in again is enough to finish a step-up the previous session
	// abandoned.
	//
	// Only a start from the app's own page may drop them. This GET is a safe
	// method the CSRF middleware never validates, so any site can navigate the
	// owner here; clearing on that request would let a stranger cancel the
	// step-up the callback refuses to let it cancel. A step-up the owner
	// abandoned still lapses on its own ten-minute bound.
	if ownPage {
		handler.clearOIDCStepupCookie(c)
		handler.clearOIDCStepupContinuationCookie(c)
	}

	ctx, cancel := oidcRequestContext(c)
	defer cancel()

	authURL, err := handler.oidcService.StartAuth(ctx, state.State, state.Nonce, state.CodeVerifier)
	if err != nil {
		handler.clearOIDCStateCookie(c)
		spec := mapAuthOIDCError(err)
		handler.logSecurityError(c, "auth.oidc_start", spec)
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	handler.logSecurityEvent(c, "auth.oidc_start", "success")
	return c.Redirect().Status(fiber.StatusTemporaryRedirect).To(authURL)
}

func (handler *Handler) CompleteOIDCLogin(c fiber.Ctx) error {
	// Step-up re-auth (e.g. enabling local password on OIDC-only account)
	// reuses the same /auth/oidc/callback path as ordinary login but carries
	// a distinct sealed cookie identifying the purpose and the originating
	// user. Dispatching off cookie presence avoids registering a second
	// redirect URI at every provider operators have to manage.
	//
	// The bound is evaluated once, by the reader. peekOIDCStepupCookie answers
	// with the zero state for every value it refuses — and retracts that value
	// in this response — so asking validAt again here would be a second
	// refusal site in a handler that cannot know whether anything was
	// presented, and so cannot retract what it turned down. The zero state is
	// self-identifying: no payload the reader honours has an empty State.
	if stepupState := handler.peekOIDCStepupCookie(c); stepupState.State != "" {
		exchange := handler.oidcCallbackExchangeFromRequest(c)
		// The cookie is spent only for a callback that answers THIS flow. A
		// request whose state does not match is not the owner's return trip —
		// and since the cookie is SameSite=None, any site can cause one — so
		// consuming it there would let a stranger cancel a step-up in
		// progress. It stays put, bounded by its own ten-minute expiry.
		if !stepupState.matchesState(exchange.State) {
			return handler.refuseOIDCStepupCallback(c, stepupActionForPurpose(stepupState), authOIDCAuthenticationFailedErrorSpec())
		}
		handler.clearOIDCStepupCookie(c)

		// A provider on another site posts the callback cross-site, where
		// SameSite=Lax withholds the session cookie — and every completion
		// below resolves the owner from that session. Hand the validated
		// exchange to a same-origin GET, which Lax does deliver to.
		if callbackArrivedCrossSite(c) {
			return handler.bounceStepupToSameSiteContinue(c, stepupState, exchange)
		}
		return handler.dispatchStepupCompletion(c, stepupState, exchange)
	}

	oidcState := handler.peekOIDCStateCookie(c)
	callbackState := handler.oidcCallbackValue(c, "state")
	code := handler.oidcCallbackValue(c, "code")
	// The same single evaluation as the step-up above: peekOIDCStateCookie has
	// applied the bound and retracted what it refused, so this handler asks
	// only whether a payload came back. The emptiness check stays ahead of the
	// match — a zero state would otherwise compare equal to a callback that
	// carries no state at all.
	if oidcState.State == "" || !oidcState.matchesState(callbackState) {
		// Same rule as the step-up above: a sign-in the owner is in the middle
		// of is not cancelled by someone else's request to this path. The reply
		// is the same for both causes; only the audit line tells a callback that
		// arrived with no usable state cookie (absent, expired or unopenable) from
		// one whose state does not match the cookie's.
		spec := authOIDCAuthenticationFailedErrorSpec()
		cause := "state_mismatch"
		if oidcState.State == "" {
			cause = "state_missing"
		}
		handler.logSecurityError(c, "auth.oidc_callback", spec, securityEventField("cause", cause))
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
	handler.clearOIDCStateCookie(c)
	if handler.oidcCallbackValue(c, "error") != "" {
		spec := authOIDCUnavailableErrorSpec()
		handler.logSecurityError(c, "auth.oidc_callback", spec, securityEventField("cause", "provider_error"))
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	ctx, cancel := oidcRequestContext(c)
	defer cancel()

	result, err := handler.oidcService.Authenticate(ctx, code, oidcState.CodeVerifier, oidcState.Nonce, time.Now())
	if errors.Is(err, services.ErrOIDCLinkRequiresConfirmation) {
		// The service resolved a fresh (issuer, subject) to a pre-existing local
		// user by email but the pair has never been linked. Auto-linking here
		// would let a malicious or sloppy upstream IdP take over the account by
		// asserting a verified email it does not control, so this fails closed —
		// no pending-link cookie is minted, for any account, in any
		// configuration (#701) — and the only two ways to complete the link are
		// the authenticated Settings step-up
		// (StartOIDCIdentityLinkStepup/completeOIDCIdentityLinkStepup) and the
		// operator command `ovumcy link-oidc-identity`.
		//
		// The reply is the ErrOIDCAccountUnavailable one, byte for byte: a
		// distinct reply would tell any user of the configured IdP whether a
		// local account holds the asserted email (WEB-360). Only the audit
		// line, which the operator alone reads, names the cause.
		spec := authOIDCAccountUnavailableErrorSpec()
		handler.logSecurityError(c, "auth.oidc_callback", spec, securityEventField("cause", "link_required"))
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
	if err != nil {
		spec := mapAuthOIDCError(err)
		var fields []SecurityEventField
		switch {
		case errors.Is(err, services.ErrOIDCAccountUnavailable) && errors.Is(err, services.ErrAuthRegistrationDisabled):
			fields = append(fields, securityEventField("cause", "registration_closed"))
		case errors.Is(err, services.ErrOIDCAccountUnavailable):
			fields = append(fields, securityEventField("cause", "account_unavailable"))
		case errors.Is(err, security.ErrOIDCIDTokenForeignAudience):
			fields = append(fields, securityEventField("cause", "foreign_audience"))
		case errors.Is(err, security.ErrOIDCIDTokenIssuerMismatch):
			fields = append(fields, securityEventField("cause", "issuer_mismatch"))
		case errors.Is(err, security.ErrOIDCIDTokenSignatureInvalid):
			fields = append(fields, securityEventField("cause", "signature_invalid"))
		case errors.Is(err, security.ErrOIDCIDTokenExpired):
			fields = append(fields, securityEventField("cause", "expired"))
		case errors.Is(err, security.ErrOIDCIDTokenNonceMismatch):
			fields = append(fields, securityEventField("cause", "nonce"))
		case errors.Is(err, security.ErrOIDCIDTokenAudienceMismatch):
			fields = append(fields, securityEventField("cause", "audience"))
		case errors.Is(err, security.ErrOIDCTokenExchangeFailed):
			fields = append(fields, securityEventField("cause", "exchange"))
		case errors.Is(err, security.ErrOIDCProviderUnreachable):
			fields = append(fields, securityEventField("cause", "provider_unreachable"))
		case errors.Is(err, security.ErrOIDCDiscoveryInvalid):
			fields = append(fields, securityEventField("cause", "discovery_invalid"))
		case errors.Is(err, security.ErrOIDCIDTokenMalformed):
			fields = append(fields, securityEventField("cause", "malformed"))
		case errors.Is(err, services.ErrOIDCCallbackInvalid):
			fields = append(fields, securityEventField("cause", "code_missing"))
		}
		handler.logSecurityError(c, "auth.oidc_callback", spec, fields...)
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	if result.RequiresPasswordReset {
		// Reached only because an operator flagged the account
		// (MustChangePassword). This branch is reached without ever checking a
		// local password — the OIDC exchange above is the only factor so far —
		// so the token carries the forced-from-OIDC purpose, the one the redeem
		// gate lets bypass the instance-wide local-sign-in toggle.
		//
		// With TOTP on, that one factor is not enough to mint it: the owner
		// clears the second factor first, on the challenge page, and only that
		// challenge mints the token (VerifyTOTPLogin → completeForcedReset).
		// SignInStop runs before the challenge is raised, so a reset that could
		// never be issued (no local password, no code that could pass) is
		// refused here rather than after the owner has typed a code.
		if result.RequiresTOTP {
			if stop := handler.oidcService.SignInStop(result.User); stop != nil {
				spec := mapForcedOIDCResetIssueError(stop)
				handler.logSecurityError(c, "auth.oidc_callback", spec, forcedOIDCResetStopFields(stop)...)
				handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
				return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
			}
			if err := handler.setForcedOIDCResetPendingCookie(c, result.User.ID, result.User.AuthSessionVersion); err != nil {
				// codecov:ignore:start -- defensive: the sealed cookie writer fails only on an AEAD seal error
				spec := authSessionCreateErrorSpec()
				handler.logSecurityError(c, "auth.oidc_callback", spec)
				handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
				return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
				// codecov:ignore:end
			}
			handler.logSecurityEvent(c, "auth.oidc_callback", "totp_required", securityEventField("cause", result.ResetCause))
			return c.Redirect().Status(fiber.StatusSeeOther).To("/auth/2fa")
		}
		if spec, fields, err := handler.issueForcedReset(c, &result.User, services.PasswordResetTokenPurposeForcedOIDC, ""); err != nil {
			handler.logSecurityError(c, "auth.oidc_callback", spec, fields...)
			handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
			return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
		}
		handler.logSecurityEvent(c, "auth.oidc_callback", "reset_required", securityEventField("cause", result.ResetCause))
		return c.Redirect().Status(fiber.StatusSeeOther).To("/reset-password")
	}

	// Session issuance parity with the local login path
	// (handlers_auth_session_login.go): a linked identity re-authenticating
	// here must clear the same second factor an ordinary sign-in would, gated
	// on the same OIDCLoginService.Authenticate-computed signal the local
	// path uses (RequiresTOTP, not the raw TOTPEnabled flag). A forced reset
	// on a TOTP account took its own challenge above.
	if result.RequiresTOTP {
		// No session id exists yet to key result.Logout by — setAuthCookie
		// below is exactly what this branch is deferring — so a non-nil
		// Logout is staged under a freshly minted opaque id instead, and only
		// that id (never end_session_endpoint or id_token_hint) travels in
		// the sealed pending-TOTP cookie. VerifyTOTPLogin relocates the row
		// onto the real session id once the challenge succeeds
		// (handlers_auth_2fa.go); an OIDC login with no logout state to carry
		// leaves the id empty, same as a local login.
		var oidcLogoutStateID string
		if result.Logout != nil {
			pendingID, genErr := services.GenerateAuthSessionID()
			if genErr != nil {
				// codecov:ignore:start -- defensive: crypto/rand failure
				spec := authSessionCreateErrorSpec()
				handler.logSecurityError(c, "auth.oidc_callback", spec)
				handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
				return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
				// codecov:ignore:end
			}
			if err := handler.oidcLogoutStateSvc.Save(c.Context(), pendingID, *result.Logout, time.Now()); err != nil {
				// codecov:ignore:start -- defensive: fails only on a storage error
				spec := authSessionCreateErrorSpec()
				handler.logSecurityError(c, "auth.oidc_callback", spec)
				handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
				return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
				// codecov:ignore:end
			}
			oidcLogoutStateID = pendingID
		}
		if err := handler.setTOTPPendingCookie(c, result.User.ID, result.User.AuthSessionVersion, false, oidcLogoutStateID); err != nil {
			// codecov:ignore:start -- defensive: the sealed cookie writer fails only on an AEAD seal error
			spec := authSessionCreateErrorSpec()
			handler.logSecurityError(c, "auth.oidc_callback", spec)
			handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
			return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
			// codecov:ignore:end
		}
		handler.logSecurityEvent(c, "auth.oidc_callback", "totp_required")
		return c.Redirect().Status(fiber.StatusSeeOther).To("/auth/2fa")
	}

	sessionID, err := handler.setAuthCookie(c, &result.User, false)
	if err != nil {
		spec := authSessionCreateErrorSpec()
		var fields []SecurityEventField
		if errors.Is(err, services.ErrAuthUnsupportedRole) {
			spec = authOIDCAccountUnavailableErrorSpec()
			fields = append(fields, securityEventField("cause", "unsupported_role"))
		}
		handler.logSecurityError(c, "auth.oidc_callback", spec, fields...)
		handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
	handler.clearOIDCLogoutBridgeCookie(c)
	if result.Logout != nil {
		if err := handler.oidcLogoutStateSvc.Save(c.Context(), sessionID, *result.Logout, time.Now()); err != nil { // codecov:ignore -- OIDC logout-state save error; covered by the e2e OIDC lanes
			spec := authSessionCreateErrorSpec()
			handler.logSecurityError(c, "auth.oidc_callback", spec)
			// The session issued a few lines up is torn down again, and
			// setAuthCookie has already written `ovumcy_lang` from the account it
			// was issued for. Retracting only the sealed cookies would leave that
			// trace on the browser for a sign-in that did not happen — so this
			// teardown clears exactly what the deliberate ends clear.
			handler.clearSessionEndCookies(c)
			handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
			return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
		}
	} else {
		_ = handler.oidcLogoutStateSvc.Delete(c.Context(), sessionID, result.User.ID)
		handler.clearOIDCLogoutBridgeCookie(c)
	}

	handler.logSecurityEvent(
		c,
		"auth.oidc_callback",
		"success",
		securityEventField("newly_linked", boolString(result.NewlyLinked)),
	)
	return c.Redirect().Status(fiber.StatusSeeOther).To(services.PostLoginRedirectPath(&result.User))
}

// moveOIDCLogoutState relocates one owner's provider-logout material from
// oldSessionID (an opaque id minted only to key the row before a real session
// existed — see the RequiresTOTP branch in CompleteOIDCLogin above) onto
// newSessionID, the session id the TOTP challenge just minted
// (handlers_auth_2fa.go). Its only production caller reaches this having
// Saved oldSessionID's row itself a few minutes earlier in the same
// pending-TOTP window, so the not-found, invalid-state and storage-error
// arms below are not expected to fire in practice — but the function takes
// plain arguments and a *Handler wired to a stub store drives each of them
// directly (handlers_auth_oidc_move_logout_state_test.go), so none of it is
// suppressed here.
func (handler *Handler) moveOIDCLogoutState(ctx context.Context, oldSessionID string, newSessionID string, userID uint, now time.Time) error {
	if handler == nil || handler.oidcLogoutStateSvc == nil {
		return nil
	}
	oldSessionID = strings.TrimSpace(oldSessionID)
	newSessionID = strings.TrimSpace(newSessionID)
	if oldSessionID == "" || newSessionID == "" || oldSessionID == newSessionID {
		return nil
	}

	logoutState, found, err := handler.oidcLogoutStateSvc.Load(ctx, oldSessionID, userID, now)
	if err != nil || !found {
		return err
	}
	if !validOIDCLogoutState(logoutState, handler.oidcIssuerURL()) {
		return handler.oidcLogoutStateSvc.Delete(ctx, oldSessionID, userID)
	}
	if err := handler.oidcLogoutStateSvc.Save(ctx, newSessionID, logoutState, now); err != nil {
		return err
	}
	return handler.oidcLogoutStateSvc.Delete(ctx, oldSessionID, userID)
}

func oidcRequestContext(c fiber.Ctx) (context.Context, context.CancelFunc) {
	base := c.Context()
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(base, oidcExternalRequestTimeout)
}

func boolString(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// oidcSameOriginRedirectInterstitial returns a minimal same-origin HTML
// document that bounces the browser to target via a meta-refresh. A browser
// form submission cannot 3xx-redirect straight to the cross-origin IdP: the
// page CSP pins form-action to 'self', and Chromium enforces that across the
// whole redirect chain of a form navigation, so a cross-origin hop aborts as
// net::ERR_ABORTED. Returning a same-origin 200 whose meta-refresh performs the
// hop keeps the cross-origin navigation out of the form submission — where
// form-action does not apply — the same technique the provider-logout bridge
// uses. target is server-built and never user input, but its origin is not all
// local configuration: the authorize URL comes from the provider's discovery
// document and the end-session URL from the stored logout state, so it is
// HTML-escaped for the attribute context rather than trusted.
func oidcSameOriginRedirectInterstitial(target string) string {
	return `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="0; url=` +
		html.EscapeString(target) + `"></head><body></body></html>`
}

// respondOIDCSameOriginHandoff answers with that interstitial, and is the only
// way the OIDC handlers emit it. The INBOUND direction needs it for a second
// reason the comment above does not cover: the recovery-code reveal the
// enrollment callback ends on claims the account's one-time reveal mark, only a
// same-origin initiator may spend it, and Sec-Fetch-Site is computed over the
// whole redirect chain — which a provider callback starts off-origin, so a 303
// from there is refused. Naming the answer is also what lets the step-up
// terminal guard tell it from a bare c.SendString, which is not a way back to a
// page (allowedStepupCompletionTerminals).
//
// The interstitial's own URL can be a query-mode callback carrying the
// authorization code, and the meta refresh would hand that URL on as the next
// request's Referer, into any proxy log that records it. The page has no form,
// so no-referrer here costs the CSRF check nothing; the first-party guard on the
// target reads Sec-Fetch-Site, never the Referer.
func respondOIDCSameOriginHandoff(c fiber.Ctx, target string) error {
	c.Set(fiber.HeaderReferrerPolicy, "no-referrer")
	return sendHTMLFragment(c, oidcSameOriginRedirectInterstitial(target))
}

func (handler *Handler) ShowOIDCLogoutBridge(c fiber.Ctx) error {
	if !handler.readOIDCLogoutBridgeCookie(c, time.Now()).validAt(time.Now()) {
		handler.clearOIDCLogoutBridgeCookie(c)
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	return sendHTMLFragment(c, `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="0; url=`+oidcLogoutBridgeRedirectPath+`"></head><body></body></html>`)
}

func (handler *Handler) RedirectOIDCLogout(c fiber.Ctx) error {
	bridgePayload := handler.readOIDCLogoutBridgeCookie(c, time.Now())
	handler.clearOIDCLogoutBridgeCookie(c)
	if !bridgePayload.validAt(time.Now()) {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	// This route carries no session — it runs after the auth cookie is gone —
	// so the owner it acts for comes from the sealed bridge cookie, which names
	// it alongside the session id. The pair is what resolves the row: a payload
	// carrying one owner cannot reach another owner's end-session material, and
	// one naming no owner never got past validAt above.
	logoutState, found, err := handler.oidcLogoutStateSvc.Consume(c.Context(), bridgePayload.SessionID, bridgePayload.UserID, time.Now())
	if err != nil || !found {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
	providerLogoutURL := handler.providerLogoutRedirectURLFromState(logoutState)
	if providerLogoutURL == "" {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To(providerLogoutURL)
}

// issueForcedReset mints a forced reset token of purpose for user and seals it
// into the reset cookie; secondFactor names the factor its challenge passed
// with, "" for an account without TOTP, where none was asked. The token is
// bound to the stored password fingerprint, so an account with no local
// password (OIDC-provisioned) cannot be issued one; its way back is the
// operator path, `ovumcy reset-password --full` (docs/self-hosted.md).
// SignInStop names that refusal before any token is attempted; the link
// refusal reads the same predicate (claimedElsewhereError).
func (handler *Handler) issueForcedReset(c fiber.Ctx, user *models.User, purpose string, secondFactor string) (APIErrorSpec, []SecurityEventField, error) {
	issueErr := handler.oidcService.SignInStop(*user)
	var token string
	if issueErr == nil {
		if secondFactor == "" {
			token, issueErr = handler.passwordResetSvc.IssueResetTokenForUser(handler.secretKey, user, purpose, resetTokenTTL, time.Now())
		} else {
			token, issueErr = handler.passwordResetSvc.IssueForcedResetTokenAfterSecondFactor(handler.secretKey, user, purpose, secondFactor, resetTokenTTL, time.Now())
		}
	}
	if issueErr != nil {
		return mapForcedOIDCResetIssueError(issueErr), forcedOIDCResetStopFields(issueErr), issueErr
	}
	if err := handler.setResetPasswordCookie(c, token); err != nil {
		return authResetTokenCreateErrorSpec(), nil, err // codecov:ignore -- defensive: the reset cookie setter fails only on an AEAD seal error
	}
	return APIErrorSpec{}, nil, nil
}

func forcedOIDCResetStopFields(err error) []SecurityEventField {
	switch {
	case errors.Is(err, services.ErrPasswordResetTokenInvalidPasswordState):
		return []SecurityEventField{securityEventField("cause", "no_local_password")}
	case errors.Is(err, services.ErrOIDCAccountUnavailable):
		return []SecurityEventField{securityEventField("cause", "account_unavailable")}
	}
	return nil
}
