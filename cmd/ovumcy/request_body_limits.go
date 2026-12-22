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
// after the middleware chain when it was served, before the refusal is written
// when its body never arrived. Mount it ahead of every other middleware.
func releaseRestoreUploads(app *fiber.App, handler *api.Handler) {
	app.Use(func(c fiber.Ctx) error {
		defer handler.ReleaseRestoreUpload(c.Request())
		return c.Next()
	})
	// fiber answers a refused request on a copy of it, so only this hook sees
	// the head the slot was taken under.
	server := app.Server()
	respond := server.ErrorHandler
	server.ErrorHandler = func(ctx *fasthttp.RequestCtx, err error) {
		handler.ReleaseRestoreUpload(&ctx.Request)
		respond(ctx, err)
	}
}
