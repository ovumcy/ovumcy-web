package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// OIDC browser binder (WEB-581).
//
// The OIDC state, step-up, step-up hand-off and logout-bridge cookies live on
// narrow paths, so under COOKIE_SECURE they carry `__Secure-`, which allows
// Domain: a sibling subdomain on HTTPS can plant one holding a sealed payload it
// obtained from this server for its own browser. Each of those payloads
// therefore carries the hash of a random value held in this `__Host-` cookie at
// Path=/, which no sibling can set, and every reader refuses a payload whose
// hash does not match the binder this browser presents.
//
// SameSite=None: the form_post callback is a cross-site POST and the binder has
// to reach it, exactly as the state cookie does. It is inert on its own — it
// opens nothing and authorises nothing without a payload minted for it.
const oidcBinderCookieTTL = 30 * time.Minute

var oidcBinderCookieSpec = sealedCookieSpec{
	name:        oidcBinderCookieName,
	path:        "/",
	sameSite:    "None",
	forceSecure: true,
}

type oidcBinderPayload struct {
	Binder    string `json:"binder"`
	ExpiresAt string `json:"expires_at"`
}

func (payload oidcBinderPayload) validAt(now time.Time) bool {
	expiresAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(payload.ExpiresAt))
	if err != nil || !expiresAt.After(now.UTC()) {
		return false
	}
	return strings.TrimSpace(payload.Binder) != ""
}

type oidcBinderLocalsKey struct{}

// oidcBinderHash returns the binder hash a payload minted in this response must
// carry, and (re)writes the binder cookie with a fresh expiry. A binder the
// request already presents is kept, so a flow started in another tab stays
// completable; one minted earlier in this same response is reused, so two
// payloads in one response cannot disagree.
func (handler *Handler) oidcBinderHash(c fiber.Ctx) (string, error) {
	if binder, ok := c.Locals(oidcBinderLocalsKey{}).(string); ok && binder != "" {
		return hashOIDCBinder(binder), nil
	}
	now := time.Now()
	binder := handler.requestOIDCBinder(c, now)
	if binder == "" {
		minted, err := security.RandomString(43, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
		if err != nil {
			return "", err // codecov:ignore -- defensive: RandomString fails only on a crypto/rand error
		}
		binder = minted
	}
	expiresAt := now.Add(oidcBinderCookieTTL)
	serialized, err := json.Marshal(oidcBinderPayload{Binder: binder, ExpiresAt: expiresAt.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return "", err // codecov:ignore -- defensive: a struct of strings cannot fail encoding/json
	}
	if err := handler.writeSealedCookie(c, oidcBinderCookieSpec, serialized, expiresAt); err != nil {
		return "", err
	}
	c.Locals(oidcBinderLocalsKey{}, binder)
	return hashOIDCBinder(binder), nil
}

// requestOIDCBinder is the binder this request presents, or "" when it carries
// none that opens and is still valid. A presented value it refuses is retracted
// in this response, the convention every sealed-cookie reader follows; a mint
// later in the same response overwrites that clear.
//
// `__Host-` admits one cookie of this name per host, so a request carrying two
// is carrying one this host never set: both are refused, and neither is
// retracted, since the clear would reach only the browser's own copy.
func (handler *Handler) requestOIDCBinder(c fiber.Ctx, now time.Time) string {
	// A binder this response already wrote is the browser's from here on; a
	// clear queued now would replace it.
	if binder, ok := c.Locals(oidcBinderLocalsKey{}).(string); ok && binder != "" {
		return binder
	}
	values := handler.requestSealedCookieValues(c, oidcBinderCookieSpec)
	if len(values) != 1 {
		return ""
	}
	decoded, err := handler.openCookieValue(oidcBinderCookieName, values[0])
	if err != nil {
		handler.clearSealedCookie(c, oidcBinderCookieSpec)
		return ""
	}
	payload := oidcBinderPayload{}
	if err := json.Unmarshal(decoded, &payload); err != nil || !payload.validAt(now) {
		handler.clearSealedCookie(c, oidcBinderCookieSpec)
		return ""
	}
	return strings.TrimSpace(payload.Binder)
}

// readBoundOIDCCookie is the shared reader of the four OIDC flow cookies. It
// returns the first value presented under spec's name that opens, decodes,
// passes valid, and carries the hash of the binder this browser presents. Every
// presented value is tried because a sibling's planted copy arrives beside the
// browser's own under the same name and may be sent first; taking only the
// first would let the planted copy shadow, and the refusal then clear, the
// owner's live flow.
//
// When values were presented and none qualifies, the cookie is retracted in
// this response (the convention every sealed-cookie reader follows). The clear
// carries no Domain, so it reaches the host's own copy only; a planted Domain
// copy is outside this host's reach and is refused again on every request.
func readBoundOIDCCookie[T any](
	handler *Handler, c fiber.Ctx, spec sealedCookieSpec, valid func(T) bool, binderHash func(T) string,
) (T, bool) {
	var zero T
	values := handler.requestSealedCookieValues(c, spec)
	if len(values) == 0 {
		return zero, false
	}

	binder, binderRead := "", false
	for _, raw := range values {
		decoded, err := handler.openCookieValue(spec.name, raw)
		if err != nil {
			continue
		}
		var payload T
		if err := json.Unmarshal(decoded, &payload); err != nil || !valid(payload) {
			continue
		}
		if !binderRead {
			binder, binderRead = handler.requestOIDCBinder(c, time.Now()), true
		}
		if binderMatches(binder, binderHash(payload)) {
			return payload, true
		}
	}
	handler.clearSealedCookie(c, spec)
	return zero, false
}

// binderMatches reports whether payloadHash is the hash of binder. An empty
// value on either side never matches: a payload without a binder is refused,
// not exempted.
func binderMatches(binder string, payloadHash string) bool {
	payloadHash = strings.TrimSpace(payloadHash)
	if binder == "" || payloadHash == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashOIDCBinder(binder)), []byte(payloadHash)) == 1
}

func hashOIDCBinder(binder string) string {
	sum := sha256.Sum256([]byte(binder))
	return hex.EncodeToString(sum[:])
}
