package api

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const totpSetupPagePath = "/settings/2fa"

// SetRequireTOTP makes every account set up two-factor sign-in before it can
// use anything else.
func (handler *Handler) SetRequireTOTP(require bool) {
	handler.requireTOTP = require
}

// totpSetupRequired reports whether user is held at two-factor setup. It reads
// the user row of this request, so it covers every way a session was issued and
// every session already open.
func (handler *Handler) totpSetupRequired(user *models.User) bool {
	return handler.requireTOTP && user != nil && !user.TOTPEnabled
}

// refuseStepupForTOTPSetup answers a provider step-up that would complete a
// sensitive action for an account held at two-factor setup. These completions
// resolve the session themselves, outside AuthRequired.
func (handler *Handler) refuseStepupForTOTPSetup(c fiber.Ctx, action string) error {
	handler.logSecurityError(c, action, totpSetupRequiredErrorSpec())
	return c.Redirect().Status(fiber.StatusSeeOther).To(totpSetupPagePath)
}

// SetAcceptNextTOTPCode also accepts the code of the step after the current one.
func (handler *Handler) SetAcceptNextTOTPCode(accept bool) {
	handler.totpService.SetAcceptNextCode(accept)
}

// AuthRequired decides "is this an API request" on the routing-normalized
// path, not the raw one: the router is case-insensitive and ignores a trailing
// slash, so /API/v1/... reaches the same API handler, and must be refused as
// one (a JSON 4xx) rather than redirected to the sign-in page. A redirect is
// below 400, which the per-IP logout row, skipping only failed requests, would
// count.
func (handler *Handler) AuthRequired(c fiber.Ctx) error {
	user, err := handler.authenticateRequest(c)
	if err != nil {
		// A fault is not a refusal: the session may be live, so neither the
		// sign-in redirect nor the "not signed in" notice may answer it.
		if errors.Is(err, services.ErrAuthSessionLookupFailed) {
			return handler.respondSessionFault(c)
		}
		if errors.Is(err, services.ErrAuthUnsupportedRole) {
			spec := authWebSignInUnavailableErrorSpec()
			// The session cookie is already cleared, so a no-JS form's refusal page
			// would link back to a form that only bounces off this gate with no
			// notice: that browser goes straight to the sign-in page.
			_, plainForm := plainPageFormBackPath(c)
			apiRequest := strings.HasPrefix(httpx.RoutingNormalizedPath(c.Path()), "/api/") || acceptsJSON(c)
			if apiRequest && !plainForm {
				return handler.respondGlobalMappedError(c, spec)
			}
			return handler.redirectSignedOutRefusal(c, spec)
		}
		if strings.HasPrefix(httpx.RoutingNormalizedPath(c.Path()), "/api/") || acceptsJSON(c) {
			return handler.respondGlobalMappedError(c, unauthorizedErrorSpec())
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	c.Locals(contextUserKey, user)
	if handler.totpSetupRequired(user) {
		path := httpx.RoutingNormalizedPath(c.Path())
		wirePath := httpx.RoutingNormalizedPath(string(c.Request().URI().PathOriginal()))
		if services.ShouldEnforceTOTPSetupAccess(c.Method(), wirePath, path) {
			if strings.HasPrefix(path, "/api/") || acceptsJSON(c) {
				return handler.respondGlobalMappedError(c, totpSetupRequiredErrorSpec())
			}
			return redirectToPath(c, totpSetupPagePath)
		}
		// An exempt request skips the onboarding gate too: a new account sets up
		// two-factor sign-in first, and the two gates would otherwise redirect
		// to each other.
		return c.Next()
	}
	if services.RequiresOnboarding(user) {
		// The gate decides on the path the router dispatches on, and is handed
		// the path the request arrived with so it can refuse a request the
		// router rewrote: a release that removes dot segments before matching
		// would otherwise route an exempt-looking onboarding spelling onto a
		// gated handler.
		path := httpx.RoutingNormalizedPath(c.Path())
		wirePath := httpx.RoutingNormalizedPath(string(c.Request().URI().PathOriginal()))
		if services.ShouldEnforceOnboardingAccess(wirePath, path) {
			if strings.HasPrefix(path, "/api/") || acceptsJSON(c) {
				return handler.respondGlobalMappedError(c, onboardingRequiredErrorSpec())
			}
			return c.Redirect().Status(fiber.StatusSeeOther).To("/onboarding")
		}
	}

	return c.Next()
}
