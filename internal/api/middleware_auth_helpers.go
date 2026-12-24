package api

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// respondSessionFault answers a services.ErrAuthSessionLookupFailed: every
// caller that reads the session itself must give a fault this answer, not its
// refusal.
func (handler *Handler) respondSessionFault(c fiber.Ctx) error {
	return handler.respondGlobalMappedError(c, transportErrorSpecForStatus(fiber.StatusInternalServerError))
}

// signOutRequest goes before AuthRequired on the routes that only end the
// session, and nowhere else: it lets a session past its idle limit through.
func signOutRequest(c fiber.Ctx) error {
	c.Locals(contextSignOutRequestKey, true)
	return c.Next()
}

func isSignOutRequest(c fiber.Ctx) bool {
	signOut, _ := c.Locals(contextSignOutRequestKey).(bool)
	return signOut
}

func (handler *Handler) authenticateRequest(c fiber.Ctx) (*models.User, error) {
	rawToken := handler.requestSealedCookie(c, authCookieSpec)
	if rawToken == "" {
		return nil, errors.New("missing auth cookie")
	}

	if !strings.HasPrefix(rawToken, secureCookieVersion+".") {
		handler.clearRejectedSessionCookies(c)
		handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "invalid token"))
		return nil, errors.New("invalid token")
	}

	tokenValue, err := handler.decodeSealedAuthCookieToken(rawToken)
	if err != nil {
		handler.clearRejectedSessionCookies(c)
		handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "invalid token"))
		return nil, errors.New("invalid token")
	}

	resolve := handler.authService.ResolveAuthSession
	signOut := isSignOutRequest(c)
	if signOut {
		resolve = handler.authService.ResolveAuthSessionForSignOut
	}
	user, claims, err := resolve(c.Context(), handler.secretKey, tokenValue, time.Now())
	if err != nil {
		if errors.Is(err, services.ErrAuthUnsupportedRole) {
			handler.clearAuthRelatedCookies(c)
			handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "unsupported role"))
			return nil, err
		}
		if errors.Is(err, services.ErrAuthSessionTokenRevoked) {
			// The browser may already hold the session that replaced this one,
			// and a one-time page (a new recovery code) handed over with it: a
			// session that just ended retracts nothing. A sign-out never does,
			// whenever the session ended: dropping the newer cookie would look
			// like the sign-out that did not happen.
			if !signOut && !errors.Is(err, services.ErrAuthSessionJustEnded) {
				handler.clearRejectedSessionCookies(c)
			}
			handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "revoked session"))
			return nil, err
		}
		switch {
		// codecov:ignore:start -- unreachable from this call site: decodeSealedAuthCookieToken
		// rejects an empty inner token before ResolveAuthSession runs, so ParseAuthSessionToken
		// never returns ErrAuthSessionTokenMissing here.
		case errors.Is(err, services.ErrAuthSessionTokenMissing):
			handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "missing auth cookie"))
			return nil, errors.New("missing auth cookie")
		// codecov:ignore:end
		case errors.Is(err, services.ErrAuthSessionLifetimeOverPolicy):
			handler.clearRejectedSessionCookies(c)
			handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "lifetime over policy"))
			return nil, errors.New("token expired")
		case errors.Is(err, services.ErrAuthSessionIdleTimeout):
			handler.clearRejectedSessionCookies(c)
			handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "idle timeout"))
			return nil, errors.New("token expired")
		case errors.Is(err, services.ErrAuthSessionTokenExpired):
			handler.clearRejectedSessionCookies(c)
			handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "token expired"))
			return nil, errors.New("token expired")
		case errors.Is(err, services.ErrAuthSessionTokenInvalid),
			errors.Is(err, services.ErrAuthSessionTokenInvalidUserID),
			errors.Is(err, services.ErrAuthSessionTokenRevoked),
			errors.Is(err, services.ErrAuthInvalidCreds):
			handler.clearRejectedSessionCookies(c)
			handler.logSecurityEvent(c, "auth.session", "denied", securityEventField("reason", "invalid token"))
			return nil, errors.New("invalid token")
		default:
			// Includes services.ErrAuthSessionLookupFailed (a storage fault): the
			// error comes back as it is, the cookie stays, and the caller tells a
			// fault from a refusal with errors.Is.
			handler.logSecurityEvent(c, "auth.session", "failure", securityEventField("reason", "token resolve failed"))
			return nil, err
		}
	}

	c.Locals(contextAuthSessionKey, claims)
	// The day and import write transactions re-check this version under the
	// owner row lock, so a write this session authorizes cannot commit after a
	// clear-data that revoked it.
	c.SetContext(services.WithOwnerSession(c.Context(), user.ID, claims.SessionVersion))
	// The same writes re-check this session's own registry row, which is what a
	// device sign-out ends. A token with no session id has no row to end.
	if sidHash := services.AuthSessionIDHash(claims.SessionID); sidHash != "" {
		c.SetContext(models.WithRequestAuthSession(c.Context(), models.RequestAuthSession{
			UserID: user.ID, SIDHash: sidHash, SessionVersion: services.NormalizeAuthSessionVersion(claims.SessionVersion),
		}))
	}
	// Publish the actor for the whole request, not only on routes that reach
	// here through AuthRequired. The two step-up completion handlers resolve
	// their session by calling this directly (the OIDC callback cannot carry
	// AuthRequired, because ordinary sign-in has to work for a visitor with no
	// session), and emitSecurityEvent reads the actor from this key — so
	// without it, erasure performed through the callback logs a health-data
	// mutation that does not name the owner whose data it erased.
	c.Locals(contextUserKey, user)
	// WEB-35: the request-local timezone resolves here for the same reason the
	// actor above does — this is the one funnel every verified session passes
	// through. Hanging it off AuthRequired instead would leave the four
	// handlers that call this directly rendering the owner's day in the
	// instance zone, and no test would say so.
	handler.resolveOwnerRequestTimezone(c, user)
	return user, nil
}
