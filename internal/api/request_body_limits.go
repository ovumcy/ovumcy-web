package api

import (
	"bytes"
	"errors"
	"strings"
	"time"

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

// RequestBodyLimitFor returns restoreLimit for a POST to ImportJSONPath whose
// session cookie verifies, and MaxOrdinaryRequestBodyBytes for everything else.
// The choice is made from the request head alone, before any body byte is read
// and before storage is reachable, so the cookie is verified as far as that
// allows (sealed envelope, signature, expiry, lifetime policy, session epoch):
// a forged, expired or foreign cookie gets the ordinary cap. A token its
// account has since revoked still passes here; AuthRequired refuses it on the
// route. The path match follows the router's case-insensitive,
// trailing-slash-tolerant matching; a form it does not recognise gets the
// smaller cap, never the larger. A restore that needs a slot (restoreNeedsSlot)
// takes one here and gets the ordinary cap when none is free;
// ReleaseRestoreUpload gives it back. Call it once per request, from the
// server's HeaderReceived hook; later stages ask decodedBodyLimit.
func (handler *Handler) RequestBodyLimitFor(header *fasthttp.RequestHeader, restoreLimit int) int {
	userID, isRestore := handler.restoreRequestOwner(header)
	if !isRestore {
		return MaxOrdinaryRequestBodyBytes
	}
	// A length past the cap is refused unread, so it needs no slot.
	if header.ContentLength() <= restoreLimit && restoreNeedsSlot(header) && !handler.restoreUploads.take(header, userID, time.Now()) {
		return MaxOrdinaryRequestBodyBytes
	}
	return restoreLimit
}

// restoreRequestOwner returns the account a restore's session cookie names, and
// false for any other request or a cookie that does not verify.
func (handler *Handler) restoreRequestOwner(header *fasthttp.RequestHeader) (uint, bool) {
	if !isRestoreRequest(header) {
		return 0, false
	}
	return handler.requestHeadSessionOwner(header)
}

func isRestoreRequest(header *fasthttp.RequestHeader) bool {
	if string(header.Method()) != fiber.MethodPost {
		return false
	}
	path, _, _ := bytes.Cut(header.RequestURI(), []byte("?"))
	return bytes.EqualFold(bytes.TrimSuffix(path, []byte("/")), []byte(ImportJSONPath))
}

// requestHeadSessionOwner runs the storage-free half of authenticateRequest
// on the session cookie the head carries, read under its wire name only.
func (handler *Handler) requestHeadSessionOwner(header *fasthttp.RequestHeader) (uint, bool) {
	if handler.authService == nil {
		return 0, false
	}
	rawToken := strings.TrimSpace(string(header.Cookie(handler.cookieName(authCookieSpec))))
	if !strings.HasPrefix(rawToken, secureCookieVersion+".") {
		return 0, false
	}
	tokenValue, err := handler.decodeSealedAuthCookieToken(rawToken)
	if err != nil {
		return 0, false
	}
	return handler.authService.AuthSessionTokenOwnerWithoutStorage(handler.secretKey, tokenValue, time.Now())
}

// decodedBodyLimit is the cap on a compressed body once decoded, the same choice
// the transport made for its wire body: a compressed restore was given a slot
// there or gets the ordinary cap.
func (handler *Handler) decodedBodyLimit(c fiber.Ctx) int {
	if handler.restoreUploads.holds(&c.Request().Header) {
		return c.App().Config().BodyLimit
	}
	return MaxOrdinaryRequestBodyBytes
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
	return headerContentCodings(&request.Header)
}

func headerContentCodings(header *fasthttp.RequestHeader) []string {
	var codings []string
	for _, line := range header.PeekAll(fiber.HeaderContentEncoding) {
		for member := range bytes.SplitSeq(line, []byte(",")) {
			member = bytes.TrimSpace(member)
			if len(member) != 0 {
				codings = append(codings, string(bytes.ToLower(member)))
			}
		}
	}
	return codings
}
