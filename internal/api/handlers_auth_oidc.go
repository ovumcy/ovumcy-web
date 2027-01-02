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
	// RefuseUnclickedSSORequests asks the same ahead of the rate limiter; the
	// rule is repeated here so the route does not depend on how it is mounted.
	if reason, ownPage := ssoStartRefusal(c); !ownPage {
		return handler.refuseSSORequest(c, "auth.oidc_start", reason)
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

	// Drop any in-flight step-up, the mirror of what every step-up start
	// already does to this flow's own state cookie. The callback dispatches on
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
	// Only a start from the app's own page gets this far. Any site can navigate
	// the owner to this GET, so clearing ahead of that check would let a
	// stranger cancel the step-up the callback refuses to let it cancel.
	handler.clearOIDCStepupCookie(c)
	handler.clearOIDCStepupContinuationCookie(c)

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
		return handler.completeStepupReturn(c, stepupState)
	}
	return handler.completeOIDCSignIn(c)
}

// completeStepupReturn is the callback's answer to a confirmation asked from
// Settings: it matches the state, spends the cookie and hands the exchange to
// the purpose that asked.
func (handler *Handler) completeStepupReturn(c fiber.Ctx, stepupState oidcStepupState) error {
	exchange := handler.oidcCallbackExchangeFromRequest(c)
	// The cookie is spent only for a callback that answers THIS flow. A
	// request whose state does not match is not the owner's return trip —
	// and since the cookie is SameSite=None, any site can cause one — so
	// consuming it there would let a stranger cancel a step-up in
	// progress. It stays put, bounded by its own ten-minute expiry.
	if !stepupState.matchesState(exchange.State) {
		return handler.refuseOIDCStepupCallback(c, stepupActionForPurpose(stepupState), settingsOIDCAuthenticationFailedErrorSpec())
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

// completeOIDCSignIn is the callback's answer to a sign-in: it matches the
// state, spends the cookie and exchanges the code for an account. What that
// account still owes before it gets a session is finishOIDCSignIn's.
func (handler *Handler) completeOIDCSignIn(c fiber.Ctx) error {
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
		cause := "state_mismatch"
		if oidcState.State == "" {
			cause = "state_missing"
		}
		return handler.refuseOIDCCallback(c, authOIDCAuthenticationFailedErrorSpec(), securityEventField("cause", cause))
	}
	handler.clearOIDCStateCookie(c)
	if handler.oidcCallbackValue(c, "error") != "" {
		return handler.refuseOIDCCallback(c, authOIDCUnavailableErrorSpec(), securityEventField("cause", "provider_error"))
	}

	ctx, cancel := oidcRequestContext(c)
	defer cancel()

	result, err := handler.oidcService.Authenticate(ctx, code, oidcState.CodeVerifier, oidcState.Nonce, time.Now())
	accountEmail := result.User.Email
	if err != nil {
		accountEmail = result.RefusedAccountEmail
	}
	handler.noteAuditAccount(c, services.NormalizeAuthEmail(accountEmail))
	if errors.Is(err, services.ErrOIDCLinkRequiresConfirmation) {
		// The service resolved a fresh (issuer, subject) to a pre-existing local
		// user by email but the pair has never been linked. Auto-linking here
		// would let a malicious or sloppy upstream IdP take over the account by
		// asserting a verified email it does not control, so this fails closed —
		// no pending-link cookie is minted, for any account, in any
		// configuration (#701) — and the only two ways to complete the link are
		// the authenticated Settings step-up, confirmed by the owner
		// (StartOIDCIdentityLinkStepup, then ConfirmOIDCIdentityLink), and the
		// operator command `ovumcy link-oidc-identity`.
		//
		// The reply is the ErrOIDCAccountUnavailable one, byte for byte: a
		// distinct reply would tell any user of the configured IdP whether a
		// local account holds the asserted email (WEB-360). Only the audit
		// line, which the operator alone reads, names the cause.
		return handler.refuseOIDCCallback(c, authOIDCAccountUnavailableErrorSpec(), securityEventField("cause", "link_required"))
	}
	if err != nil {
		return handler.refuseOIDCCallback(c, mapAuthOIDCError(err), oidcSignInFailureFields(err)...)
	}
	return handler.finishOIDCSignIn(c, result)
}

// finishOIDCSignIn takes an account the provider has vouched for to what it
// still owes: a forced reset, the second factor, or nothing, which is a
// session. The provider is one factor; no branch here may count it as two.
func (handler *Handler) finishOIDCSignIn(c fiber.Ctx, result services.OIDCLoginResult) error {
	if result.RequiresPasswordReset {
		// Reached only because an operator flagged the account
		// (MustChangePassword). This branch is reached without ever checking a
		// local password — the provider's exchange is the only factor so far —
		// so the token carries the forced-from-OIDC purpose, the one the redeem
		// gate lets bypass the instance-wide local-sign-in toggle.
		//
		// With TOTP on, that one factor is not enough to mint it: the owner
		// clears the second factor first, on the challenge page, and only that
		// challenge mints the token (VerifyTOTPLogin → completeForcedReset).
		// SignInStop runs before the challenge is raised, so a reset that could
		// never be issued (an unsupported role, no code that could pass) is
		// refused here rather than after the owner has typed a code.
		if result.RequiresTOTP {
			if stop := handler.oidcService.SignInStop(result.User); stop != nil {
				return handler.refuseOIDCCallback(c, mapForcedOIDCResetIssueError(stop), forcedOIDCResetStopFields(stop)...)
			}
			if err := handler.setForcedOIDCResetPendingCookie(c, result.User.ID, result.User.AuthSessionVersion); err != nil {
				return handler.refuseOIDCCallback(c, authSessionCreateErrorSpec()) // codecov:ignore -- defensive: the sealed cookie writer fails only on an AEAD seal error
			}
			handler.logSecurityEvent(c, "auth.oidc_callback", "totp_required", securityEventField("cause", result.ResetCause))
			return c.Redirect().Status(fiber.StatusSeeOther).To("/auth/2fa")
		}
		if spec, fields, err := handler.issueForcedReset(c, &result.User, services.PasswordResetTokenPurposeForcedOIDC, ""); err != nil {
			return handler.refuseOIDCCallback(c, spec, fields...)
		}
		handler.logSecurityEvent(c, "auth.oidc_callback", "reset_required", securityEventField("cause", result.ResetCause))
		return c.Redirect().Status(fiber.StatusSeeOther).To("/reset-password")
	}

	// Session issuance parity with the local login path
	// (handlers_auth_session_login.go): a linked identity re-authenticating
	// here must clear the same second factor an ordinary sign-in would, gated
	// on the RequiresTOTP its service computed, as the local path is on
	// LoginResult's, not on the raw TOTPEnabled flag. A forced reset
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
				return handler.refuseOIDCCallback(c, authSessionCreateErrorSpec()) // codecov:ignore -- defensive: crypto/rand failure
			}
			if err := handler.oidcLogoutStateSvc.Save(c.Context(), pendingID, *result.Logout, time.Now()); err != nil {
				return handler.refuseOIDCCallback(c, authSessionCreateErrorSpec())
			}
			oidcLogoutStateID = pendingID
		}
		if err := handler.setTOTPPendingCookie(c, result.User.ID, result.User.AuthSessionVersion, false, oidcLogoutStateID); err != nil {
			return handler.refuseOIDCCallback(c, authSessionCreateErrorSpec()) // codecov:ignore -- defensive: the sealed cookie writer fails only on an AEAD seal error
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
		return handler.refuseOIDCCallback(c, spec, fields...)
	}
	handler.clearOIDCLogoutBridgeCookie(c)
	if result.Logout != nil {
		if err := handler.oidcLogoutStateSvc.Save(c.Context(), sessionID, *result.Logout, time.Now()); err != nil {
			spec := authSessionCreateErrorSpec()
			handler.logSecurityError(c, "auth.oidc_callback", spec)
			// The one refusal that is not refuseOIDCCallback: the message has to
			// be written after the retraction below, which clears it too.
			//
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

// refuseOIDCCallback turns a provider sign-in away: the audit line says why in
// fields, the browser goes back to /login with spec's message and nothing that
// carries the sign-in on.
func (handler *Handler) refuseOIDCCallback(c fiber.Ctx, spec APIErrorSpec, fields ...SecurityEventField) error {
	handler.logSecurityError(c, "auth.oidc_callback", spec, fields...)
	handler.setCSRFExemptFlashCookie(c, FlashPayload{AuthError: spec.Key})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
}

// oidcSignInFailureFields names, for the audit line alone, why the exchange or
// the account it resolved to refused the sign-in. A failure it does not know
// gets no cause. The first match wins, so a narrower cause stands before the
// one it is joined with.
func oidcSignInFailureFields(err error) []SecurityEventField {
	var cause string
	switch {
	case errors.Is(err, services.ErrOIDCAccountUnavailable) && errors.Is(err, services.ErrAuthRegistrationDisabled):
		cause = "registration_closed"
	case errors.Is(err, services.ErrOIDCAccountUnavailable):
		cause = "account_unavailable"
	case errors.Is(err, security.ErrOIDCIDTokenForeignAudience):
		cause = "foreign_audience"
	case errors.Is(err, security.ErrOIDCIDTokenIssuerMismatch):
		cause = "issuer_mismatch"
	case errors.Is(err, security.ErrOIDCIDTokenSignatureInvalid):
		cause = "signature_invalid"
	case errors.Is(err, security.ErrOIDCIDTokenExpired):
		cause = "expired"
	case errors.Is(err, security.ErrOIDCIDTokenNonceMismatch):
		cause = "nonce"
	case errors.Is(err, security.ErrOIDCIDTokenAudienceMismatch):
		cause = "audience"
	case errors.Is(err, security.ErrOIDCTokenExchangeFailed):
		cause = "exchange"
	case errors.Is(err, security.ErrOIDCProviderUnreachable):
		cause = "provider_unreachable"
	case errors.Is(err, security.ErrOIDCDiscoveryInvalid):
		cause = "discovery_invalid"
	case errors.Is(err, security.ErrOIDCIDTokenMalformed):
		cause = "malformed"
	case errors.Is(err, services.ErrOIDCCallbackInvalid):
		cause = "code_missing"
	default:
		return nil
	}
	return []SecurityEventField{securityEventField("cause", cause)}
}

// moveOIDCLogoutState relocates one owner's provider-logout material from
// oldSessionID (an opaque id minted only to key the row before a real session
// existed — see the RequiresTOTP branch in finishOIDCSignIn above) onto
// newSessionID, the session id the TOTP challenge just minted
// (handlers_auth_2fa.go). Its only production caller, VerifyTOTPLogin, reaches
// this after finishOIDCSignIn saved oldSessionID's row a few minutes earlier in
// the same pending-TOTP window, so the not-found, invalid-state and storage-error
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
// document, so it is HTML-escaped for the attribute context rather than trusted.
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
	providerLogoutURL, reason := "", "provider sign out address unavailable"
	switch {
	case err != nil:
		reason = "provider sign out state unavailable"
	case !found:
		reason = "provider sign out state missing"
	default:
		providerLogoutURL = handler.providerLogoutRedirectURLFromState(logoutState)
	}
	if providerLogoutURL == "" {
		// The browser lands on /login either way, so the line is the only sign
		// that the session at the provider is still open.
		handler.logSecurityEvent(c, "auth.logout", "provider_logout_failed", securityEventField("reason", reason))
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
// Before any token is attempted SignInStop refuses an unsupported role and a
// second factor no code could pass; the link refusal reads the same predicate
// (claimedElsewhereError).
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
