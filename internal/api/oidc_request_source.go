package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
)

// SSORoutePrefix is the prefix every provider sign-in route lives under, and
// the one the SSO rate limiters are mounted on.
const SSORoutePrefix = "/auth/oidc"

const ssoStartPath = SSORoutePrefix + "/start"

// RefuseEmbeddedSSORequests sends an embed, a background fetch or a prefetch of
// an SSO route to /login before the SSO rate limiter counts it. Those routes
// are navigations only, and the limiter is keyed on the address: counted, a few
// images on any page the owner visits would spend their sign-in attempts and
// refuse the provider's own return. The refusal starts no flow, writes no
// cookie and reads none, so the page cannot tell from it whether this browser
// signed in recently.
//
// It must be mounted ahead of the SSO limiters.
func RefuseEmbeddedSSORequests(handler *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		reason, embedded := embeddedRequestReason(c)
		if !embedded {
			return c.Next()
		}
		action := "auth.oidc_callback"
		if isSSOStartRequest(c) {
			action = "auth.oidc_start"
		}
		handler.logSecurityEvent(c, action, "denied", securityEventField("reason", reason))
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
}

// IsForeignSSOStart reports a sign-in start the browser does not state as a
// click on the app's own page: a link from another site or application, a
// bookmark. It may start a flow, but draws on a budget of its own, so another
// page can spend that one only.
func IsForeignSSOStart(c fiber.Ctx) bool {
	if !isSSOStartRequest(c) {
		return false
	}
	_, ownPage := ownPageRequestRefusal(c)
	return !ownPage
}

func isSSOStartRequest(c fiber.Ctx) bool {
	return httpx.RoutingNormalizedPath(c.Path()) == ssoStartPath
}

// embeddedRequestReason reports a request the browser states as something other
// than a page load. A same-origin fetch is not one. An absent header decides
// nothing, as in firstPartyRequestRefusal.
func embeddedRequestReason(c fiber.Ctx) (string, bool) {
	if isWebSocketHandshake(c) {
		return firstPartyRefusedUnsupportedDest, true
	}
	site := strings.TrimSpace(c.Get(headerSecFetchSite))
	offOrigin := site != "" && !strings.EqualFold(site, secFetchSiteSameOrigin) && !strings.EqualFold(site, secFetchSiteNone)
	dest := strings.TrimSpace(c.Get(headerSecFetchDest))
	if dest != "" && !strings.EqualFold(dest, secFetchDestDocument) && (offOrigin || !strings.EqualFold(dest, secFetchDestEmpty)) {
		return firstPartyRefusedUnsupportedDest, true
	}
	mode := strings.TrimSpace(c.Get(headerSecFetchMode))
	if offOrigin && mode != "" && !strings.EqualFold(mode, secFetchModeNavigate) {
		return firstPartyRefusedUnsupportedDest, true
	}
	if strings.Contains(strings.ToLower(c.Get(headerSecPurpose)), secPurposePrefetch) {
		return firstPartyRefusedSpeculativeLoad, true
	}
	return "", false
}
