package api

import (
	"bytes"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

const (
	// ImportJSONPath is the one route whose body may use the app's BodyLimit:
	// the authenticated JSON restore.
	ImportJSONPath = "/api/v1/imports/json"

	// MaxOrdinaryRequestBodyBytes caps every other request body, on the wire
	// and, for a compressed body, after decoding. The largest ordinary form is
	// a day entry (2000-rune notes, URL-encoded), well under this; sign-in,
	// sign-up and every other route reachable without a session fall here.
	MaxOrdinaryRequestBodyBytes = 256 << 10

	// maxDecodedContentCodings matches fiber's own bound on the codings Body
	// undoes; a longer list is refused by fiber before it decodes anything.
	maxDecodedContentCodings = 5
)

// RequestBodyLimitFor returns restoreLimit for a POST to ImportJSONPath that
// carries a session cookie, and MaxOrdinaryRequestBodyBytes for everything
// else. The cookie is only present, not verified — AuthRequired still decides —
// but a client with no session at all never gets the large cap. The path match
// follows the router's case-insensitive, trailing-slash-tolerant matching; a
// form it does not recognise gets the smaller cap, never the larger.
func RequestBodyLimitFor(method, requestURI []byte, hasSessionCookie bool, restoreLimit int) int {
	if !hasSessionCookie || string(method) != fiber.MethodPost {
		return MaxOrdinaryRequestBodyBytes
	}
	path, _, _ := bytes.Cut(requestURI, []byte("?"))
	path = bytes.TrimSuffix(path, []byte("/"))
	if bytes.EqualFold(path, []byte(ImportJSONPath)) {
		return restoreLimit
	}
	return MaxOrdinaryRequestBodyBytes
}

// decodedBodyLimit is the per-route cap for this request, the same choice the
// transport made for its wire body.
func (handler *Handler) decodedBodyLimit(c fiber.Ctx) int {
	header := &c.Request().Header
	hasSessionCookie := len(header.CookieBytes([]byte(AuthCookieWireName(handler.cookieSecure)))) != 0
	return RequestBodyLimitFor(header.Method(), header.RequestURI(), hasSessionCookie, c.App().Config().BodyLimit)
}

// decodedBodyExceeds undoes the request's content codings in the order fiber's
// Body does — last listed first — each bounded by limit, and reports whether
// any stage passed it. It stops at the first coding it does not know, where
// fiber stops too, so fiber never decodes a stage this check has not bounded.
func decodedBodyExceeds(request *fasthttp.Request, limit int) bool {
	codings := requestContentCodings(request)
	if len(codings) == 0 || len(codings) > maxDecodedContentCodings {
		return false
	}
	stage := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(stage)
	body := request.Body()
	for i := len(codings) - 1; i >= 0; i-- {
		stage.SetBodyRaw(body)
		var err error
		switch codings[i] {
		case "gzip", "x-gzip":
			body, err = stage.BodyGunzipWithLimit(limit)
		case "br", "brotli":
			body, err = stage.BodyUnbrotliWithLimit(limit)
		case "deflate":
			body, err = stage.BodyInflateWithLimit(limit)
		case "zstd":
			body, err = stage.BodyUnzstdWithLimit(limit)
		case "identity":
			continue
		default:
			return false
		}
		if err != nil {
			return errors.Is(err, fasthttp.ErrBodyTooLarge)
		}
	}
	return false
}

// requestContentCodings lists the Content-Encoding members of every field line,
// lowercased, with empty list elements dropped (RFC 9110 §5.6.1).
func requestContentCodings(request *fasthttp.Request) []string {
	var codings []string
	for _, line := range request.Header.PeekAll(fiber.HeaderContentEncoding) {
		for member := range bytes.SplitSeq(line, []byte(",")) {
			member = bytes.TrimSpace(member)
			if len(member) != 0 {
				codings = append(codings, string(bytes.ToLower(member)))
			}
		}
	}
	return codings
}
