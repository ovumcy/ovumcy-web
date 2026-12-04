package api

import (
	"time"

	"github.com/gofiber/fiber/v3"
)

// sealedCookieSpec describes the transport attributes of one sealed-cookie
// kind. Each cookie file keeps its own payload shape, serialization, and
// validity rules and declares a spec next to its name constant; the
// write/clear helpers below own the attribute boilerplate, so a
// cross-cutting cookie-attribute change (SameSite policy, Partitioned,
// Domain) is a one-place edit instead of a hand-sweep over every producer.
type sealedCookieSpec struct {
	name string
	path string
	// sameSite defaults to "Lax" when empty.
	sameSite string
	// forceSecure marks cross-site cookies (SameSite=None) that must be
	// Secure regardless of COOKIE_SECURE — browsers reject SameSite=None
	// without Secure. Applies to both write and clear: a clear without
	// Secure is itself a SameSite=None cookie the browser drops instead of
	// honoring, leaving the stale cookie in place.
	forceSecure bool
}

func (spec sealedCookieSpec) sameSiteOrLax() string {
	if spec.sameSite == "" {
		return "Lax"
	}
	return spec.sameSite
}

// writeSealedCookie seals plaintext for the spec's cookie and writes it with
// the canonical attribute set (HttpOnly, SameSite, Secure per deployment).
// A zero expires writes a session-scoped cookie (payloads carry their own
// TTL in that case).
func (handler *Handler) writeSealedCookie(c fiber.Ctx, spec sealedCookieSpec, plaintext []byte, expires time.Time) error {
	sealed, err := handler.sealCookie(spec, plaintext, expires)
	if err != nil {
		return err
	}
	handler.writeSealed(c, sealed)
	return nil
}

// sealedCookie is a cookie value already sealed and not yet written. Sealing
// is the half that can fail; writing it cannot, so a caller that must not
// commit anything it could then fail to hand over seals first and writes
// after (the recovery-code rotations, WEB-58).
type sealedCookie struct {
	spec    sealedCookieSpec
	value   string
	expires time.Time
}

func (handler *Handler) sealCookie(spec sealedCookieSpec, plaintext []byte, expires time.Time) (sealedCookie, error) {
	encoded, err := handler.sealCookieValue(spec.name, plaintext)
	if err != nil {
		return sealedCookie{}, err
	}
	return sealedCookie{spec: spec, value: encoded, expires: expires}, nil
}

func (handler *Handler) writeSealed(c fiber.Ctx, sealed sealedCookie) {
	spec := sealed.spec
	cookie := &fiber.Cookie{
		Name:     handler.cookieName(spec),
		Value:    sealed.value,
		Path:     spec.path,
		HTTPOnly: true,
		Secure:   handler.cookieSecure || spec.forceSecure,
		SameSite: spec.sameSiteOrLax(),
	}
	if !sealed.expires.IsZero() {
		cookie.Expires = sealed.expires
	}
	c.Cookie(cookie)
}

// clearSealedCookie expires the spec's cookie with attributes matching the
// write path, so the browser reliably drops it.
func (handler *Handler) clearSealedCookie(c fiber.Ctx, spec sealedCookieSpec) {
	c.Cookie(&fiber.Cookie{
		Name:     handler.cookieName(spec),
		Value:    "",
		Path:     spec.path,
		HTTPOnly: true,
		Secure:   handler.cookieSecure || spec.forceSecure,
		SameSite: spec.sameSiteOrLax(),
		Expires:  time.Now().Add(-1 * time.Hour),
	})
}

// withdrawSealedCookie drops a Set-Cookie for the spec queued earlier in this
// response, leaving the browser's copy exactly as the request carried it.
func (handler *Handler) withdrawSealedCookie(c fiber.Ctx, spec sealedCookieSpec) {
	c.Response().Header.DelCookie(handler.cookieName(spec))
}

// retiredCookieNames are the pre-prefix names a COOKIE_SECURE deployment issued
// before WEB-573; sealed-cookie-guard holds this list to exactly these two.
var retiredCookieNames = [...]string{authCookieName, csrfCookieName}

// retiredSealedCookieSpecs are the other sealed cookies whose unprefixed copy a
// browser may still hold from before WEB-573. Under COOKIE_SECURE every spec's
// wire name carries a prefix, so the unprefixed name is never a live cookie and
// expiring it at the spec's own path is always safe.
var retiredSealedCookieSpecs = [...]sealedCookieSpec{
	flashCookieSpec,
	exemptFlashCookieSpec,
	recoveryCodeCookieSpec,
	calendarFeedRevealCookieSpec,
	registerPickupCookieSpec,
	resetPasswordCookieSpec,
	oidcStateCookieSpec,
	oidcStepupCookieSpec,
	oidcStepupContinuationCookieSpec,
	oidcLogoutBridgeCookieSpec,
	oidcBinderCookieSpec,
	oidcLinkPendingCookieSpec,
	totpPendingCookieSpec,
	totpSetupCookieSpec,
}

// expireRetiredCookies expires each retired cookie the request still carries,
// so the browser drops a copy no handler reads any more. It reaches only the
// host-only copies this app issued: a Domain= copy a related host planted cannot be
// named, since the request does not say which domain a cookie belongs to; it
// stays until it expires and is never read (SECURITY.md, cookie prefixes).
func (handler *Handler) expireRetiredCookies(c fiber.Ctx) {
	if !handler.cookieSecure {
		return
	}
	for _, spec := range retiredSealedCookieSpecs {
		if c.Cookies(spec.name) == "" {
			continue
		}
		c.Cookie(&fiber.Cookie{
			Name:     spec.name,
			Value:    "",
			Path:     spec.path,
			HTTPOnly: true,
			Secure:   true,
			SameSite: spec.sameSiteOrLax(),
			Expires:  time.Now().Add(-time.Hour),
		})
	}
	for _, retiredCookieName := range retiredCookieNames {
		if c.Cookies(retiredCookieName) == "" {
			continue
		}
		c.Cookie(&fiber.Cookie{
			Name:     retiredCookieName,
			Value:    "",
			Path:     "/",
			HTTPOnly: true,
			Secure:   true,
			SameSite: "Lax",
			Expires:  time.Now().Add(-time.Hour),
		})
	}
}

func (handler *Handler) sealCookieValue(cookieName string, plaintext []byte) (string, error) {
	codec, err := handler.cookieCodec()
	if err != nil {
		return "", err
	}
	return codec.seal(cookieName, plaintext)
}

func (handler *Handler) openCookieValue(cookieName string, raw string) ([]byte, error) {
	codec, err := handler.cookieCodec()
	if err != nil {
		return nil, err
	}
	return codec.open(cookieName, raw)
}

// sealedPayloadBelongsToSession reports whether a sealed payload minted for one
// account may be acted on by the session that presented it. It is the
// cookie-side form of the privacy boundary: an owner id carried by the request
// is never trusted alone, always combined with the session's own.
//
// A zero id on EITHER side is unattributed and never matches. An unattributed
// payload names no account, so there is nothing to scope its contents to — it
// must be refused outright rather than treated as a comparison that does not
// apply. Skipping the comparison in that case would hand whatever the payload
// carries to whichever session happens to hold the cookie.
func sealedPayloadBelongsToSession(payloadUserID uint, sessionUserID uint) bool {
	if payloadUserID == 0 || sessionUserID == 0 {
		return false
	}
	return payloadUserID == sessionUserID
}
