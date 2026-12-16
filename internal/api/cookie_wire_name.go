package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"
)

// csrfCookieName is the base name of the fiber csrf middleware's token cookie.
// The middleware is mounted in cmd/ovumcy and reads its cookie by the wire name
// CSRFCookieWireName returns; the retraction of the pre-prefix copy
// (expireRetiredCookies) needs the base name here.
const csrfCookieName = "ovumcy_csrf"

const (
	hostCookiePrefix   = "__Host-"
	secureCookiePrefix = "__Secure-"
)

// cookieWireName is the one place a cookie's name on the wire is decided. Under
// COOKIE_SECURE a Path=/ cookie takes `__Host-` and any other path `__Secure-`.
// Only `__Host-` makes the browser refuse one set by a sibling subdomain for the
// parent domain (cookie tossing, WEB-573); `__Secure-` allows Domain, which the
// OIDC binder answers for the narrow-path cookies (oidc_binder_cookie.go,
// WEB-581). With COOKIE_SECURE off the name is unchanged, since
// a prefixed cookie needs Secure and a secure origin to be stored at all.
func cookieWireName(name, path string, secure bool) string {
	if !secure {
		return name
	}
	if path == "/" {
		return hostCookiePrefix + name
	}
	return secureCookiePrefix + name
}

// cookieName is the spec's cookie under its wire name for this deployment. The
// sealing AAD stays bound to spec.name, so the prefix changes where a value is
// carried, never what it opens to.
func (handler *Handler) cookieName(spec sealedCookieSpec) string {
	return cookieWireName(spec.name, spec.path, handler.cookieSecure)
}

// preferenceCookieName is a plaintext preference cookie (languageCookieName,
// timezoneCookieName) under its wire name. Both are Path=/, so COOKIE_SECURE
// gives them `__Host-` (WEB-582): a sibling subdomain could otherwise plant
// ovumcy_tz for the parent domain and move the day autosave and onboarding
// write to. Page JS writes the timezone cookie under the name base.html hands it.
func (handler *Handler) preferenceCookieName(name string) string {
	return cookieWireName(name, "/", handler.cookieSecure)
}

// requestPreferenceCookie is the request's value of a preference cookie, read
// under its wire name only, like requestSealedCookie.
func (handler *Handler) requestPreferenceCookie(c fiber.Ctx, name string) string {
	return strings.TrimSpace(c.Cookies(handler.preferenceCookieName(name)))
}

// requestSealedCookie is the raw value the request carries for the spec's
// cookie, read under its wire name only: a same-named cookie without the
// prefix is exactly what a sibling subdomain could have planted.
func (handler *Handler) requestSealedCookie(c fiber.Ctx, spec sealedCookieSpec) string {
	return strings.TrimSpace(c.Cookies(handler.cookieName(spec)))
}

// requestSealedCookieValues is every non-empty value the request carries under
// the spec's wire name, in header order. A `__Secure-` cookie a sibling planted
// with Domain arrives beside the host's own under the same name, and may come
// first, so a reader that must tell them apart reads them all.
func (handler *Handler) requestSealedCookieValues(c fiber.Ctx, spec sealedCookieSpec) []string {
	name := handler.cookieName(spec)
	var values []string
	for key, value := range c.Request().Header.Cookies() {
		if string(key) != name {
			continue
		}
		if trimmed := strings.TrimSpace(string(value)); trimmed != "" {
			values = append(values, trimmed)
		}
	}
	return values
}

// AuthCookieWireName is the session cookie's name for a deployment. Its
// presence says nothing about validity; only AuthRequired decides that.
func AuthCookieWireName(cookieSecure bool) string {
	return cookieWireName(authCookieName, authCookieSpec.path, cookieSecure)
}

// CSRFCookieWireName is the csrf middleware's cookie name for a deployment;
// the middleware is mounted at Path=/.
func CSRFCookieWireName(cookieSecure bool) string {
	return cookieWireName(csrfCookieName, "/", cookieSecure)
}

// RetirePrePrefixCookies expires, under COOKIE_SECURE, the unprefixed auth and
// CSRF cookies a browser still holds from before WEB-573, and the unprefixed
// language and timezone cookies from before WEB-582. None of these names is
// read any more, so the stale session cookie would otherwise ride along on every
// request until it expired. Two kinds of request are skipped. The calendar
// feed never sets a cookie (docs/SECURITY_INVARIANTS.md → Calendar feed
// subscription), and the predicate is the one the CSRF middleware's Next keys
// on. The public static files and health probes set none either, because a
// shared cache would replay it: the composition root wraps this handler with
// its own cookieless-read check, and the next ordinary page retires them.
func (handler *Handler) RetirePrePrefixCookies(c fiber.Ctx) error {
	if handler.cookieSecure && !IsCalendarFeedRequest(c.Method(), c.Path()) {
		handler.expireRetiredCookies(c)
		handler.expireRetiredPreferenceCookies(c)
	}
	return c.Next()
}
