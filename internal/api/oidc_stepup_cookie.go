package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"golang.org/x/oauth2"
)

// OIDC step-up cookie. Carries the state needed to complete a fresh-reauth
// callback for an already-signed-in user (currently: enabling a local
// password on an OIDC-only account). Distinct from oidcStateCookieName so
// the callback handler can detect step-up vs ordinary login without
// ambiguity.

const oidcStepupCookieTTL = 10 * time.Minute

// oidcStepupPurpose enumerates the actions a step-up reauth can complete.
// Encoded into the cookie so the callback handler dispatches to the right
// completion handler and refuses callbacks aimed at a different purpose.
type oidcStepupPurpose string

const (
	oidcStepupPurposeLocalPasswordSetup oidcStepupPurpose = "local_password_setup"
	// oidcStepupPurposeErasure gates clear-data and account deletion for an
	// account that has no local password to confirm with. The re-auth
	// requirement itself is unchanged — an erasure still costs a fresh
	// authentication — but for an OIDC-only owner the credential that proves
	// possession lives at the provider, so the same step-up primitive stands in
	// for the password prompt. An account that HAS a local password never
	// reaches this purpose: its gate stays the password.
	oidcStepupPurposeErasure oidcStepupPurpose = "erasure"
	// oidcStepupPurposeIdentityLink gates linking a NEW OIDC identity to the
	// currently authenticated account from Settings (issue #701). Linking is a
	// permanent, password-change-weight binding, so it is authorised the same
	// way as the other step-ups here: a fresh interactive provider
	// authentication — WEB-77 removed the only other path, the public
	// unauthenticated link-confirm route.
	oidcStepupPurposeIdentityLink oidcStepupPurpose = "identity_link"
	// oidcStepupPurposeSessionRevoke gates ending signed-in devices for an
	// account with no local password to confirm with. An account that HAS a
	// local password confirms with it and never reaches this purpose.
	oidcStepupPurposeSessionRevoke oidcStepupPurpose = "session_revoke"
)

// oidcStepupSessionTargetOthers is the SessionTarget meaning "every session but
// the one the callback arrives on".
const oidcStepupSessionTargetOthers = "others"

// oidcStepupErasureOperation names which erasure the step-up was started for.
// It is carried in the sealed state rather than re-read from the callback
// request because the callback arrives from the provider with no body of its
// own: whatever the owner confirmed before leaving is what must execute on
// return, and nothing observable in between may redirect it to the other,
// more destructive operation.
type oidcStepupErasureOperation string

const (
	oidcStepupErasureClearData     oidcStepupErasureOperation = "clear_data"
	oidcStepupErasureDeleteAccount oidcStepupErasureOperation = "delete_account"
)

func (operation oidcStepupErasureOperation) valid() bool {
	return operation == oidcStepupErasureClearData || operation == oidcStepupErasureDeleteAccount
}

type oidcStepupState struct {
	Purpose      oidcStepupPurpose `json:"purpose"`
	UserID       uint              `json:"user_id"`
	State        string            `json:"state"`
	Nonce        string            `json:"nonce"`
	CodeVerifier string            `json:"code_verifier"`
	PasswordHash string            `json:"password_hash"`
	// SessionVersion and SecondFactor bind a local-password setup to what its
	// start verified: the session version the owner held, and whether a second
	// factor was presented because the account had 2FA on. The enrollment
	// replaces the recovery code, so a code checked at the start is spent only
	// if nothing moved the version in between (WEB-626).
	SessionVersion int                        `json:"session_version,omitempty"`
	SecondFactor   bool                       `json:"second_factor,omitempty"`
	Operation      oidcStepupErasureOperation `json:"operation,omitempty"`
	// SessionTarget is the signed-in-devices action the step-up confirms: the
	// registry hash of one session, or oidcStepupSessionTargetOthers.
	SessionTarget string `json:"session_target,omitempty"`
	ExpiresAt     string `json:"expires_at"`
	BinderHash    string `json:"binder_hash"`
}

// newOIDCStepupState builds the local-password-setup state, which carries the
// prepared password hash the callback commits, the session version the start
// saw, and whether the start verified a second factor.
func newOIDCStepupState(now time.Time, purpose oidcStepupPurpose, userID uint, passwordHash string, sessionVersion int, secondFactor bool) (oidcStepupState, error) {
	if strings.TrimSpace(passwordHash) == "" {
		return oidcStepupState{}, errors.New("oidc stepup state requires password hash")
	}
	if sessionVersion <= 0 {
		return oidcStepupState{}, errors.New("oidc stepup state requires session version")
	}
	return newOIDCStepupStateForPurpose(now, purpose, userID, passwordHash, "", sessionVersion, secondFactor)
}

// newOIDCErasureStepupState builds the erasure state. It carries no password
// hash — there is no credential to commit, only an operation to execute once
// the provider has re-authenticated the owner.
func newOIDCErasureStepupState(now time.Time, userID uint, operation oidcStepupErasureOperation) (oidcStepupState, error) {
	if !operation.valid() {
		return oidcStepupState{}, errors.New("oidc stepup state requires a known erasure operation")
	}
	return newOIDCStepupStateForPurpose(now, oidcStepupPurposeErasure, userID, "", operation, 0, false)
}

// newOIDCIdentityLinkStepupState builds the identity-link state. Like erasure
// it carries no password hash and no operation — the callback's only job is to
// prove a fresh interactive authentication before ConfirmAndLinkIdentity runs
// against whatever (issuer, subject) the exchange returns.
func newOIDCIdentityLinkStepupState(now time.Time, userID uint) (oidcStepupState, error) {
	return newOIDCStepupStateForPurpose(now, oidcStepupPurposeIdentityLink, userID, "", "", 0, false)
}

// newOIDCSessionRevokeStepupState builds the signed-in-devices state. It names
// what the owner confirmed before leaving for the provider — one session hash,
// or oidcStepupSessionTargetOthers — because the callback carries no body.
func newOIDCSessionRevokeStepupState(now time.Time, userID uint, target string) (oidcStepupState, error) {
	return mintOIDCStepupState(now, oidcStepupPurposeSessionRevoke, userID, "", "", 0, false, target)
}

func newOIDCStepupStateForPurpose(now time.Time, purpose oidcStepupPurpose, userID uint, passwordHash string, operation oidcStepupErasureOperation, sessionVersion int, secondFactor bool) (oidcStepupState, error) {
	return mintOIDCStepupState(now, purpose, userID, passwordHash, operation, sessionVersion, secondFactor, "")
}

func mintOIDCStepupState(now time.Time, purpose oidcStepupPurpose, userID uint, passwordHash string, operation oidcStepupErasureOperation, sessionVersion int, secondFactor bool, sessionTarget string) (oidcStepupState, error) {
	if userID == 0 {
		return oidcStepupState{}, errors.New("oidc stepup state requires user id")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state, err := security.RandomString(32, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
	if err != nil {
		return oidcStepupState{}, err
	}
	nonce, err := security.RandomString(32, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
	if err != nil {
		return oidcStepupState{}, err
	}
	built := oidcStepupState{
		Purpose:        purpose,
		UserID:         userID,
		State:          state,
		Nonce:          nonce,
		CodeVerifier:   oauth2.GenerateVerifier(),
		PasswordHash:   passwordHash,
		SessionVersion: sessionVersion,
		SecondFactor:   secondFactor,
		Operation:      operation,
		SessionTarget:  sessionTarget,
		ExpiresAt:      now.UTC().Add(oidcStepupCookieTTL).Format(time.RFC3339Nano),
	}
	if !built.payloadCompleteForPurpose() {
		// codecov:ignore:start -- both constructors validate their own purpose's
		// payload above, so this is a guard against a future third purpose being
		// added without teaching payloadCompleteForPurpose about it.
		return oidcStepupState{}, errors.New("oidc stepup state payload is incomplete for its purpose")
		// codecov:ignore:end
	}
	return built, nil
}

// payloadCompleteForPurpose reports whether the state carries exactly the
// fields its purpose needs. The per-purpose arms are mutually exclusive by
// construction: a password-setup payload carries a prepared hash and no
// operation, an erasure payload carries an operation and no hash. Requiring the
// absence as well as the presence is what keeps the two shapes from being
// reinterpreted as each other, and an UNKNOWN purpose satisfies neither arm —
// so a payload minted by a future or foreign binary fails closed here rather
// than inheriting whichever arm happened to be listed first.
func (state oidcStepupState) payloadCompleteForPurpose() bool {
	if state.UserID == 0 ||
		strings.TrimSpace(state.State) == "" ||
		strings.TrimSpace(state.Nonce) == "" ||
		strings.TrimSpace(state.CodeVerifier) == "" {
		return false
	}
	// Only the session-revoke purpose carries a target, and it is the one thing
	// it carries: another purpose's payload must not be reinterpreted as it.
	if state.Purpose == oidcStepupPurposeSessionRevoke {
		return strings.TrimSpace(state.SessionTarget) != "" && state.Operation == "" &&
			strings.TrimSpace(state.PasswordHash) == "" && state.SessionVersion == 0 && !state.SecondFactor
	}
	if state.SessionTarget != "" {
		return false
	}
	switch state.Purpose {
	case oidcStepupPurposeLocalPasswordSetup:
		// A payload minted before the version binding carries none and fails
		// closed: the owner starts the setup again.
		return strings.TrimSpace(state.PasswordHash) != "" && state.Operation == "" && state.SessionVersion > 0
	case oidcStepupPurposeErasure:
		return state.Operation.valid() && strings.TrimSpace(state.PasswordHash) == "" &&
			state.SessionVersion == 0 && !state.SecondFactor
	case oidcStepupPurposeIdentityLink:
		return state.Operation == "" && strings.TrimSpace(state.PasswordHash) == "" &&
			state.SessionVersion == 0 && !state.SecondFactor
	default:
		return false
	}
}

func (state oidcStepupState) validAt(now time.Time) bool {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(state.ExpiresAt))
	if err != nil || !expiresAt.After(now.UTC()) {
		return false
	}
	return state.payloadCompleteForPurpose()
}

func (state oidcStepupState) matchesState(candidate string) bool {
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(state.State)), []byte(strings.TrimSpace(candidate))) == 1
}

var oidcStepupCookieSpec = sealedCookieSpec{
	name:        oidcStepupCookieName,
	path:        security.OIDCCallbackPath,
	sameSite:    "None",
	forceSecure: true,
}

func (handler *Handler) setOIDCStepupCookie(c fiber.Ctx, state oidcStepupState) error {
	if !handler.cookieSecure {
		return errors.New("oidc stepup cookie requires secure transport")
	}
	if !state.validAt(time.Now()) {
		return errors.New("oidc stepup cookie payload is required")
	}
	binderHash, err := handler.oidcBinderHash(c)
	if err != nil {
		return err
	}
	state.BinderHash = binderHash

	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return handler.writeSealedCookie(c, oidcStepupCookieSpec, payload, time.Now().Add(oidcStepupCookieTTL))
}

// peekOIDCStepupCookie decodes the step-up payload and consumes the cookie ONLY
// once that payload has proved valid. Clearing first made any stray hit on the
// callback path — a prefetch, a stale tab, a cross-site navigation an attacker
// can trigger — destroy an in-flight step-up the owner would then have to
// restart. A payload this reader HONOURS therefore stays put, for the request
// whose state matches it to spend; its own TTL still bounds the lifetime.
//
// A value this reader REFUSES is the other case, and it is retracted here, in
// the response that refused it — the convention parseTOTPPendingCookie
// follows. Nothing that reaches one of those arms can be a live step-up:
// setOIDCStepupCookie mints no payload that is incomplete for its purpose, and
// an expired one is past the bound this reader itself enforces. Left riding, it
// is re-sent to the callback path by every later request, and this cookie is
// SameSite=None, so any site can cause one. The clear sits in the reader
// because the reader is the only place that knows a value was presented and
// found unusable; a caller sees an empty state and would have to repeat the
// clear, and the next caller added without it reintroduces the leak. A missing
// cookie retracts nothing: there is no value to retract, and an empty value is
// already the cleared state.
//
// The codec arm is not a transient failure to be forgiven: cookieCodec()
// builds under a sync.Once held on the Handler and caches the error on the
// Handler — per instance, not per process — and the server composes one
// Handler (cmd/ovumcy), so within a running instance a codec that failed once
// fails for every later request and no flow it refuses can complete.
//
// The binder (WEB-581) is checked by readBoundOIDCCookie, which tries every
// same-named value presented; see peekOIDCStateCookie.
func (handler *Handler) peekOIDCStepupCookie(c fiber.Ctx) oidcStepupState {
	state, _ := readBoundOIDCCookie(handler, c, oidcStepupCookieSpec,
		func(state oidcStepupState) bool { return state.validAt(time.Now()) },
		func(state oidcStepupState) string { return state.BinderHash })
	return state
}

func (handler *Handler) clearOIDCStepupCookie(c fiber.Ctx) {
	handler.clearSealedCookie(c, oidcStepupCookieSpec)
}
