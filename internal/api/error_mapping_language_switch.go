package api

import (
	"fmt"
	"html/template"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// languageSwitchBackLabelKey labels the way back out of a refused language
// switch.
const languageSwitchBackLabelKey = "common.back"

// isLanguageSwitchPageNavigation reports whether c is a plain HTML navigation
// submitting the language-switch form — the app's one public form with no HTMX
// and no JavaScript behind it. Its refusal replaces the whole page, so whichever
// layer raises it (the handler, CSRF, a recovered panic, the request deadline)
// a JSON envelope would be painted into the browser window as text.
//
// Scoped to POST because the route and its limiter are POST-only: any other
// method on the path is an unrouted request and answers like one everywhere else.
func isLanguageSwitchPageNavigation(c fiber.Ctx) bool {
	return c.Method() == fiber.MethodPost &&
		httpx.RoutingNormalizedPath(c.Path()) == LanguageSwitchPath &&
		responseFormat(c) == httpx.ResponseFormatHTML
}

// languageSwitchBackPath is the link a refused language switch offers back: the
// form's sanitized `next` path, "/" when it has none. The refusal replaces the
// whole page the browser shows, and without the link a refused switch — most
// often an idle CSRF token — is a dead end. /lang is the one plain form that
// carries a `next` field to read the back link from; the plain auth-form pages
// (WEB-84) have no such field and use a fixed, route-mapped back path instead.
//
// A refusal is the arm a cross-site post reaches (it carries no CSRF token), so
// the page does not reflect what such a post names: the query keeps only the
// current-path allowlist, and a path outside the plain page-path shape, or one
// that would start a provider sign-in, falls back to "/".
//
// A refusal can run ahead of requestBodyLimitGuard (the edge limiter) or answer
// its 413, so `next` is read only from the plain urlencoded body the /lang form
// sends: a multipart or Content-Encoding body is never parsed or decoded here.
func languageSwitchBackPath(c fiber.Ctx) string {
	request := c.Request()
	mediaType, _, _ := strings.Cut(string(request.Header.ContentType()), ";")
	if len(request.Header.ContentEncoding()) != 0 || !strings.EqualFold(strings.TrimSpace(mediaType), fiber.MIMEApplicationForm) {
		return "/"
	}
	back := services.SanitizeCurrentPathQuery(services.SanitizeRedirectPath(string(request.PostArgs().Peek("next")), "/"))
	path, _, _ := strings.Cut(back, "?")
	if !isPlainPagePath(path) || services.IsProviderSignInPath(path) {
		return "/"
	}
	return back
}

func isPlainPagePath(path string) bool {
	if path == "" || path[0] != '/' || len(path) > 128 {
		return false
	}
	for _, char := range path {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9', char == '/', char == '-', char == '_':
		default:
			return false
		}
	}
	return !strings.Contains(path, "//")
}

// sendStatusFragmentWithBackLink answers one mapped spec as the shared status
// fragment followed by a link to `back`: the floor sendPageFormRefusalPage falls
// back to when the page cannot render. The fragment then replaces the whole page
// the browser was looking at, so without the link a refusal is a dead end.
// Status and stable key still come from the spec; `back` is the only thing
// that varies between callers, and each caller is responsible for it being
// safe (a fixed, server-owned path, or a value already run through
// services.SanitizeRedirectPath) — this helper does not sanitize it again.
func sendStatusFragmentWithBackLink(c fiber.Ctx, spec APIErrorSpec, back string) error {
	label := languageSwitchBackLabelKey
	if localized, translated := lookupMessage(currentMessages(c), languageSwitchBackLabelKey); translated {
		label = localized
	}
	markup := localizedStatusErrorMarkup(c, spec) + fmt.Sprintf(
		"<p><a href=\"%s\">%s</a></p>",
		template.HTMLEscapeString(back),
		template.HTMLEscapeString(label),
	)
	return sendHTMLFragment(c.Status(spec.Status), markup)
}
