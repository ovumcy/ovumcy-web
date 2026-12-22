package main

import (
	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/valyala/fasthttp"
)

const (
	// importJSONPath is the one route whose body needs maxRequestBodyBytes: the
	// authenticated JSON restore. Pinned to the route table by
	// TestImportJSONPathNamesARegisteredRoute.
	importJSONPath = api.ImportJSONPath

	maxOrdinaryRequestBodyBytes = api.MaxOrdinaryRequestBodyBytes
)

// installPerRouteBodyLimits chooses the body cap from the request head, before
// fasthttp reads (and allocates for) the body: routing runs only after the
// whole body is in memory, so a cap a middleware applied would come too late.
// fiber wraps this callback with its own framing check at serve time. The
// decoded size of a compressed body is held to the same per-route cap by
// api's body-limit guard, which makes the same choice (Handler.RequestBodyLimitFor).
func installPerRouteBodyLimits(app *fiber.App, handler *api.Handler) {
	app.Server().HeaderReceived = func(header *fasthttp.RequestHeader) fasthttp.RequestConfig {
		return fasthttp.RequestConfig{MaxRequestBodySize: handler.RequestBodyLimitFor(header, maxRequestBodyBytes)}
	}
}

// releaseRestoreUploads gives a restore's slot back once its request is over:
// after it was served, or before the refusal is written when its body never
// arrived. It wraps the server's own two hooks, not the middleware chain: fiber
// answers some requests before any middleware runs, and a refused one on a copy
// that does not carry the head the slot was taken under.
func releaseRestoreUploads(app *fiber.App, handler *api.Handler) {
	// A connection that ends between two chunks reaches neither hook. This keeps
	// fasthttp from handing its large body buffer to the next connection.
	fasthttp.SetBodySizePoolLimit(maxOrdinaryRequestBodyBytes, -1)

	server := app.Server()
	serve := server.Handler
	server.Handler = func(ctx *fasthttp.RequestCtx) {
		defer handler.ReleaseRestoreUpload(&ctx.Request)
		serve(ctx)
	}
	respond := server.ErrorHandler
	server.ErrorHandler = func(ctx *fasthttp.RequestCtx, err error) {
		handler.ReleaseRestoreUpload(&ctx.Request)
		respond(ctx, err)
	}
}
