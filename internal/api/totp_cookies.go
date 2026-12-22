package api

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const totpPendingCookieTTL = 5 * time.Minute

type totpPendingCookiePayload struct {
	UserID     uint      `json:"user_id"`
	RememberMe bool      `json:"remember_me,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
	// OIDCLogoutStateID is an opaque reference into oidc_logout_states, set
	// only when the challenge this cookie is pending for was raised by an
	// OIDC callback whose account carried provider-logout material
	// (result.Logout != nil in CompleteOIDCLogin). It is never the material
	// itself — end_session_endpoint and id_token_hint stay server-side,
	// exactly as the OIDC logout bridge cookie already keeps them out of any
	// cookie — only the lookup key travels here, sealed like the rest of the
	// payload. VerifyTOTPLogin consumes it to relocate the row onto the
	// session id the challenge finally mints; empty means either a local
	// login or an OIDC login with no logout state to carry.
	OIDCLogoutStateID string `json:"oidc_logout_state_id,omitempty"`
	// SessionVersion is the account's auth_session_version when the first
	// factor passed. A password change, a session revocation or any other
	// posture change bumps that column, and the challenge refuses a grant
	// minted before it (services.SecondFactorGrantCurrent): a pending grant
	// must not outlive the credential that earned it. A payload without one is
	// refused, never read as version 1.
	SessionVersion int `json:"sv"`
	// Epoch is the session epoch the first factor passed under
	// (models.AppStateKeyAuthSessionEpoch). A payload without the epoch in
	// force is refused, never read as current.
	Epoch string `json:"ep"`
	// ForcedOIDCReset marks a challenge raised by an OIDC sign-in into an
	// operator-forced reset: passing it mints the forced-from-OIDC reset
	// token, never a session, and it takes the recovery code as well as an
	// authenticator code. A payload without it is an ordinary sign-in
	// challenge, which refuses an account carrying the reset flag.
	ForcedOIDCReset bool `json:"fr,omitempty"`
	// ForcedLocalReset is ForcedOIDCReset for a challenge raised by a LOCAL
	// sign-in into an operator-forced reset: passing it mints the
	// forced-from-local reset token.
	ForcedLocalReset bool `json:"frl,omitempty"`
}

// forcedResetPurpose is the reset token purpose a passed forced-reset
// challenge mints, "" for an ordinary sign-in challenge.
func (payload totpPendingCookiePayload) forcedResetPurpose() string {
	switch {
	case payload.ForcedLocalReset:
		return services.PasswordResetTokenPurposeForcedLocal
	case payload.ForcedOIDCReset:
		return services.PasswordResetTokenPurposeForcedOIDC
	}
	return ""
}

type totpSetupCookiePayload struct {
	UserID    uint      `json:"user_id"`
	RawSecret string    `json:"raw_secret"`
	ExpiresAt time.Time `json:"expires_at"`
	// SetupID names the page this secret was shown on. It is random, says
	// nothing about the secret, and is the only part of the payload the page
	// also carries.
	SetupID string `json:"setup_id"`
}

// setTOTPPendingCookie writes a short-lived sealed cookie that carries the user's
// ID and rememberMe flag across the 2FA challenge step.
var (
	totpPendingCookieSpec = sealedCookieSpec{name: totpPendingCookieName, path: "/"}
	totpSetupCookieSpec   = sealedCookieSpec{name: totpSetupCookieName, path: "/"}
)

func (handler *Handler) setTOTPPendingCookie(c fiber.Ctx, userID uint, sessionVersion int, rememberMe bool, oidcLogoutStateID string) error {
	return handler.writeTOTPPendingCookie(c, totpPendingCookiePayload{
		UserID:            userID,
		RememberMe:        rememberMe,
		OIDCLogoutStateID: strings.TrimSpace(oidcLogoutStateID),
		SessionVersion:    services.NormalizeAuthSessionVersion(sessionVersion),
	})
}

// setForcedOIDCResetPendingCookie raises the second-factor challenge that
// stands between an OIDC sign-in and the forced-reset token it leads to.
func (handler *Handler) setForcedOIDCResetPendingCookie(c fiber.Ctx, userID uint, sessionVersion int) error {
	return handler.writeTOTPPendingCookie(c, totpPendingCookiePayload{
		UserID:          userID,
		SessionVersion:  services.NormalizeAuthSessionVersion(sessionVersion),
		ForcedOIDCReset: true,
	})
}

// setForcedLocalResetPendingCookie raises the second-factor challenge that
// stands between a local sign-in and the forced-reset token it leads to.
func (handler *Handler) setForcedLocalResetPendingCookie(c fiber.Ctx, userID uint, sessionVersion int) error {
	return handler.writeTOTPPendingCookie(c, totpPendingCookiePayload{
		UserID:           userID,
		SessionVersion:   services.NormalizeAuthSessionVersion(sessionVersion),
		ForcedLocalReset: true,
	})
}

func (handler *Handler) writeTOTPPendingCookie(c fiber.Ctx, payload totpPendingCookiePayload) error {
	epoch, err := handler.sessionEpoch()
	if err != nil {
		return err
	}
	payload.Epoch = epoch
	payload.ExpiresAt = time.Now().Add(totpPendingCookieTTL)
	serialized, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// Session-scoped (zero expires) — the payload carries its own ExpiresAt.
	return handler.writeSealedCookie(c, totpPendingCookieSpec, serialized, time.Time{})
}

// parseTOTPPendingCookie decodes and validates the TOTP pending cookie.
// Returns the payload — owner id, rememberMe flag, the opaque OIDC logout-state
// reference (empty when there is none — see
// totpPendingCookiePayload.OIDCLogoutStateID) and the session version the grant
// is bound to — and any error (including expiry). Whether that version is still
// the account's current one is the challenge handler's check, against the row.
//
// Every rejection clears the cookie on the way out, the way the other sealed
// readers in this package do. Both TOTP cookies are session-scoped at path "/",
// so a value that cannot be opened, parsed, or honored is not merely useless —
// left in place it rides on every subsequent request for the rest of the
// browser session. The clear belongs on the read path rather than at the call
// sites because the reader is the only place that knows a value was presented
// and found unusable; a caller sees one error and would have to repeat the
// clear, and a later caller added without it silently reintroduces the leak.
// A missing value is the one branch that clears nothing: there is no value to
// retract, and an empty cookie is already the cleared state.
func (handler *Handler) parseTOTPPendingCookie(c fiber.Ctx) (totpPendingCookiePayload, error) {
	raw := handler.requestSealedCookie(c, totpPendingCookieSpec)
	if raw == "" {
		return totpPendingCookiePayload{}, errors.New("totp pending cookie missing")
	}

	codec, err := handler.cookieCodec()
	if err != nil {
		handler.clearTOTPPendingCookie(c)
		return totpPendingCookiePayload{}, err
	}
	decoded, err := codec.open(totpPendingCookieName, raw)
	if err != nil {
		handler.clearTOTPPendingCookie(c)
		return totpPendingCookiePayload{}, errors.New("totp pending cookie invalid")
	}

	var payload totpPendingCookiePayload
	if err := json.Unmarshal(decoded, &payload); err != nil {
		handler.clearTOTPPendingCookie(c)
		return totpPendingCookiePayload{}, errors.New("totp pending cookie malformed")
	}
	if payload.UserID == 0 {
		handler.clearTOTPPendingCookie(c)
		return totpPendingCookiePayload{}, errors.New("totp pending cookie missing user id")
	}
	if payload.SessionVersion < 1 {
		handler.clearTOTPPendingCookie(c)
		return totpPendingCookiePayload{}, errors.New("totp pending cookie missing session version")
	}
	if !handler.sessionEpochCurrent(payload.Epoch) {
		handler.clearTOTPPendingCookie(c)
		return totpPendingCookiePayload{}, errors.New("totp pending cookie from another session epoch")
	}
	if time.Now().After(payload.ExpiresAt) {
		handler.clearTOTPPendingCookie(c)
		return totpPendingCookiePayload{}, errors.New("totp pending cookie expired")
	}

	payload.OIDCLogoutStateID = strings.TrimSpace(payload.OIDCLogoutStateID)
	return payload, nil
}

// clearTOTPPendingCookie removes the TOTP pending cookie.
func (handler *Handler) clearTOTPPendingCookie(c fiber.Ctx) {
	handler.clearSealedCookie(c, totpPendingCookieSpec)
}

// setTOTPSetupCookie writes a short-lived sealed cookie that carries the raw
// TOTP secret during the enrollment flow (before the user has confirmed their
// code), scoped to the account the secret was generated for. A zero userID is a
// programming error (the caller enrolls an account it just resolved) and clears
// any prior cookie instead of sealing an unattributed payload. Refusing the zero
// id here is what keeps enrollment scoped structurally: once such a payload
// exists the confirm step has no account to compare against, and would enrol
// whatever secret the cookie carries against whichever session presented it.
// A blank rawSecret is refused the same way: the reader already rejects a
// secretless payload, so sealing one only defers the failure to a later
// request — both ends of the payload apply the same validation.
func (handler *Handler) setTOTPSetupCookie(c fiber.Ctx, userID uint, rawSecret string, setupID string) error {
	if userID == 0 {
		handler.clearTOTPSetupCookie(c)
		return errors.New("totp setup requires an owner id")
	}
	if strings.TrimSpace(rawSecret) == "" {
		handler.clearTOTPSetupCookie(c)
		return errors.New("totp setup requires a secret")
	}

	payload := totpSetupCookiePayload{
		UserID:    userID,
		RawSecret: rawSecret,
		ExpiresAt: time.Now().Add(totpPendingCookieTTL),
		SetupID:   setupID,
	}
	serialized, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// Session-scoped (zero expires) — the payload carries its own ExpiresAt.
	return handler.writeSealedCookie(c, totpSetupCookieSpec, serialized, time.Time{})
}

// parseTOTPSetupCookie decodes and validates the TOTP setup cookie against the
// account presenting it. Returns the payload and any error (including a
// payload minted for a different account, one naming no account at all, and
// expiry).
//
// As on the pending cookie above, every rejection clears the cookie before
// returning; see that comment for why the clear lives on the read path. It
// matters more here: this payload carries the RAW TOTP secret of an enrollment
// nobody completed, so an abandoned or expired one left in place keeps that
// secret in transport on every later request of the session.
func (handler *Handler) parseTOTPSetupCookie(c fiber.Ctx, sessionUserID uint) (totpSetupCookiePayload, error) {
	raw := handler.requestSealedCookie(c, totpSetupCookieSpec)
	if raw == "" {
		return totpSetupCookiePayload{}, errors.New("totp setup cookie missing")
	}

	codec, err := handler.cookieCodec()
	if err != nil {
		handler.clearTOTPSetupCookie(c)
		return totpSetupCookiePayload{}, err
	}
	decoded, err := codec.open(totpSetupCookieName, raw)
	if err != nil {
		handler.clearTOTPSetupCookie(c)
		return totpSetupCookiePayload{}, errors.New("totp setup cookie invalid")
	}

	var payload totpSetupCookiePayload
	if err := json.Unmarshal(decoded, &payload); err != nil {
		handler.clearTOTPSetupCookie(c)
		return totpSetupCookiePayload{}, errors.New("totp setup cookie malformed")
	}
	// The owner id sealed into the payload is never trusted alone: it only
	// counts when it matches the account presenting it, and a zero id on either
	// side names no account at all, so there is nothing to scope the pending
	// secret to. Both cases are invalid rather than a comparison that does not
	// apply. A cookie minted by a binary that predates this field lands here and
	// fails closed — the enrollment is restarted, not silently re-attributed.
	if !sealedPayloadBelongsToSession(payload.UserID, sessionUserID) {
		handler.clearTOTPSetupCookie(c)
		return totpSetupCookiePayload{}, errors.New("totp setup cookie does not belong to this session")
	}
	if strings.TrimSpace(payload.RawSecret) == "" {
		handler.clearTOTPSetupCookie(c)
		return totpSetupCookiePayload{}, errors.New("totp setup cookie missing secret")
	}
	if time.Now().After(payload.ExpiresAt) {
		handler.clearTOTPSetupCookie(c)
		return totpSetupCookiePayload{}, errors.New("totp setup cookie expired")
	}

	return payload, nil
}

// clearTOTPSetupCookie removes the TOTP setup cookie.
func (handler *Handler) clearTOTPSetupCookie(c fiber.Ctx) {
	handler.clearSealedCookie(c, totpSetupCookieSpec)
}
