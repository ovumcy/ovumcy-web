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
	if hash, ok := c.Locals(oidcBinderLocalsKey{}).(string); ok && hash != "" {
		return hash, nil
	}
	now := time.Now()
	binder := handler.requestOIDCBinder(c, now)
	if binder == "" {
		minted, err := security.RandomString(43, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
		if err != nil {
			return "", err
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
	hash := hashOIDCBinder(binder)
	c.Locals(oidcBinderLocalsKey{}, hash)
	return hash, nil
}

// requestOIDCBinder is the binder this request presents, or "" when it carries
// none that opens and is still valid. A presented value it refuses is retracted
// in this response, the convention every sealed-cookie reader follows; a mint
// later in the same response overwrites that clear.
func (handler *Handler) requestOIDCBinder(c fiber.Ctx, now time.Time) string {
	raw := handler.requestSealedCookie(c, oidcBinderCookieSpec)
	if raw == "" {
		return ""
	}
	decoded, err := handler.openCookieValue(oidcBinderCookieName, raw)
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

// requestMatchesOIDCBinder reports whether a payload's binder hash is the one
// for the binder this request presents. An empty hash on either side never
// matches: a payload without a binder is refused, not exempted.
func (handler *Handler) requestMatchesOIDCBinder(c fiber.Ctx, payloadHash string) bool {
	payloadHash = strings.TrimSpace(payloadHash)
	if payloadHash == "" {
		return false
	}
	binder := handler.requestOIDCBinder(c, time.Now())
	if binder == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashOIDCBinder(binder)), []byte(payloadHash)) == 1
}

func hashOIDCBinder(binder string) string {
	sum := sha256.Sum256([]byte(binder))
	return hex.EncodeToString(sum[:])
}
