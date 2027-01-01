package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// apiError renders an error response in the format matching the request.
// HTML/HTMX requests get a localized status fragment; JSON requests get the
// standard envelope with both the legacy top-level `error` string key and the
// richer `error_detail` object describing category and target. The top-level
// key stays for backward compatibility with clients that already parse it.
//
// A plain HTML navigation submitting POST /lang is one route-level exception,
// taken here rather than per cause so every refusal on that route — handler,
// CSRF, recovered panic, request deadline — answers the same page. A plain
// HTML POST to one of the auth pages (login, register, forgot/reset password,
// 2FA challenge — plainAuthFormPagePaths) is the second, and it is wider than
// "CSRF or transport-level": isPlainAuthFormPageNavigation is checked before
// spec.Status or spec.Target is ever inspected, so it catches EVERY apiError
// call these routes reach for a request negotiated as plain HTML. That
// negotiation (responseFormat == httpx.ResponseFormatHTML) is
// NegotiateResponseFormat's default arm, so an absent Accept header or a bare
// "*/*" lands here exactly like an explicit text/html — this is deliberate: a
// browser should not see raw JSON for a 500 here any more than for a CSRF 403.
// Two shapes of rejection meet this branch:
//   - transport-level, raised before any handler runs: CSRF 403, 413
//     body-too-large, a 503 request-deadline timeout;
//   - handler-layer, a domain spec the handler itself builds whose Target is
//     the default APIErrorTargetGlobal — "failed to create session"
//     (handlers_auth_session_login.go, handlers_auth_2fa.go), "failed to
//     create reset token", "failed to create account", "failed to seed
//     symptoms", "failed to reset password" — because respondMappedError
//     only routes a Target=APIErrorTargetAuthForm spec through
//     respondAuthError's flash-redirect; a global-target spec falls straight
//     through to apiError however late the handler builds it, and meets this
//     branch the same as a pre-handler transport rejection.
//
// A domain-mapped 429 (the per-IP or per-account login/registration/recovery
// rate limit) is NOT one of these: it carries a spec whose Target is
// APIErrorTargetAuthForm, so respondMappedError dispatches it through
// respondAuthError, which flash-redirects a plain HTML client before apiError
// is ever called — unaffected by this branch. Logout (POST /logout, DELETE
// /api/v1/sessions/current) is deliberately not in that set — its answer is a
// decision for its own issue — so it keeps falling through to the JSON/HTMX
// arms below like every other route.
//
// A plain HTML POST of one of the in-app forms (plainPageFormBackPath) answers
// a refusal as a full page in the shared layout, with a link back to the form
// (sendPageFormRefusalPage), except when the session is gone: then it is a 303
// to /login with the sign-in notice in the flash, the way a page navigation
// without a session already lands there. A day save whose session has just been
// found ended keeps the page: it gives the entry back to be saved after signing
// in (keepRefusedDayEntry). The /lang and auth-form branches
// above answer through that same page, each with its own back link and with
// no redirect: neither is a signed-in form, so neither has a session to lose.
//
// Both markup arms resolve the request's locale catalogue via
// ensureRequestMessages before rendering: a mapped rejection can be produced
// on a context LanguageMiddleware never touched — fiber's own body/head
// rejections (413/431), which reach the ErrorHandler before any middleware
// runs; an error or recovered panic from middleware registered ahead of it;
// and the calendar feed route, which the middleware skips — and without this
// a fragment renders its own machine key as the visible message. It is a
// no-op when messages are already present, so a request that already passed
// LanguageMiddleware pays nothing extra. The JSON envelope carries no
// localized text, so it does not need the catalogue at all.
func (handler *Handler) apiError(c fiber.Ctx, spec APIErrorSpec) error {
	if isLanguageSwitchPageNavigation(c) {
		return handler.respondLanguageSwitchRefusalPage(c, spec)
	}
	if isPlainAuthFormPageNavigation(c) {
		return handler.respondPlainAuthFormPageRefusal(c, spec)
	}
	if back, ok := plainPageFormBackPath(c); ok {
		// plainPageFormBackPath admits only a browser form, so !acceptsJSON
		// always holds here; it is spelled out so the redirect reads as the
		// HTML surface it is, which a JSON client never reaches.
		if !acceptsJSON(c) && isSignedOutRefusal(spec) && keptDayEntry(c) == nil {
			return handler.redirectSignedOutRefusal(c, spec)
		}
		handler.ensureRequestMessages(c)
		return handler.sendPageFormRefusalPage(c, spec, back)
	}
	if responseFormat(c) == httpx.ResponseFormatHTMX {
		handler.ensureRequestMessages(c)
		return sendHTMLFragment(c.Status(spec.Status), localizedStatusErrorMarkup(c, spec))
	}
	return c.Status(spec.Status).JSON(apiErrorEnvelope(spec))
}

// isSignedOutRefusal reports whether spec is the refusal for a request that
// carries no session at all (AuthRequired, OwnerOnly, a handler finding no
// user). On a form submitted without JavaScript, the page-shaped refusal's back
// link would only bounce off AuthRequired again, so apiError sends the browser
// to the sign-in page instead, the notice riding the flash the sign-in page
// reads. Other 401s — a wrong current password, a wrong second-factor code —
// carry their own key, come from a signed-in session, and keep the page with
// its link back to the form.
func isSignedOutRefusal(spec APIErrorSpec) bool {
	return spec.Key == unauthorizedErrorKey
}

// apiErrorEnvelope is the JSON body every mapped rejection answers with. It is
// factored out so a response that carries an EXTENSION member — today only the
// rate limiters' retry_after_seconds — adds it to the same envelope rather than
// replacing it with a shape of its own.
func apiErrorEnvelope(spec APIErrorSpec) fiber.Map {
	return fiber.Map{
		"error": spec.Key,
		"error_detail": fiber.Map{
			"key":      spec.Key,
			"category": string(spec.Category),
			"target":   string(spec.Target),
		},
	}
}

// localizedStatusErrorMarkup renders one spec as the shared status-error
// fragment: the localized message plus the stable key next to it, so a test or
// a Playwright spec asserts the key and never the copy.
func localizedStatusErrorMarkup(c fiber.Ctx, spec APIErrorSpec) string {
	return httpx.StatusErrorMarkup(localizedStatusError(c, spec))
}

// localizedStatusError resolves the text and the stable key the status-error
// markup shows for spec, whichever carrier renders it: the fragment above or
// the page-form refusal page.
func localizedStatusError(c fiber.Ctx, spec APIErrorSpec) (message string, flashKey string) {
	rendered := spec.Key
	flashKey = spec.Key
	if key := services.AuthErrorTranslationKey(spec.Key); key != "" {
		flashKey = key
		if localized, translated := lookupErrorMessage(c, key); translated {
			rendered = localized
		}
	} else if localized, translated := lookupMessage(currentMessages(c), spec.Key); translated {
		rendered = localized
	}
	return rendered, flashKey
}

// respondLanguageSwitchRefusalPage answers one mapped spec on POST /lang as the
// page-form refusal page (sendPageFormRefusalPage): the shared layout with
// <html lang>, the localized message, its stable key and a link back to the
// form's sanitized `next` path. It is the arm for a client that is a browser
// performing a full-page form navigation rather than an API caller: the JSON
// envelope would be painted into the browser window as text. The catalogue is
// resolved here because a refusal can be produced before LanguageMiddleware has
// run (the edge limiters sit ahead of it), and without it the page renders its
// own machine key as the visible message and the default language as its lang.
//
// Status and stable key still come from the spec, so this changes the carrier
// and nothing about the contract; no cookie is added to whatever the refused
// request already set. Used by every /lang refusal: apiError's language-switch
// branch, the handler's own (respondPageFormMappedError) and the limiter's
// (respondRateLimitedPageForm).
func (handler *Handler) respondLanguageSwitchRefusalPage(c fiber.Ctx, spec APIErrorSpec) error {
	handler.ensureRequestMessages(c)
	return handler.sendPageFormRefusalPage(c, spec, languageSwitchBackPath(c))
}

// respondPlainAuthFormPageRefusal is respondLanguageSwitchRefusalPage's
// counterpart for apiError's plain-auth-form-page branch (WEB-84): the same
// page, rendered with no CurrentUser, so it shows nothing an account-agnostic
// fragment did not — the message and key of the spec and one link back. The
// other arm reads its back link from the form's sanitized `next` field, which
// /lang carries and these forms do not; here the back link is the fixed,
// server-owned mapping in plainAuthFormPageBackPaths, keyed by route, so a
// refusal always returns to the actual page the submission came from rather
// than falling back to "/" for want of a `next` field to read.
func (handler *Handler) respondPlainAuthFormPageRefusal(c fiber.Ctx, spec APIErrorSpec) error {
	handler.ensureRequestMessages(c)
	back := plainAuthFormPageBackPath(httpx.RoutingNormalizedPath(c.Path()))
	return handler.sendPageFormRefusalPage(c, spec, back)
}

// respondPageFormMappedError is the page-form counterpart of respondMappedError:
// a plain HTML navigation gets the refusal page above, every other
// negotiation keeps the envelope every mapped rejection answers with. Used by
// `POST /lang` — the one public form with no HTMX and no JavaScript behind it —
// whose limiter refusal already answers in this shape.
func (handler *Handler) respondPageFormMappedError(c fiber.Ctx, spec APIErrorSpec) error {
	if responseFormat(c) != httpx.ResponseFormatHTML {
		return handler.respondMappedError(c, spec)
	}
	handler.logValidationRefusal(c, spec)
	return handler.respondLanguageSwitchRefusalPage(c, spec)
}

// transportErrorSpecsByStatus maps every HTTP status the app can answer as an
// explicit *fiber.Error onto the shared error-spec shape, keyed by status code
// alone. It exists because the envelope is an APP-WIDE contract: a client that
// learned to parse {error, error_detail} for one rejection must not meet the
// framework's bare English string on the next one, and the framework raises
// *fiber.Error for conditions no handler ever sees (an unroutable request, a
// body it cannot decode, a head it cannot parse). Mapping by status is what
// makes the coverage total — a status nothing in this repo raises today still
// answers in the app's own format the day something starts raising it.
//
// Two entries reuse a spec defined elsewhere on purpose, so one status keeps one
// key no matter which layer produced it: 401 shares unauthorizedErrorSpec with
// the auth guard, 404 shares notFoundErrorSpec with the route-level not-found,
// and 429 shares globalRateLimitErrorSpec with the limiters. The rest carry
// their own stable machine key, following the snake_case shape the pre-routing
// rejections established.
//
// The 503 entry is deliberately NOT the deadline guard's key: an expired request
// budget answers 503 "request_timeout" through RespondRequestTimeout, which is a
// statement about the caller's request, while a bare 503 raised as a fiber error
// is a statement about the server. Same status, different cause, different key —
// which is exactly what a machine key is for.
var transportErrorSpecsByStatus = map[int]APIErrorSpec{
	fiber.StatusBadRequest:                  globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "bad_request"),
	fiber.StatusUnauthorized:                unauthorizedErrorSpec(),
	fiber.StatusForbidden:                   globalErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "forbidden"),
	fiber.StatusNotFound:                    notFoundErrorSpec(),
	fiber.StatusMethodNotAllowed:            globalErrorSpec(fiber.StatusMethodNotAllowed, APIErrorCategoryValidation, "method_not_allowed"),
	fiber.StatusRequestEntityTooLarge:       globalErrorSpec(fiber.StatusRequestEntityTooLarge, APIErrorCategoryTooLarge, "request_too_large"),
	fiber.StatusUnsupportedMediaType:        globalErrorSpec(fiber.StatusUnsupportedMediaType, APIErrorCategoryValidation, "unsupported_media_type"),
	fiber.StatusTooManyRequests:             globalRateLimitErrorSpec(),
	fiber.StatusRequestHeaderFieldsTooLarge: globalErrorSpec(fiber.StatusRequestHeaderFieldsTooLarge, APIErrorCategoryTooLarge, "request_headers_too_large"),
	fiber.StatusInternalServerError:         globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "internal_error"),
	fiber.StatusServiceUnavailable:          globalErrorSpec(fiber.StatusServiceUnavailable, APIErrorCategoryInternal, "service_unavailable"),
}

// transportErrorSpecForStatus resolves the spec for one status. It is total by
// construction: an unlisted status falls back to its class rather than to the
// framework's text, so no future *fiber.Error can escape the envelope. Anything
// that is not a 4xx or 5xx is answered as 500 — an error handler reached with a
// success or redirect code is a defect in the caller, and honouring that status
// would ship a body claiming failure under a status claiming success.
func transportErrorSpecForStatus(status int) APIErrorSpec {
	if spec, ok := transportErrorSpecsByStatus[status]; ok {
		return spec
	}
	switch {
	case status >= 400 && status < 500:
		return globalErrorSpec(status, APIErrorCategoryValidation, "request_rejected")
	case status >= 500 && status < 600:
		return globalErrorSpec(status, APIErrorCategoryInternal, "internal_error")
	default:
		return transportErrorSpecsByStatus[fiber.StatusInternalServerError]
	}
}

// RespondTransportError answers one status through the same content-negotiated
// formatting as every mapped domain error. It is the single entry point the
// top-level Fiber ErrorHandler in cmd/ovumcy uses for every explicit
// *fiber.Error and for the generic 500 it substitutes for a raw error or a
// recovered panic.
//
// Only the STATUS crosses this boundary. The *fiber.Error's message never does:
// it is framework English at best and, for an error wrapped by a handler,
// arbitrary internal text at worst — table names, file paths, driver messages.
// The client gets the app's own stable key instead, which is both safer and more
// useful to parse.
func (handler *Handler) RespondTransportError(c fiber.Ctx, status int) error {
	return handler.respondGlobalMappedError(c, transportErrorSpecForStatus(status))
}

// requestTooLargeErrorSpec maps a transport-level 413 (fiber's BodyLimit
// rejection) to the shared error-spec shape. The stable key "request_too_large"
// lets a JSON client (for example the settings restore flow, whose payload is
// the one large body the app accepts) resolve a localized message without the
// server ever echoing the rejected body. Kept as a global spec: the limit is
// enforced before any handler runs, so there is no form to scope it to.
func requestTooLargeErrorSpec() APIErrorSpec {
	return transportErrorSpecForStatus(fiber.StatusRequestEntityTooLarge)
}

// RespondRequestEntityTooLarge renders the mapped 413 through the same
// content-negotiated formatting as every other mapped error: a stable JSON
// envelope for API/HTMX-JSON clients, a localized status fragment for HTMX.
// It is exported because fiber enforces BodyLimit in its core server error
// path (App.serverErrorHandler) on a fresh context before app middleware runs,
// so the top-level ErrorHandler in cmd/ovumcy must reach it directly rather
// than through a route handler. On that early path request-scoped messages
// are absent, but apiError resolves the catalogue itself via
// ensureRequestMessages before either markup arm, so the localized fragment
// still renders real copy rather than falling back to the stable key.
func (handler *Handler) RespondRequestEntityTooLarge(c fiber.Ctx) error {
	return handler.apiError(c, requestTooLargeErrorSpec())
}

// requestTimeoutErrorSpec maps a request that outlived its budget
// (RequestBudget, enforced by RequestDeadlineGuard) to the shared error-spec
// shape. 503 rather than 500: nothing about the request was wrong and the
// condition is transient, so the stable key "request_timeout" tells a client to
// retry rather than to report a fault. Global for the same reason as its 413
// sibling — the deadline expires somewhere below the handler, so there is no
// form field to scope it to.
func requestTimeoutErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusServiceUnavailable, APIErrorCategoryInternal, "request_timeout")
}

// RespondRequestTimeout renders that 503 through the same content-negotiated
// formatting as every other mapped error. Exported because the guard that
// detects the condition is middleware, registered in the composition root.
func (handler *Handler) RespondRequestTimeout(c fiber.Ctx) error {
	return handler.apiError(c, requestTimeoutErrorSpec())
}

// requestHeadersTooLargeErrorSpec maps a transport-level 431 (the request head —
// start line plus every header, cookies included — not fitting fasthttp's read
// buffer) to the shared error-spec shape, for the same reason as the 413 above:
// the client should get a stable key rather than fiber's bare
// "Request Header Fields Too Large" string.
func requestHeadersTooLargeErrorSpec() APIErrorSpec {
	return transportErrorSpecForStatus(fiber.StatusRequestHeaderFieldsTooLarge)
}

// RespondRequestHeadersTooLarge renders the mapped 431 through the shared
// negotiation, and is exported for the same reason as its 413 sibling: fiber
// raises this from its core server error path on a context whose request head
// never parsed, so the top-level ErrorHandler in cmd/ovumcy must reach it
// directly. Nothing about the rejected request is echoed — with an unparseable
// head there is no method, path, or cookie value to leak even by accident.
func (handler *Handler) RespondRequestHeadersTooLarge(c fiber.Ctx) error {
	return handler.apiError(c, requestHeadersTooLargeErrorSpec())
}

func (handler *Handler) respondAuthError(c fiber.Ctx, spec APIErrorSpec) error {
	return handler.respondAuthErrorChannel(c, spec, handler.setFlashCookie, true)
}

// respondAuthErrorCSRFExempt is respondAuthError's counterpart for a refusal
// reached from a rate limiter (WEB-40 round 5): every limiter.Config in
// cmd/ovumcy/server.go is mounted ahead of csrf.New, so a limiter's refusal on
// an auth-form path carries no CSRF token and no proof the request is
// same-origin — the per-IP budget it spends is charged identically for a
// cross-site, token-less flood. It shares every redirect target
// respondAuthErrorChannel computes with respondAuthError — the two must never
// send the same path to a different page — but writes the CSRF-exempt slot
// instead of the page slot, and never copies a request-supplied value (the
// forgot-password email) into it: an attacker who trips the limiter chooses
// that value. See respondRateLimitedFormError for the dispatch this feeds.
func (handler *Handler) respondAuthErrorCSRFExempt(c fiber.Ctx, spec APIErrorSpec) error {
	return handler.respondAuthErrorChannel(c, spec, handler.setCSRFExemptFlashCookie, false)
}

// respondAuthErrorChannel is respondAuthError and respondAuthErrorCSRFExempt's
// shared routing: which page a spec's path redirects to. writeFlash picks the
// cookie (page slot or CSRF-exempt slot); includeForgotEmail is false only for
// the limiter-originated caller, which must never carry a request-supplied
// value into either slot.
func (handler *Handler) respondAuthErrorChannel(c fiber.Ctx, spec APIErrorSpec, writeFlash func(fiber.Ctx, FlashPayload), includeForgotEmail bool) error {
	path := httpx.RoutingNormalizedPath(c.Path())
	if (isV1AuthFormPath(path) || strings.HasPrefix(path, "/auth/oidc")) && !acceptsJSON(c) && !isHTMX(c) {
		flash := FlashPayload{AuthError: spec.Key}
		switch path {
		case "/api/v1/users":
			writeFlash(c, flash)
			return c.Redirect().Status(fiber.StatusSeeOther).To("/register")
		case "/api/v1/sessions":
			writeFlash(c, flash)
			return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
		case "/api/v1/password-resets":
			if includeForgotEmail {
				input := forgotPasswordInput{}
				_ = bindRequestBody(c, &input)
				flash.ForgotEmail = services.NormalizeAuthEmail(input.Email)
			}
			writeFlash(c, flash)
			return c.Redirect().Status(fiber.StatusSeeOther).To("/forgot-password")
		case "/auth/oidc", "/auth/oidc/start", "/auth/oidc/callback":
			// The SSO limiter (cmd/ovumcy/server.go) is mounted on the whole
			// /auth/oidc prefix with no method filter, so a cross-site top-level
			// GET navigation can trip it and land here carrying no CSRF token or
			// first-party proof (WEB-40): the exempt channel, never the shared
			// page slot a same-origin navigation may have pending. Unconditional:
			// every caller of this arm is already such a request, whether or not
			// it came from the limiter.
			handler.setCSRFExemptFlashCookie(c, flash)
			return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
		case "/api/v1/password-resets/redeem":
			writeFlash(c, flash)
			return c.Redirect().Status(fiber.StatusSeeOther).To("/reset-password")
		case "/api/v1/sessions/2fa-challenge":
			writeFlash(c, flash)
			return c.Redirect().Status(fiber.StatusSeeOther).To("/auth/2fa")
		case "/api/v1/sessions/current":
			// No <form> can submit DELETE and there is no page to send the client
			// back to, so a plain client refused here by either limiter gets the
			// mapped-error envelope, never a redirect (WEB-72).
			return handler.apiError(c, spec)
		// default is reachable: the SSO limiter is mounted on the whole /auth/oidc
		// prefix (not just start/callback), so a refusal on a sub-path with no case
		// of its own — the OIDC logout bridge, its redirect leg,
		// callback/continue — lands here too. Every one of those is a page-flow
		// continuation, so the same /login redirect it already gets for the listed
		// cases is the right fallback, not a gap.
		default:
			// Same reasoning as the /auth/oidc case above: this arm is every
			// other /auth/oidc/* sub-path the SSO limiter also covers, reachable
			// the same cross-site, token-less way (WEB-40).
			handler.setCSRFExemptFlashCookie(c, flash)
			return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
		}
	}
	return handler.apiError(c, spec)
}

// isV1AuthFormPath enumerates the v1 auth endpoints that accept browser form
// submissions and therefore need flash-redirect handling on error. Listed
// explicitly rather than prefix-matched on /api/v1/ because the broader v1
// surface (days, symptoms, settings) returns JSON or HTMX status fragments
// and must NOT flash-redirect on error.
//
// DELETE /api/v1/sessions/current stays a member although no <form> can submit
// DELETE: this predicate also selects RespondAPIRateLimited's spec for the
// app-wide /api limiter, whose auth_form target JSON and HTMX clients already
// see. respondAuthError refuses the redirect for it with its own case instead.
func isV1AuthFormPath(path string) bool {
	switch path {
	case "/api/v1/users", "/api/v1/sessions", "/api/v1/sessions/current",
		"/api/v1/sessions/2fa-challenge", "/api/v1/password-resets",
		"/api/v1/password-resets/redeem":
		return true
	}
	return false
}

func (handler *Handler) respondSettingsError(c fiber.Ctx, spec APIErrorSpec) error {
	return handler.respondSettingsErrorChannel(c, spec, handler.setFlashCookie)
}

// respondSettingsErrorCSRFExempt is respondSettingsError's counterpart for a
// refusal reached from a rate limiter (WEB-40 round 5): the /api catch-all
// limiter (cmd/ovumcy/server.go) is mounted ahead of csrf.New and reaches the
// settings-form target the same token-less, cross-site-reachable way the auth
// limiters reach respondAuthErrorCSRFExempt. See respondRateLimitedFormError.
func (handler *Handler) respondSettingsErrorCSRFExempt(c fiber.Ctx, spec APIErrorSpec) error {
	return handler.respondSettingsErrorChannel(c, spec, handler.setCSRFExemptFlashCookie)
}

func (handler *Handler) respondSettingsErrorChannel(c fiber.Ctx, spec APIErrorSpec, writeFlash func(fiber.Ctx, FlashPayload)) error {
	if isHTMX(c) {
		rendered := spec.Key
		flashKey := spec.Key
		if key := services.AuthErrorTranslationKey(spec.Key); key != "" {
			flashKey = key
			if localized, translated := lookupErrorMessage(c, key); translated {
				rendered = localized
			}
		}
		// A limiter answers here before markOwnAnswer has run.
		c.Set(ownAnswerHeader, "1")
		return sendHTMLFragment(c.Status(fiber.StatusOK), httpx.StatusErrorMarkup(rendered, flashKey))
	}
	if strings.HasPrefix(httpx.RoutingNormalizedPath(c.Path()), "/api/v1/users/current") && !acceptsJSON(c) {
		payload := FlashPayload{SettingsError: spec.Key}
		destination := "/settings"
		if httpx.RoutingNormalizedPath(c.Path()) == "/api/v1/users/current/recovery-code" {
			// Without script the refusal reloads the page; the anchor puts the
			// reader back at the form it is about instead of at the top, and
			// the target makes the block show the refusal in its own island
			// rather than in the banner above the fold.
			payload.SettingsErrorTarget = flashTargetRecoveryCode
			destination += "#settings-recovery-code"
		}
		writeFlash(c, payload)
		return c.Redirect().Status(fiber.StatusSeeOther).To(destination)
	}
	return handler.apiError(c, spec)
}

// redirectSettingsRefusal flashes a refusal the SETTINGS page can render and
// sends the browser back to it. Every OIDC step-up that authorizes a settings
// action completes on /auth/oidc/callback and finishes by redirecting to
// /settings, so its refusals cannot answer through respondMappedError above —
// they have to ride a flash across the redirect.
//
// The channel is not interchangeable. buildSettingsViewData feeds the settings
// view service only flash.SettingsSuccess and flash.SettingsError; flash.AuthError
// is read exclusively by the auth pages (auth_page_view_helpers.go), which a
// redirect to /settings never reaches. A refusal flashed as AuthError is
// therefore consumed by nothing: the owner lands on an unchanged settings page
// and cannot tell a refused step-up from a successful one, while the success
// arm's SettingsSuccess renders. Regression:
// TestSettingsStepupRefusalsRenderOnTheSettingsPage.
//
// The key must also be one services.AuthErrorTranslationKey maps (that is the
// lookup resolveSettingsStatusKeys performs on the flashed error), or the banner
// renders empty for the same reason. Regression:
// TestEverySettingsStepupRefusalKeyMapsToLocalizedCopy.
func (handler *Handler) redirectSettingsRefusal(c fiber.Ctx, spec APIErrorSpec) error {
	handler.logValidationRefusal(c, spec)
	handler.setFlashCookie(c, FlashPayload{SettingsError: spec.Key})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

// redirectSettingsRefusalCSRFExempt is redirectSettingsRefusal's twin for a
// refusal reached through a CSRF-exempt/token-less request (WEB-40): today
// that is only requireFirstPartyRequest's own refusal for the OIDC step-up
// continue route, which fires on the cross-site request the guard exists to
// name. Same shape, same channel discipline (SettingsError only, /settings),
// different cookie — see exemptFlashCookieSpec.
func (handler *Handler) redirectSettingsRefusalCSRFExempt(c fiber.Ctx, spec APIErrorSpec) error {
	handler.logValidationRefusal(c, spec)
	handler.setCSRFExemptFlashCookie(c, FlashPayload{SettingsError: spec.Key})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

// redirectSettingsRefusalForRequestOrigin is redirectSettingsRefusal's third
// variant, for a site the state secret alone does not gate: the request could
// be the owner's own same-origin return OR a request Sec-Fetch-Site does not
// affirmatively label same-origin (WEB-40 round 3). It defers the slot choice
// to setFlashCookieForRequestOrigin rather than picking one unconditionally,
// unlike its two siblings above which each know their call site is always one
// or the other.
func (handler *Handler) redirectSettingsRefusalForRequestOrigin(c fiber.Ctx, spec APIErrorSpec) error {
	handler.logValidationRefusal(c, spec)
	handler.setFlashCookieForRequestOrigin(c, FlashPayload{SettingsError: spec.Key})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

// redirectSignedOutRefusal answers a refusal raised once the session the request
// came with is over: a revocation raced the change, or the change committed and
// no session could be re-issued past it. Neither
// redirectSettingsRefusal nor respondSettingsError's plain-HTML arm can carry
// it — /settings needs a session, so AuthRequired bounces the
// browser to /login and the SettingsError flash is read by nothing there. The
// refusal rides flash.AuthError, the channel the sign-in page reads, and the
// browser is sent to /login directly (HX-Redirect for HTMX, whose swapped
// fragment would sit on a page that no longer has a session). A browser that
// another tab has signed in again since is passed on to /settings
// (carryReplacedSessionRefusal). Like
// redirectSettingsRefusal it ignores Accept: a step-up callback is a navigation
// back from the provider, and a page is the only answer it can show.
func (handler *Handler) redirectSignedOutRefusal(c fiber.Ctx, spec APIErrorSpec) error {
	handler.setFlashCookie(c, FlashPayload{AuthError: spec.Key})
	if isHTMX(c) {
		c.Set("HX-Redirect", "/login")
		return c.SendStatus(fiber.StatusOK)
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
}

// respondSignedOutRefusal is redirectSignedOutRefusal for a route that also
// serves scripts. A JSON client keeps the mapped status and key, and so does a
// fetch naming neither JSON nor text/html (*/* or no Accept): it would follow a
// 303 to the sign-in page's 200 and read the refused or half-applied change as
// saved. Only HTMX and a page navigation are sent to /login. Every signed-out
// refusal a script can reach goes through here, owner-session mappers included,
// so this is the one fence. Regression:
// TestEverySignedOutRefusalCallerKeepsAFetchOnTheEnvelope.
func (handler *Handler) respondSignedOutRefusal(c fiber.Ctx, spec APIErrorSpec) error {
	if acceptsJSON(c) {
		return handler.respondMappedError(c, spec)
	}
	if !isHTMX(c) && !acceptsHTMLPage(c) {
		return handler.apiError(c, spec)
	}
	return handler.redirectSignedOutRefusal(c, spec)
}
