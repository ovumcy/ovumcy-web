package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var authCookieSpec = sealedCookieSpec{name: authCookieName, path: "/"}

func (handler *Handler) setAuthCookie(c fiber.Ctx, user *models.User, rememberMe bool) (string, error) {
	session, err := handler.prepareAuthCookie(user, rememberMe)
	if err != nil {
		return "", err
	}
	return handler.writeAuthCookie(c, user, session), nil
}

// preparedSession is a session minted and sealed but not yet handed to the
// browser: everything in issuing one that can fail has already happened.
type preparedSession struct {
	cookie    sealedCookie
	sessionID string
}

func (handler *Handler) prepareAuthCookie(user *models.User, rememberMe bool) (preparedSession, error) {
	tokenTTL := defaultAuthTokenTTL
	if rememberMe {
		tokenTTL = handler.rememberMeLifetime()
	}
	return handler.prepareAuthCookieWithTTL(user, rememberMe, tokenTTL)
}

func (handler *Handler) prepareAuthCookieWithTTL(user *models.User, rememberMe bool, tokenTTL time.Duration) (preparedSession, error) {
	token, sessionID, err := handler.buildTokenWithSessionID(user, tokenTTL)
	if err != nil {
		return preparedSession{}, err
	}
	return handler.sealPreparedSession(token, sessionID, rememberMe, tokenTTL)
}

// prepareRotationAuthCookie is prepareAuthCookie for a session sealed before the
// write that entitles the browser to it: the registry row is left in pending. A
// rotating write inserts it in its own transaction, and a failed insert rolls
// the rotation back; the register pickup inserts it once its grant is spent.
func (handler *Handler) prepareRotationAuthCookie(user *models.User, rememberMe bool, pending *models.PendingAuthSession) (preparedSession, error) {
	tokenTTL := defaultAuthTokenTTL
	if rememberMe {
		tokenTTL = handler.rememberMeLifetime()
	}
	token, sessionID, row, err := handler.mintSessionToken(user, tokenTTL)
	if err != nil {
		return preparedSession{}, err
	}
	pending.Row = &row
	return handler.sealPreparedSession(token, sessionID, rememberMe, tokenTTL)
}

func (handler *Handler) sealPreparedSession(token string, sessionID string, rememberMe bool, tokenTTL time.Duration) (preparedSession, error) {
	// Session-scoped unless remember-me: a zero expires keeps the cookie
	// for the browser session while the token payload carries its own TTL.
	var expires time.Time
	if rememberMe {
		expires = time.Now().Add(tokenTTL)
	}
	cookie, err := handler.sealCookie(authCookieSpec, []byte(token), expires)
	if err != nil {
		return preparedSession{}, err
	}
	return preparedSession{cookie: cookie, sessionID: sessionID}, nil
}

// SetRememberMeTTLDays sets the lifetime of a remember-me sign-in, and the
// session service's ceiling with it: while the value stays lowered, a session
// issued under a longer one is refused on its next request (a filter, not a
// revocation — raising the value back admits it again). A value outside
// [RememberMeTTLDaysMin, RememberMeTTLDaysMax] is refused, not clamped.
func (handler *Handler) SetRememberMeTTLDays(days int) error {
	if days < RememberMeTTLDaysMin || days > RememberMeTTLDaysMax {
		return fmt.Errorf("remember-me lifetime of %d days is outside [%d, %d]", days, RememberMeTTLDaysMin, RememberMeTTLDaysMax)
	}
	handler.rememberMeTTL = time.Duration(days) * 24 * time.Hour
	if handler.authService != nil {
		handler.authService.ConfigureMaxSessionLifetime(handler.rememberMeTTL)
	}
	return nil
}

// SetSessionIdleTimeouts sets how long an ordinary and a remembered session may
// go unused. Zero turns that limit off; any other value outside its bounds is
// refused, not clamped.
func (handler *Handler) SetSessionIdleTimeouts(ordinary time.Duration, remembered time.Duration) error {
	if !sessionIdleTimeoutAllowed(ordinary, SessionIdleTimeoutMax) || !sessionIdleTimeoutAllowed(remembered, RememberMeIdleTimeoutMax) {
		return fmt.Errorf("session idle timeouts %s and %s must be 0 or at least %s, up to %s and %s", ordinary, remembered, SessionIdleTimeoutMin, SessionIdleTimeoutMax, RememberMeIdleTimeoutMax)
	}
	handler.authService.ConfigureSessionIdleLimits(models.AuthSessionIdleLimits{Ordinary: ordinary, Remembered: remembered})
	return nil
}

func sessionIdleTimeoutAllowed(timeout time.Duration, longest time.Duration) bool {
	return timeout == 0 || (timeout >= SessionIdleTimeoutMin && timeout <= longest)
}

// sessionEpoch is the epoch every sealed payload that carries a session version
// is written under. It comes from the auth service, which refuses an empty one,
// so a payload is never sealed without it.
func (handler *Handler) sessionEpoch() (string, error) {
	return handler.authService.SessionEpoch()
}

// sessionEpochCurrent reports whether a payload's epoch is the one in force.
// A missing claim, an unconfigured service and a mismatch all answer false.
func (handler *Handler) sessionEpochCurrent(claimed string) bool {
	return handler.authService.SessionEpochCurrent(claimed)
}

// rememberMeLifetime falls back to the default for a Handler built without
// NewHandler, where the field is zero and would otherwise mint a cookie that
// expires on issue.
func (handler *Handler) rememberMeLifetime() time.Duration {
	if handler.rememberMeTTL <= 0 {
		return rememberAuthTokenTTL
	}
	return handler.rememberMeTTL
}

func (handler *Handler) writeAuthCookie(c fiber.Ctx, user *models.User, session preparedSession) string {
	// A session the browser already holds is ended the moment its replacement is
	// handed out (ASVS V7.2.4), whatever path issued the new one.
	handler.revokePriorBrowserSession(c)
	handler.writeSealed(c, session.cookie)
	handler.applyStoredLanguage(c, user)
	return session.sessionID
}

// applyStoredLanguage re-issues the language cookie from the account's stored
// interface language, so a device that has no cookie — a fresh browser, a
// cleared cookie jar, a second machine — is served the language its owner chose
// instead of falling back to Accept-Language.
//
// It sits inside writeAuthCookie on purpose. Every session-issue path writes
// through that one helper — setAuthCookie (password login, TOTP challenge
// completion, OIDC callback, register pickup, recovery sign-in, and the
// in-place re-issue after a security-posture change) and the
// recovery-code rotations that seal their session before committing — so the
// preference cannot hold on one of them and silently not on the next one added.
//
// An empty column means the owner never chose a language: nothing is written,
// and resolveRequestLanguage keeps deciding exactly as it did before the column
// existed. An unsupported stored code is treated the same way rather than
// normalized to the default — NormalizeLanguage would happily answer with the
// operator default for it, which would pin an account to a language nobody
// picked. Writing the cookie only for a value the shipped catalogue actually
// carries keeps an unknown code a no-op instead of a 500 or a wrong locale.
//
// The caller has already refused a nil user: buildTokenWithSessionID runs
// first and returns an error for one, so no session exists to attach a language
// to. There is deliberately no second nil check here for a state that cannot
// reach this line.
func (handler *Handler) applyStoredLanguage(c fiber.Ctx, user *models.User) {
	stored := strings.TrimSpace(user.InterfaceLanguage)
	if stored == "" || !handler.i18n.IsSupportedLanguage(stored) {
		return
	}
	// Normalize here rather than leaning on setLanguageCookie's own call: the
	// value written into the cookie is then the one this function validated,
	// and a later cookie writer that stops normalizing cannot turn a stored
	// "ru-RU" into a cookie no locale matches.
	handler.setLanguageCookie(c, handler.i18n.NormalizeLanguage(stored))
}

func (handler *Handler) clearAuthCookie(c fiber.Ctx) {
	handler.clearSealedCookie(c, authCookieSpec)
}

// clearAuthRelatedCookies retracts every sealed cookie whose contents belong to
// the session being ended: the session itself, the provider-logout bridge, and
// each in-flight handoff carrying account-scoped state or a secret — recovery
// code, reset token, pending 2FA challenge, the pending TOTP enrollment secret,
// the one-time calendar-feed subscribe URL, and the pending OIDC identity-link
// confirmation.
//
// It runs where the session ends (logout, account deletion) and where an
// unsupported role is refused. A session refused as expired, revoked or invalid
// retracts the narrower clearRejectedSessionCookies set instead, which this
// helper extends: the reset token, the pending 2FA challenge and the logout
// bridge are consumed without a session, so only an ending or a role refusal
// takes them. Anything left behind past an ending is exposure with no remaining
// purpose. Both TOTP cookies are
// session-scoped (zero expires), so an abandoned enrollment would otherwise keep
// shipping its sealed raw secret at `path: "/"` for the rest of the browser
// session, and the feed URL stays a live capability the sign-out does not revoke.
// Retracting them here is what bounds that window, rather than waiting for some
// later request to happen to read and refuse the value.
//
// Cookies whose flow completes outside a session are deliberately absent: the
// OIDC one-time state cookie and the register-pickup handle are consumed by
// their own flow, and `ovumcy_flash` carries no secret. The OIDC STEP-UP cookie
// is absent for a second reason on top of that one — this helper also runs on a
// session REJECTION, and one of those can arrive on the callback itself, the
// single request that still needs the cookie — so only a deliberate end
// retracts it, through clearSessionEndCookies below. `ovumcy_lang`
// and `ovumcy_tz` are absent for a different reason again, and it is not an oversight:
// neither is sealed or session-scoped, and this helper also runs where a session
// is REJECTED rather than ended — an expired cookie on an ordinary request, or an
// unauthenticated probe. Retracting the language there would take the login
// page's language away from a visitor whose session merely lapsed, and would let
// anyone reset a browser's rendering language with one unauthenticated request.
// The deliberate ends clear both through clearSessionEndCookies below.
//
// `ovumcy_oidc_binder` is retracted by neither helper: sign-out itself mints or
// refreshes it for the provider logout bridge that follows, it outlives no flow
// by more than its own 30-minute bound, and it is inert without a flow payload
// minted for it (WEB-581).
func (handler *Handler) clearAuthRelatedCookies(c fiber.Ctx) {
	handler.clearRejectedSessionCookies(c)
	handler.clearOIDCLogoutBridgeCookie(c)
	handler.clearResetPasswordCookie(c)
	handler.clearTOTPPendingCookie(c)
}

// clearRejectedSessionCookies is what a refused session (expired, revoked,
// invalid) retracts: the auth cookie and every handoff only that session could
// consume. The reset-password and TOTP-pending cookies stay, because both are
// consumed WITHOUT a session — a forced reset or a 2FA challenge can be in
// flight in a browser that still sends a lapsed auth cookie, and the refusal of
// that cookie must not end the sign-in it is racing. The provider-logout bridge
// stays too: a sign-out writes it and the bridge route consumes it after the
// session is already gone.
func (handler *Handler) clearRejectedSessionCookies(c fiber.Ctx) {
	handler.clearAuthCookie(c)
	handler.clearRecoveryCodePageCookie(c)
	handler.clearTOTPSetupCookie(c)
	handler.clearCalendarFeedRevealCookie(c)
	handler.clearOIDCLinkPendingCookie(c)
}

// clearSessionEndCookies retracts everything clearAuthRelatedCookies does, plus
// the two plaintext preference caches `ovumcy_lang` and `ovumcy_tz` and any
// pending flash. It is the
// helper for the paths where the owner ends the session ON PURPOSE — logout and
// account deletion — as opposed to the paths where the server refuses one it was
// handed.
//
// The split is the whole point. Neither cookie is sealed or scoped to a session:
// `ovumcy_lang` is a pre-auth cache of the account column, re-issued from it by
// setAuthCookie at every session issue, and `ovumcy_tz` is the browser's own
// timezone, re-issued by resolveOwnerRequestTimezone from the request header
// once a session verifies (never for an anonymous request). Left behind
// by a sign-out they disclose, on a shared or borrowed browser, that this app is
// used here, in which language, and from which region — before anyone has
// authenticated. Cleared on a session REJECTION they would instead be a nuisance
// an unauthenticated caller controls, and would cost a visitor whose session
// expired mid-use the language of the page they are looking at. Deliberate end
// clears them; refusal leaves them alone.
//
// The retraction of `ovumcy_tz` holds only because the client stops volunteering
// the timezone while signed out: app.js writes the cookie and attaches the
// X-Ovumcy-Timezone header only on a page rendered for a session (see
// signedInPage in web/src/js/app/00-core.js). Without that half the next page
// load — the login page this very sign-out redirects to — would put the cookie
// straight back, and this retraction would be theatre.
//
// The OIDC step-up cookie is here rather than in clearAuthRelatedCookies for
// the same reason: it names the owner a settings step-up would act for, and a
// session that has deliberately ended cannot complete one — while a session
// REJECTION may well arrive on the callback itself, which is the one request
// that still needs the cookie.
//
// The continuation cookie is the second carrier of that same authority, not a
// detail of the first: it seals the whole step-up state plus an authorization
// code nobody has spent yet, so a minute-old hand-off left by a cross-site
// return completes an erasure or a link for an owner who has since signed out.
// Retracting one carrier and not the other states the rule above at one of two
// places, which is not the rule.
func (handler *Handler) clearSessionEndCookies(c fiber.Ctx) {
	handler.clearAuthRelatedCookies(c)
	handler.clearOIDCStepupCookie(c)
	handler.clearOIDCStepupContinuationCookie(c)
	handler.clearLanguageCookie(c)
	handler.clearTimezoneCookie(c)
	// A flash still riding from before the session ended (a settings message,
	// a ForgotEmail prefill) belongs to the session that ended. A path that
	// wants to show a message after ending the session sets its flash after
	// this call, and the later Set-Cookie for the same name wins. Both flash
	// channels are cleared here, not only the page slot: a token-less writer
	// (WEB-40) can seal a message into the exempt channel before the session
	// it named ever ends — the OIDC callback runs unauthenticated — and that
	// message belongs to the ended session exactly as much as the page slot's.
	handler.clearFlashCookie(c)
	handler.clearCSRFExemptFlashCookie(c)
}

// sessionWasRemembered reads the owner's remember-me choice back off the session
// that is being replaced. The choice is already recorded — it IS the token's
// lifetime — so a re-issue carries it forward without a second source of truth,
// a new claim, or asking again on a form that has no such control. Without this
// every posture change (password, 2FA on or off, clear-data) silently demoted a
// remembered device to a session cookie, which is the same defect as remembering
// one nobody chose, pointing the other way.
//
// A token with no dates, or none on the request, is treated as not remembered:
// the default is the one an unticked box gets, so an unreadable answer costs a
// re-login at worst and never extends a session past what its owner asked for.
func sessionWasRemembered(c fiber.Ctx) bool {
	session, ok := currentAuthSession(c)
	if !ok || session == nil || session.IssuedAt == nil || session.ExpiresAt == nil {
		return false
	}
	return session.ExpiresAt.Sub(session.IssuedAt.Time) > defaultAuthTokenTTL
}

func (handler *Handler) buildTokenWithSessionID(user *models.User, ttl time.Duration) (string, string, error) {
	token, sessionID, row, err := handler.mintSessionToken(user, ttl)
	if err != nil {
		return "", "", err
	}
	// Every issued session enters the signed-in-devices registry, here or in the
	// rotating write's transaction (prepareRotationAuthCookie). A registry that
	// cannot be written fails the issuance, so the owner sees every session from
	// the start. The register pickup alone defers the row to the first request.
	if err := handler.registerIssuedSession(row); err != nil {
		return "", "", err
	}
	return token, sessionID, nil
}

// issuedSessionRegisterTimeout bounds the registry insert of a session being
// issued. The insert is detached from the request, so a client that hangs up
// cannot leave a half-issued session, and therefore needs a bound of its own.
const issuedSessionRegisterTimeout = 10 * time.Second

func (handler *Handler) registerIssuedSession(row models.AuthSession) error {
	ctx, cancel := context.WithTimeout(context.Background(), issuedSessionRegisterTimeout)
	defer cancel()
	return handler.authService.RegisterIssuedAuthSession(ctx, row)
}

// mintSessionToken mints a session token and the registry row it must be
// recorded under. It writes nothing.
func (handler *Handler) mintSessionToken(user *models.User, ttl time.Duration) (string, string, models.AuthSession, error) {
	var none models.AuthSession
	if user == nil {
		return "", "", none, errors.New("user is required")
	}
	if err := services.ValidateSupportedWebUser(user); err != nil {
		return "", "", none, err
	}
	if ttl <= 0 {
		ttl = defaultAuthTokenTTL
	}
	if handler.sessionIssuanceFault != nil {
		if err := handler.sessionIssuanceFault(); err != nil {
			return "", "", none, err
		}
	}
	now := time.Now()
	token, sessionID, err := handler.authService.BuildAuthSessionTokenWithSessionID(handler.secretKey, user.ID, user.Role, user.AuthSessionVersion, ttl, now)
	if err != nil {
		return "", "", none, err
	}
	return token, sessionID, services.IssuedAuthSession(user.ID, sessionID, user.AuthSessionVersion, now, ttl), nil
}

// revokePriorBrowserSession ends the session behind the auth cookie the browser
// presented with a sign-in, if that cookie is still valid, so signing in again
// does not leave the previous session of the same browser alive. Best effort:
// the new session is already issued, and a failed revoke leaves the old one as
// it was before this feature.
func (handler *Handler) revokePriorBrowserSession(c fiber.Ctx) {
	rawToken := handler.requestSealedCookie(c, authCookieSpec)
	if rawToken == "" || !strings.HasPrefix(rawToken, secureCookieVersion+".") {
		return
	}
	tokenValue, err := handler.decodeSealedAuthCookieToken(rawToken)
	if err != nil {
		return
	}
	handler.authService.RevokePriorAuthSession(c.Context(), handler.secretKey, tokenValue, time.Now())
}

func (handler *Handler) rotateOIDCLogoutState(c fiber.Ctx, newSessionID string) error {
	if handler == nil || handler.oidcLogoutStateSvc == nil {
		return nil
	}

	newSessionID = strings.TrimSpace(newSessionID)
	if newSessionID == "" {
		return nil
	}

	currentSession, ok := currentAuthSession(c)
	if !ok || currentSession == nil {
		return nil
	}

	oldSessionID := strings.TrimSpace(currentSession.SessionID)
	if oldSessionID == "" || oldSessionID == newSessionID {
		return nil
	}

	// The rotation acts for the session being replaced, so every call below is
	// scoped to that session's owner; the loaded state carries the same owner
	// forward into the new row rather than having it re-supplied here.
	logoutState, found, err := handler.oidcLogoutStateSvc.Load(c.Context(), oldSessionID, currentSession.UserID, time.Now())
	if err != nil || !found {
		return err
	}
	if !validOIDCLogoutState(logoutState, handler.oidcIssuerURL()) {
		return handler.oidcLogoutStateSvc.Delete(c.Context(), oldSessionID, currentSession.UserID) // codecov:ignore -- OIDC logout-state rotation; covered by the e2e OIDC lanes
	}
	if err := handler.oidcLogoutStateSvc.Save(c.Context(), newSessionID, logoutState, time.Now()); err != nil { // codecov:ignore -- OIDC logout-state rotation; covered by the e2e OIDC lanes
		return err
	}
	return handler.oidcLogoutStateSvc.Delete(c.Context(), oldSessionID, currentSession.UserID) // codecov:ignore -- OIDC logout-state rotation; covered by the e2e OIDC lanes
}

// refreshCurrentSession re-issues the auth cookie for the request's user
// after an operation that bumped auth_session_version, so the originating
// device stays signed in while every other session is invalidated. The
// `scope` argument is used for security-event logging only.
//
// The refusal is handed BACK as a spec instead of being written here, because
// the callers do not answer on the same channel: the settings routes reply
// through respondMappedError, while a caller running on /auth/oidc/callback has
// to flash it through redirectSettingsRefusal — there the reply is a browser
// navigation coming back from the identity provider, and every spec this can
// raise renders either a JSON envelope (the global session-create spec) or a
// redirect to /login (the unsupported-role spec) instead of the settings page
// the step-up promised to return to.
//
// That is also why the wrapper this replaced is gone rather than kept for the
// callers whose channel it did suit. It answered through respondMappedError and
// returned respondMappedError's nil, so it returned nil on BOTH paths: every
// `if err := ...; err != nil` around it was dead, and each caller ran on into
// its success arm, writing a success toast, a redirect or a `data_cleared`
// flash over the refusal that had just been written.
func (handler *Handler) refreshCurrentSession(c fiber.Ctx, user *models.User, scope string) (APIErrorSpec, bool) {
	return handler.reissueCurrentSession(c, user, scope, func() (preparedSession, error) {
		return handler.prepareAuthCookie(user, sessionWasRemembered(c))
	})
}

// reissueCurrentSession is the refusal handling both refreshes share; prepare
// is the one thing they differ in, the lifetime the new session gets.
func (handler *Handler) reissueCurrentSession(c fiber.Ctx, user *models.User, scope string, prepare func() (preparedSession, error)) (APIErrorSpec, bool) {
	session, err := prepare()
	if err != nil {
		handler.clearAuthCookie(c)
		spec := authSessionCreateErrorSpec()
		if errors.Is(err, services.ErrAuthUnsupportedRole) {
			spec = authWebSignInUnavailableErrorSpec()
		}
		handler.logSecurityError(c, scope, spec)
		return spec, false
	}
	handler.installRefreshedSession(c, user, session, scope)
	return APIErrorSpec{}, true
}

// refreshCurrentSessionKeepingExpiry is refreshCurrentSession for a write that
// precedes the account's first factor (a recovery code spent at the SSO
// local-password setup start, on a session only the provider vouched for): the
// re-issued session ends when the one it replaces ended, so the write cannot
// stretch a session's life to a fresh full lifetime. ttl is what
// currentSessionKeptTTL answered before the write, so a session that was live
// when the write began is never refused after it committed.
func (handler *Handler) refreshCurrentSessionKeepingExpiry(c fiber.Ctx, user *models.User, scope string, ttl time.Duration) (APIErrorSpec, bool) {
	remembered := sessionWasRemembered(c)
	return handler.reissueCurrentSession(c, user, scope, func() (preparedSession, error) {
		return handler.prepareAuthCookieWithTTL(user, remembered, ttl)
	})
}

// currentSessionKeptTTL is keptSessionTTL for the request's own session, capped
// at the lifetime its kind (remembered or not) is issued with.
func (handler *Handler) currentSessionKeptTTL(c fiber.Ctx) (time.Duration, bool) {
	ceiling := defaultAuthTokenTTL
	if sessionWasRemembered(c) {
		ceiling = handler.rememberMeLifetime()
	}
	var expiresAt *time.Time
	if session, ok := currentAuthSession(c); ok && session != nil && session.ExpiresAt != nil {
		expiresAt = &session.ExpiresAt.Time
	}
	return keptSessionTTL(expiresAt, handler.clockNow(), ceiling)
}

// keptSessionTTL is the lifetime a re-issued session keeps: what is left of the
// one it replaces, capped at ceiling. Unreadable dates get the ceiling; a
// session already over gets nothing (ok false).
func keptSessionTTL(expiresAt *time.Time, now time.Time, ceiling time.Duration) (time.Duration, bool) {
	if expiresAt == nil {
		return ceiling, true
	}
	remaining := expiresAt.Sub(now)
	if remaining <= 0 {
		return 0, false
	}
	return min(remaining, ceiling), true
}

// refuseSessionRevokedDuring answers a posture change that found this
// request's session already revoked: another write (a password change, a TOTP
// re-enrollment, a sign-out everywhere) moved the account's session version
// after the request was authenticated, so the change was refused — or, for an
// identity link or unlink, went in but can no longer be carried into a session
// that would outlive that revocation. No session is re-issued, the event is
// recorded as session_revoked_during_<action>, and the returned spec is answered
// on whichever channel the caller uses.
//
// The auth cookie is left alone: the other write may have come from another tab
// of this browser, which then already holds the replacement, and a retraction
// arriving after it would sign the person out. The revoked session is refused
// everywhere, and the next request that still carries its cookie retracts it.
func (handler *Handler) refuseSessionRevokedDuring(c fiber.Ctx, scope string, action string) APIErrorSpec {
	handler.logSecurityEvent(c, scope, "session_revoked_during_"+action)
	spec := authSessionCreateErrorSpec()
	handler.logSecurityError(c, scope, spec)
	return spec
}

// installRefreshedSession writes a session prepared for the request's own
// user in place of the one it arrived with, and carries that session's
// provider-logout state over to the new id. Nothing here can refuse: a failed
// logout-state rotation is logged, and the device stays signed in.
func (handler *Handler) installRefreshedSession(c fiber.Ctx, user *models.User, session preparedSession, scope string) {
	sessionID := handler.writeAuthCookie(c, user, session)
	if err := handler.rotateOIDCLogoutState(c, sessionID); err != nil {
		handler.logSecurityEvent(c, scope, "provider_logout_state_rotation_failed")
	}
}

func (handler *Handler) decodeSealedAuthCookieToken(rawValue string) (string, error) {
	codec, err := handler.cookieCodec()
	if err != nil {
		return "", err
	}

	plaintext, err := codec.open(authCookieName, rawValue)
	if err != nil {
		return "", err
	}

	token := strings.TrimSpace(string(plaintext))
	if token == "" {
		return "", errors.New("auth token is required")
	}
	return token, nil
}
