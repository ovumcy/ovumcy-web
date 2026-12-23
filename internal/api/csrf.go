package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/extractors"
	"github.com/gofiber/fiber/v3/middleware/csrf"
)

// CSRFTokenExtractor builds the Fiber v3 extractor that pulls the CSRF token
// from a request. It accepts the legacy `csrf_token` form field (used by
// browser HTMX submissions) and the `X-CSRF-Token` request header (used by
// non-browser API clients). The form field is checked first because it
// dominates browser traffic; the header is the fallback path for programmatic
// clients that do not send form bodies. Neither source blank yields
// `csrf.ErrTokenNotFound` so the middleware's ErrorHandler can classify the
// rejection as a missing token (Fiber v3's extractors.Chain would instead
// surface extractors.ErrNotFound, which our reason mapping does not recognize).
//
// Fiber v3 replaced v2's `KeyLookup: "form:csrf_token"` + func extractor with a
// typed extractors.Extractor; expressing the chain via extractors.FromCustom
// keeps the exact form-then-header order and the ErrTokenNotFound sentinel.
func CSRFTokenExtractor() extractors.Extractor {
	return extractors.FromCustom("csrf_token", func(c fiber.Ctx) (string, error) {
		// The token is bound from a urlencoded or multipart form body and from
		// no other body type. The query string never carries it, and every
		// other body is skipped: this extractor runs ahead of the body-size
		// guard, and the body binder decodes and content-decodes JSON, XML,
		// CBOR and MsgPack (a vendor "+json" type included), so binding one
		// here would inflate a compressed body before that guard could refuse
		// it and would accept a token from a body type the API never
		// declared. A non-form client sends the header.
		if hasFormBody(c) {
			input := struct {
				Token string `form:"csrf_token"`
			}{}
			if bindRequestBody(c, &input) == nil {
				if token := strings.TrimSpace(input.Token); token != "" {
					return unmaskCSRFToken(token), nil
				}
			}
		}
		if token := strings.TrimSpace(c.Get("X-CSRF-Token")); token != "" {
			return unmaskCSRFToken(token), nil
		}
		return "", csrf.ErrTokenNotFound
	})
}

// WithPlainHTTPOriginLayer wraps the token extractor so the Origin/Referer
// check the CSRF middleware runs only behind TLS also runs over plain HTTP.
// The middleware calls its extractor exactly when it validates a request (an
// unsafe method on a route its Next predicate did not exempt) and after its own
// Origin check, so the layer inherits both the exemption and the method scope
// instead of restating them. Over HTTPS the middleware already refuses all of
// this itself, so the layer stands down there.
func WithPlainHTTPOriginLayer(inner extractors.Extractor) extractors.Extractor {
	return extractors.FromCustom("csrf_token", func(c fiber.Ctx) (string, error) {
		if err := plainHTTPOriginRefusal(c); err != nil {
			return "", err
		}
		return inner.Extract(c)
	})
}

// plainHTTPOriginRefusal mirrors, over plain HTTP, what fiber's middleware
// does behind TLS once the Origin header is absent or "null": the Referer must
// then be the instance's own origin. A foreign Origin never reaches here (the
// middleware refuses it in every posture). A request carrying neither header
// stays with the token check, the only layer it has ever had over HTTP.
func plainHTTPOriginRefusal(c fiber.Ctx) error {
	if c.Scheme() == "https" {
		return nil
	}
	origin := strings.TrimSpace(c.Get(fiber.HeaderOrigin))
	if origin != "" && !strings.EqualFold(origin, "null") {
		return nil
	}
	referers := c.Request().Header.PeekAll(fiber.HeaderReferer)
	switch {
	case len(referers) > 1:
		return csrf.ErrRefererInvalid
	case len(referers) == 0 || strings.TrimSpace(string(referers[0])) == "":
		if origin == "" {
			return nil
		}
		return csrf.ErrRefererNotFound
	}
	return refererOriginRefusal(c, string(referers[0]))
}

// refererOriginRefusal refuses a Referer that does not name the origin this
// request was sent to.
func refererOriginRefusal(c fiber.Ctx, referer string) error {
	parsed, err := url.Parse(strings.TrimSpace(referer))
	if err != nil {
		return csrf.ErrRefererInvalid
	}
	if !strings.EqualFold(parsed.Scheme, c.Scheme()) || !sameHTTPHost(parsed.Host, c.Host(), c.Scheme()) {
		return csrf.ErrRefererNoMatch
	}
	return nil
}

// sameHTTPHost compares two authorities case-insensitively with the scheme's
// default port folded away, as fiber's own comparison does.
func sameHTTPHost(a, b, scheme string) bool {
	suffix := ":80"
	if strings.EqualFold(scheme, "https") {
		suffix = ":443"
	}
	return strings.EqualFold(strings.TrimSuffix(a, suffix), strings.TrimSuffix(b, suffix))
}

// csrfTokenBytes is the entropy of the raw token the CSRF cookie carries. The
// mask below relies on this exact width, so the middleware's KeyGenerator is
// pinned to NewCSRFToken rather than left to the framework's default.
const csrfTokenBytes = 32

var csrfTokenEncoding = base64.RawURLEncoding.Strict()

// maskedCSRFTokenLength is the encoded length of pad ‖ (token XOR pad).
var maskedCSRFTokenLength = csrfTokenEncoding.EncodedLen(2 * csrfTokenBytes)

// NewCSRFToken mints the raw token the CSRF middleware stores in its cookie.
func NewCSRFToken() string {
	raw := make([]byte, csrfTokenBytes)
	_, _ = rand.Read(raw) // crypto/rand.Read never returns an error; it aborts the program instead
	return csrfTokenEncoding.EncodeToString(raw)
}

// maskCSRFToken returns the token as pad ‖ (token XOR pad) under a fresh
// random pad, so a page served compressed never carries the same secret byte
// string twice (BREACH). A value that is not a raw token — "" when the
// middleware did not run — is returned unchanged.
func maskCSRFToken(token string) string {
	raw, err := csrfTokenEncoding.DecodeString(token)
	if err != nil || len(raw) != csrfTokenBytes {
		return token
	}
	masked := make([]byte, 2*csrfTokenBytes)
	pad := masked[:csrfTokenBytes]
	_, _ = rand.Read(pad)
	subtle.XORBytes(masked[csrfTokenBytes:], raw, pad)
	return csrfTokenEncoding.EncodeToString(masked)
}

// unmaskCSRFToken reverses maskCSRFToken for a value of exactly the masked
// shape and returns anything else unchanged: the raw cookie token passes
// through (it lives only in the HttpOnly cookie, so accepting it exposes
// nothing), and a malformed value reaches the middleware's double-submit
// compare as submitted, which refuses it. It never returns "" for a non-empty
// input.
func unmaskCSRFToken(value string) string {
	if len(value) != maskedCSRFTokenLength {
		return value
	}
	decoded, err := csrfTokenEncoding.DecodeString(value)
	if err != nil || len(decoded) != 2*csrfTokenBytes {
		return value
	}
	raw := make([]byte, csrfTokenBytes)
	subtle.XORBytes(raw, decoded[:csrfTokenBytes], decoded[csrfTokenBytes:])
	return csrfTokenEncoding.EncodeToString(raw)
}

// csrfRefusedErrorKey is the stable spec key of a request the CSRF middleware
// refused. It is its own key, not the shared `forbidden` one: a 403 also comes
// from the role and onboarding guards, and a client that must tell "the page's
// token is stale, fetch a fresh one and retry" from "this account may not do
// that" cannot do it from the status or from a key the two share.
const csrfRefusedErrorKey = "csrf_refused"

// ErrCSRFRefused is what the CSRF middleware's ErrorHandler returns. It is still
// a 403 *fiber.Error carrying the framework's own "Forbidden" text, so an error
// handler that does not know it answers exactly what it answered before; the
// application's own handlers recognise it with
// errors.Is and answer RespondCSRFRefused instead.
var ErrCSRFRefused = fiber.NewError(fiber.StatusForbidden)

// csrfRefusedErrorSpec is the 403 the CSRF check answers. Global like every
// pre-handler transport rejection: no form field is at fault, and the category
// stays `forbidden` so a client that branches on status plus category is
// unaffected by the key.
func csrfRefusedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, csrfRefusedErrorKey)
}

// RespondCSRFRefused renders that 403 through the same content-negotiated
// formatting as every other mapped error. Exported because the middleware that
// detects the condition is mounted in the composition root.
func (handler *Handler) RespondCSRFRefused(c fiber.Ctx) error {
	return handler.apiError(c, csrfRefusedErrorSpec())
}

// CSRFFailureReason maps the error returned by the CSRF middleware into a
// stable, log-safe reason key. Only the documented sentinel errors carry a
// meaningful classification; anything else is collapsed to "csrf rejected"
// so we never leak transport details into the audit log. Fiber v3 renamed the
// referer sentinels (ErrNoReferer/ErrBadReferer -> ErrRefererNotFound/
// ErrRefererInvalid/ErrRefererNoMatch) and added Origin-header sentinels;
// both header families collapse to "invalid referer" to preserve the existing
// log vocabulary.
func CSRFFailureReason(err error) string {
	switch {
	case errors.Is(err, csrf.ErrTokenInvalid):
		return "invalid token"
	case errors.Is(err, csrf.ErrTokenNotFound):
		return "missing token"
	case errors.Is(err, csrf.ErrRefererNotFound),
		errors.Is(err, csrf.ErrRefererInvalid),
		errors.Is(err, csrf.ErrRefererNoMatch),
		errors.Is(err, csrf.ErrOriginInvalid),
		errors.Is(err, csrf.ErrOriginNoMatch):
		return "invalid referer"
	default:
		return "csrf rejected"
	}
}
