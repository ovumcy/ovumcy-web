package main

import (
	"bytes"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

const (
	// importJSONPath is the one route whose body needs maxRequestBodyBytes: the
	// authenticated JSON restore. Pinned to the route table by
	// TestImportJSONPathNamesARegisteredRoute.
	importJSONPath = "/api/v1/imports/json"

	// maxOrdinaryRequestBodyBytes caps every other request body. The largest
	// ordinary form is a day entry (2000-rune notes, URL-encoded), well under
	// this; sign-in, sign-up and every other route reachable without a session
	// fall here.
	maxOrdinaryRequestBodyBytes = 256 << 10
)

// installPerRouteBodyLimits chooses the body cap from the request head, before
// fasthttp reads (and allocates for) the body: routing runs only after the
// whole body is in memory, so a cap a middleware applied would come too late.
// fiber wraps this callback with its own framing check at serve time.
func installPerRouteBodyLimits(app *fiber.App) {
	app.Server().HeaderReceived = func(header *fasthttp.RequestHeader) fasthttp.RequestConfig {
		return fasthttp.RequestConfig{MaxRequestBodySize: requestBodyLimitFor(header.Method(), header.RequestURI())}
	}
}

// requestBodyLimitFor returns maxRequestBodyBytes for a POST to importJSONPath
// and maxOrdinaryRequestBodyBytes for everything else. The match follows the
// router's case-insensitive, trailing-slash-tolerant matching; a form it does
// not recognise gets the smaller cap, never the larger.
func requestBodyLimitFor(method, requestURI []byte) int {
	if string(method) != fiber.MethodPost {
		return maxOrdinaryRequestBodyBytes
	}
	path, _, _ := bytes.Cut(requestURI, []byte("?"))
	path = bytes.TrimSuffix(path, []byte("/"))
	if bytes.EqualFold(path, []byte(importJSONPath)) {
		return maxRequestBodyBytes
	}
	return maxOrdinaryRequestBodyBytes
}
