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

// RefuseUnclickedSSORequests answers, before the SSO rate limiter counts it, an
// SSO request nobody clicked for on the app's own page: a sign-in start from
// anywhere else, and an embed, a background fetch or a prefetch of any other
// SSO route. The limiter is keyed on the address: counted, a few images on any
// page the owner visits would spend their sign-in attempts and refuse the
// provider's own return. The refusal starts no flow, writes no cookie and reads
// none, so the page cannot tell from it whether this browser signed in recently.
//
// It must be mounted ahead of the SSO limiter.
func RefuseUnclickedSSORequests(handler *Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		reason, refused := embeddedRequestReason(c)
		action := "auth.oidc_callback"
		if isSSOStartRequest(c) {
			action = "auth.oidc_start"
			// A HEAD is no navigation and starts nothing: the route answers 404.
			if !refused && c.Method() != fiber.MethodHead {
				var ownPage bool
				reason, ownPage = ssoStartRefusal(c)
				refused = !ownPage
			}
		}
		if refused {
			return handler.refuseSSORequest(c, action, reason)
		}
		return c.Next()
	}
}

func (handler *Handler) refuseSSORequest(c fiber.Ctx, action string, reason string) error {
	handler.logSecurityEvent(c, action, "denied", securityEventField("reason", reason))
	return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
}

// ssoStartRefusal admits a sign-in start only from the app's own page. A
// provider with an open session answers without asking, so a start from
// anywhere else would sign the visitor in with no action of theirs.
//
// An absent Sec-Fetch-Site (an older browser, a proxy that strips it, plain
// HTTP) does not refuse by itself: the Referer decides there. The app's
// Referrer-Policy: same-origin sends it with a click on /login, and another
// page can leave it out but cannot state this origin in it.
func ssoStartRefusal(c fiber.Ctx) (string, bool) {
	if reason, ownPage := ownPageRequestRefusal(c); !ownPage {
		return reason, false
	}
	if strings.TrimSpace(c.Get(headerSecFetchSite)) != "" {
		return "", true
	}
	referers := c.Request().Header.PeekAll(fiber.HeaderReferer)
	if len(referers) == 0 {
		return pageStartRefusedNoInitiator, false
	}
	if len(referers) > 1 || refererOriginRefusal(c, string(referers[0])) != nil {
		return firstPartyRefusedOffOriginInitiator, false
	}
	return "", true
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
