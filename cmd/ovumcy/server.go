package main

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/compress"
	"github.com/gofiber/fiber/v3/middleware/csrf"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/static"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/logstamp"
	"github.com/ovumcy/ovumcy-web/internal/security"
	staticassets "github.com/ovumcy/ovumcy-web/web"
	"github.com/valyala/fasthttp"
)

const (
	headerXContentTypeOptions     = "X-Content-Type-Options"
	headerReferrerPolicy          = "Referrer-Policy"
	headerPermissionsPolicy       = "Permissions-Policy"
	headerCrossOriginOpenerPolicy = "Cross-Origin-Opener-Policy"
	headerXFrameOptions           = "X-Frame-Options"
	headerContentSecurityPolicy   = "Content-Security-Policy"
	headerStrictTransportSecurity = "Strict-Transport-Security"

	xContentTypeOptionsNoSniff = "nosniff"
	// Not "no-referrer": under it a browser sends a same-origin form POST with
	// "Origin: null" and no Referer, and the CSRF middleware refuses every form
	// on an HTTPS request, where it falls back to requiring the Referer.
	referrerPolicySameOrigin       = "same-origin"
	permissionsPolicyDefault       = "geolocation=(), camera=(), microphone=(), accelerometer=(), gyroscope=(), magnetometer=(), payment=(), usb=(), serial=(), hid=(), bluetooth=(), midi=(), display-capture=(), screen-wake-lock=(), idle-detection=(), xr-spatial-tracking=(), publickey-credentials-get=(), encrypted-media=(), autoplay=(), picture-in-picture=(), fullscreen=()"
	crossOriginOpenerPolicyDefault = "same-origin"
	xFrameOptionsDeny              = "DENY"
	contentSecurityPolicyDefault   = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; worker-src 'none'; require-trusted-types-for 'script'; trusted-types ovumcy-htmx ovumcy"
	strictTransportSecurityDefault = "max-age=31536000; includeSubDomains"

	// The resource-side companion of COOP: no other origin may load a response
	// as a subresource. No Cross-Origin-Embedder-Policy beside it — the app
	// embeds nothing cross-origin, so COEP would isolate nothing it needs.
	headerCrossOriginResourcePolicy  = "Cross-Origin-Resource-Policy"
	crossOriginResourcePolicyDefault = "same-origin"

	// maxRequestBodyBytes caps the raw HTTP request body of the JSON restore
	// (installPerRouteBodyLimits holds every other route to
	// maxOrdinaryRequestBodyBytes) and the decoded size of any compressed
	// body. It is sized for services.MaxImportEntries (20000) day records
	// written without indentation, ~8-12 MiB. The app's own export is indented,
	// roughly 1 KB per day, so a file near that count passes 16 MiB first
	// (docs/export.md, Size limits). Exceeding it yields a mapped 413
	// (newOvumcyErrorHandler → handler.RespondTransportError, stable key
	// "request_too_large") rather than a bare fasthttp error.
	maxRequestBodyBytes = 16 << 20

	// requestHeadersMaxBytesDefault is the server read buffer when
	// REQUEST_HEADERS_MAX_BYTES is unset. The buffer bounds a request's
	// whole head — start line plus every header, cookies included. A head that
	// does not fit is refused with a mapped 431 (newOvumcyErrorHandler →
	// handler.RespondRequestHeadersTooLarge, stable key
	// "request_headers_too_large") before any middleware runs. It is pinned
	// here rather than left to the framework default, which a Fiber release
	// may change (3.6 doubled it to 8 KB): the limit is a documented operator
	// fact (docs/self-hosted.md), not an implementation detail. 16 KB leaves
	// room for the identity headers a forward-auth proxy adds to every request.
	requestHeadersMaxBytesDefault = 16 << 10

	// The bounds of REQUEST_HEADERS_MAX_BYTES. The floor is the fixed limit of
	// v3.0.1 and earlier, which every real sign-in flow fits; the ceiling exists because fasthttp holds one
	// buffer of this size per open connection, idle keep-alive ones included.
	requestHeadersMaxBytesMin = 4 << 10
	requestHeadersMaxBytesMax = 64 << 10

	// maxOpenConnectionsDefault is the connection cap when MAX_OPEN_CONNECTIONS
	// is unset. fasthttp allocates a request's whole declared body once its head
	// is in, ahead of every limiter, so a stalled upload costs its connection up
	// to maxOrdinaryRequestBodyBytes for a few hundred bytes sent. 1000 of those
	// fit the 512 MiB the example stacks give the app; the framework's own
	// default is 262144.
	maxOpenConnectionsDefault = 1000
	maxOpenConnectionsMin     = 100
	maxOpenConnectionsMax     = 100000

	// staticAssetMaxAgeSeconds is the Cache-Control max-age (1 hour) on
	// /static responses. Assets are cache-busted by a ?v=<build revision>
	// query on their <link>/<script> URLs (see base.html), so a stale bundle
	// self-heals on the next release; the short TTL bounds how long an
	// unversioned direct fetch can serve stale bytes while still avoiding
	// constant revalidation.
	staticAssetMaxAgeSeconds = 3600

	// staticAssetImmutableCacheControl replaces that max-age for a request
	// carrying the running build's own clean ?v= token (newStaticAssetHandler).
	staticAssetImmutableCacheControl = "public, max-age=31536000, immutable"
)

// codecov:ignore:start -- main() composition-root wiring: this function only
// assembles the real Fiber app (middleware registration order, static-asset
// mount, ROUTE REGISTRATION via api.RegisterRoutes, the catch-all NotFound)
// for the actual binary. Every collaborator it calls is independently unit-
// tested (fiberConfig, configureFiberMiddleware, newStaticAssetHandler) or
// exercised through the internal/api test helper that builds its own app and
// calls api.RegisterRoutes directly (registerPageRoutes/registerV1APIRoutes
// live in internal/api/routes.go, not here) — but newFiberApp itself, as the
// exact sequence a new endpoint's route/middleware wiring lands in, is only
// ever invoked by main() and is exercised by image-smoke/e2e. Any FUTURE route
// registration or dependency-construction line added inside this function stays
// covered by this region — do not add a new per-line codecov:ignore for it.
// If new code here starts making a decision (not just wiring an
// already-tested collaborator), pull it into its own tested function instead.
func newFiberApp(config runtimeConfig, handler *api.Handler) *fiber.App {
	app := fiber.New(fiberConfigForRuntime(config, handler))
	stampPreRoutingResponses(app, config.HSTSEnabled)
	installPerRouteBodyLimits(app, handler)
	releaseRestoreUploads(app, handler)
	logRefusedConnections(app, refusedConnectionsLogInterval)
	configureFiberMiddleware(app, config, handler)
	registerStaticContentTypes()
	app.Use("/static", restampSecurityHeadersAfter(newStaticAssetHandler(handler.AssetVersion()), config.HSTSEnabled))
	api.RegisterRoutes(app, handler)
	app.Use(handler.NotFound)
	return app
}

// codecov:ignore:end

func registerStaticContentTypes() {
	if err := mime.AddExtensionType(".webmanifest", "application/manifest+json"); err != nil {
		log.Printf("register .webmanifest MIME type: %s", api.SafeLogError(err)) // codecov:ignore -- defensive: a valid extension/type pair never errors.
	}
}

// newStaticAssetHandler serves the browser static assets embedded into the
// binary (staticassets.Files) via fiber's static middleware, so the runtime
// needs no on-disk web/static directory. A served asset carries the same public
// Cache-Control max-age (staticAssetMaxAgeSeconds) the handler emitted under
// Fiber v2; assets are cache-busted by the ?v=<build revision> query on their
// URLs (see base.html). The root argument is empty because the assets are
// supplied as an io/fs.FS via Config.FS (Fiber v3 requires an empty root for
// fs.FS-backed serving); on a miss the middleware resets to a clean response
// and calls c.Next(), so unknown /static paths fall through to the app's
// NotFound handler exactly as before.
//
// A request whose ?v= equals assetVersion, when that token names one clean
// build, is answered immutable for a year instead. Matching the running
// build's own token, not any token a client chose, is what keeps a shared cache
// from storing today's bytes under a future release's URL.
func newStaticAssetHandler(assetVersion string) fiber.Handler {
	assets := embeddedStaticAssets()
	immutable := isSingleBuildAssetVersion(assetVersion)
	cacheControl := "public, max-age=" + strconv.Itoa(staticAssetMaxAgeSeconds)
	serve := static.New("", static.Config{
		FS: assets,
		// Cache-Control is set here, not via Config.MaxAge: since v3.8.0 MaxAge
		// emits a bare "max-age=N", dropping the "public" a shared cache needs.
		ModifyResponse: func(c fiber.Ctx) error {
			status := c.Response().StatusCode()
			served := (status >= fiber.StatusOK && status < fiber.StatusMultipleChoices) || status == fiber.StatusNotModified
			switch {
			case !served:
			case immutable && c.Query("v") == assetVersion:
				c.Set(fiber.HeaderCacheControl, staticAssetImmutableCacheControl)
			default:
				c.Set(fiber.HeaderCacheControl, cacheControl)
			}
			if served && string(c.Response().Header.ContentType()) == "image/svg+xml" {
				c.Set(fiber.HeaderContentType, "image/svg+xml; charset=utf-8")
			}
			return nil
		},
	})
	return func(c fiber.Ctx) error {
		// A file is served under its own name only: "/static/js/app.js/" falls
		// through to NotFound instead of answering as the file.
		if strings.HasSuffix(c.Path(), "/") {
			return c.Next()
		}
		return serve(c)
	}
}

// embeddedStaticAssets is the /static tree newStaticAssetHandler serves.
var embeddedStaticAssets = sync.OnceValue(func() fs.FS {
	assets, err := fs.Sub(staticassets.Files, "static")
	if err != nil {
		log.Fatalf("static assets init failed: %s", logsafe.BootError(err)) // codecov:ignore -- unreachable: the embedded static/ subtree always exists at build time.
	}
	return assets
})

// isCookielessPublicRead reports whether a request is a GET or HEAD for an
// embedded /static file or a health probe. Those answers are publicly
// cacheable or polled by machines and render no form, so the CSRF middleware
// must not mint a cookie on them: a shared cache would replay one visitor's
// Set-Cookie to the next. A /static path naming no file stays outside, so the
// NotFound page it falls through to still carries a token.
//
// Unlike api.IsCalendarFeedRequest this is not a no-cookie contract over every
// spelling the router accepts: it matches the canonical spellings the app
// links and probes use, and a case or trailing-slash variant keeps the cookie,
// which is the safe side of a mismatch.
func isCookielessPublicRead(method, path string) bool {
	if method != fiber.MethodGet && method != fiber.MethodHead {
		return false
	}
	switch path {
	case "/healthz", "/readyz":
		return true
	}
	name, ok := strings.CutPrefix(path, "/static/")
	if !ok || !fs.ValidPath(name) {
		return false
	}
	info, err := fs.Stat(embeddedStaticAssets(), name)
	return err == nil && info.Mode().IsRegular()
}

// retirePrePrefixCookiesExceptPublicReads is the legacy-cookie retirement minus
// the public static files and probes isCookielessPublicRead names. It matches
// the raw path bytes on purpose: any spelling variant keeps the expiry, which
// is the safe side of a mismatch.
func retirePrePrefixCookiesExceptPublicReads(handler *api.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		if isCookielessPublicRead(c.Method(), c.Path()) {
			return c.Next()
		}
		return handler.RetirePrePrefixCookies(c)
	}
}

// isSingleBuildAssetVersion reports whether token can only ever name one set
// of asset bytes: a commit revision, the published image's stamp or a clean
// VCS build's, at least assetVersionShortRevisionLength lowercase hex
// characters. Everything else keeps the hour, because it recurs across builds
// that embed different assets: "dev" (the api layer's fallback),
// "dev-<start time>" (no VCS stamp), "<rev>-dirty" (uncommitted changes), and a
// hand-set BUILD_REVISION such as "local" or a version tag reused across
// rebuilds.
func isSingleBuildAssetVersion(token string) bool {
	if len(token) < assetVersionShortRevisionLength {
		return false
	}
	for _, r := range token {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func fiberConfig(proxy proxySettings, handler *api.Handler) fiber.Config {
	return fiberConfigWithHSTS(proxy, handler, false)
}

// fiberConfigForRuntime is the configuration the server runs with. A
// runtimeConfig built without loadRuntimeConfig carries neither a header limit
// nor a connection cap and keeps the documented defaults, never the framework's.
func fiberConfigForRuntime(config runtimeConfig, handler *api.Handler) fiber.Config {
	appConfig := fiberConfigWithHSTS(config.Proxy, handler, config.HSTSEnabled)
	if config.RequestHeadersMaxBytes > 0 {
		appConfig.ReadBufferSize = config.RequestHeadersMaxBytes
	}
	if config.MaxOpenConnections > 0 {
		appConfig.Concurrency = config.MaxOpenConnections
	}
	return appConfig
}

// fiberConfigWithHSTS is fiberConfig for a runtime that has HSTS enabled, so
// the error handler stamps the header on responses written before routing.
func fiberConfigWithHSTS(proxy proxySettings, handler *api.Handler, hstsEnabled bool) fiber.Config {
	appConfig := fiber.Config{
		AppName:        "Ovumcy",
		ErrorHandler:   newOvumcyErrorHandler(handler, hstsEnabled),
		BodyLimit:      maxRequestBodyBytes,
		ReadBufferSize: requestHeadersMaxBytesDefault,
		Concurrency:    maxOpenConnectionsDefault,
		ReadTimeout:    30 * time.Second,
		// Socket deadlines, not work budgets. fasthttp arms the write deadline
		// only after the handler has returned, so WriteTimeout caps writing a
		// finished response and never how long the handler took to build it.
		// What bounds a request inside the app is api.RequestBudget, an
		// independent constant sized by the widest legitimate request; the two
		// share a value today and change for unrelated reasons. Pinned by
		// TestWriteTimeoutBoundsTheResponseWriteNotTheHandler.
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}
	if !proxy.Enabled {
		return appConfig
	}
	// Fiber v3 collapses v2's EnableTrustedProxyCheck+TrustedProxies into
	// TrustProxy (the on/off switch) plus TrustProxyConfig.Proxies (the exact
	// IP/CIDR allowlist). EnableIPValidation keeps the same name and meaning.
	// Proxies must list only literal IPs/CIDRs (no Loopback/Private/LinkLocal
	// convenience flags) so fiber's trusted set stays byte-for-byte identical to
	// the boundary trustedProxyMatcher parses for the rate-limit key generator.
	appConfig.ProxyHeader = proxy.Header
	appConfig.TrustProxy = true
	appConfig.EnableIPValidation = true
	appConfig.TrustProxyConfig = fiber.TrustProxyConfig{Proxies: proxy.TrustedProxies}
	return appConfig
}

// newOvumcyErrorHandler builds the top-level Fiber error handler, closed over
// the composition root's single *api.Handler. It answers EVERY error in the
// app's own format: an explicit *fiber.Error keeps its status and is rendered
// through the shared mapped-error negotiation (handler.RespondTransportError →
// JSON envelope for API clients, localized status fragment for HTMX and for a
// plain HTML navigation submitting POST /lang), while anything else — a raw
// error, a recovered panic — becomes a generic 500 rendered the same way.
// Handlers and middleware therefore return the *fiber.Error rather than
// answering it themselves, so the request log's safe_error still records why
// the request was refused.
//
// This runs on requests fiber never routed at all — a request head or body
// that overflowed before any middleware ran — so it cannot assume
// LanguageMiddleware has resolved the request's locale catalogue.
// handler.RespondTransportError and handler.RespondRequestHeadersTooLarge
// resolve it themselves before rendering either markup arm, so the localized
// fragment still carries real copy rather than the raw machine key.
//
// Only the status crosses the boundary. Neither the *fiber.Error's message nor
// the raw error's text reaches the body: framework messages are bare English
// that no client can branch on, and raw errors can carry internal detail such as
// table names, file paths, or driver messages. The client receives the app's
// stable key instead.
//
// The envelope is app-wide by contract, not a courtesy extended to whichever
// rejections happened to be noticed — a mixed format costs every client a second
// parse path, and the pre-routing rejections that used to be the only mapped
// ones (413, 431) are simply the two the framework raises most visibly. See
// docs/SECURITY_INVARIANTS.md for the surrounding transport invariants.
//
// The same pre-routing path means securityHeadersMiddleware never ran, yet a
// body-limit 413 on a plain form route renders the full refusal page — scripts,
// forms, the CSRF meta tag — so the handler stamps the security headers itself.
// HSTS follows the instance's own switch, handed in as hstsEnabled: a refusal
// the router never saw (an oversized body, an unparsable head) is still an
// answer from this origin, and a browser must see the same transport policy on
// it as on a routed one.
func newOvumcyErrorHandler(handler *api.Handler, hstsEnabled bool) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		setSecurityHeaders(c, hstsEnabled)
		// A head fasthttp could not parse (431, 400, 408) arrives here reset, and
		// fiber has first run the app-wide middleware on it as an empty "GET /":
		// the CSRF middleware has minted a cookie for a request that never
		// existed, and would overwrite the browser's own. The reset head carries
		// no header at all, which a parsed HTTP/1.1 request (Host is mandatory)
		// never does. Not keyed on status: a body-limit 413 arrives with its head
		// parsed, and its page renders the token that cookie carries.
		if c.Request().Header.Len() == 0 {
			c.Response().Header.DelAllCookies()
		}
		// The CSRF check's refusal is a 403 like the role guards', but it answers
		// under a key of its own so a client can tell a stale token from a
		// forbidden account.
		if errors.Is(err, api.ErrCSRFRefused) {
			return handler.RespondCSRFRefused(c)
		}
		var fiberErr *fiber.Error
		if !errors.As(err, &fiberErr) {
			return handler.RespondTransportError(c, fiber.StatusInternalServerError)
		}
		// A request head that overflows the read buffer answers through the same
		// mapped spec as everything else — RespondRequestHeadersTooLarge resolves the
		// identical 431 entry — plus an explicit log line, the only record of it:
		// the head never parsed, so the request logger skips it (see
		// newRequestLogger). Nothing about the request is logged; there is nothing
		// parsed to log.
		if fiberErr.Code == fiber.StatusRequestHeaderFieldsTooLarge {
			log.Printf("request rejected: 431 request header fields too large — the request head did not fit the server read buffer")
			return handler.RespondRequestHeadersTooLarge(c)
		}
		// Any other head that did not parse (400, 408) gets its own line too: the
		// request logger skips a reset head, whose entry would read "GET /".
		if c.Request().Header.Len() == 0 {
			log.Printf("request rejected: %d — the request head did not parse", fiberErr.Code)
		} else if refused, _ := c.Locals(refusedBeforeRoutingKey).(bool); refused {
			// The answer below still picks the status: a body past its limit can
			// be a 413 or a 429.
			defer func() {
				log.Printf("request rejected before routing: %d method=%s path=%s",
					c.Response().StatusCode(), c.Method(), api.SafeRequestLogPath(c))
			}()
		}
		if fiberErr.Code == fiber.StatusRequestEntityTooLarge {
			// The slot is already given back here, so with no declared length
			// nothing tells a restore past 16 MiB from one that found no slot.
			// Both get the 413 that docs/export.md promises.
			if c.Request().Header.ContentLength() == -1 {
				return handler.RespondRequestEntityTooLarge(c)
			}
			return handler.RespondRequestBodyOverLimit(c)
		}
		return handler.RespondTransportError(c, fiberErr.Code)
	}
}

func configureFiberMiddleware(app *fiber.App, config runtimeConfig, handler *api.Handler) {
	// keyGen resolves the real client IP for every limiter so a spoofed
	// X-Forwarded-For prefix cannot mint fresh per-IP buckets. See
	// rateLimitKeyGenerator for the trust-boundary derivation.
	keyGen := rateLimitKeyGenerator(config.Proxy)
	app.Use(securityHeadersMiddleware(config.HSTSEnabled))
	app.Use(recover.New())
	// The per-client auth-attempt buckets behind the handlers key on the same
	// value, so a spoofed prefix cannot spend a victim address's budget either.
	app.Use(api.ClientKeyMiddleware(keyGen))
	app.Use(newRequestLogger(nil))
	// A panic that unwound past the logger would leave no request line. The
	// recover above it stays for a panic in the logger itself.
	app.Use(recover.New())
	app.Use(compress.New())
	// Ahead of every limiter and CSRF, behind only app-wide Use middleware: both
	// must key on the verb a form's _method makes the router run. See
	// api.MethodOverride for why nothing route-specific may precede it.
	app.Use(api.MethodOverride(handler))
	// The per-IP logout row refuses BEFORE the handler, so every request it
	// counts could keep a session alive. It counts only answers below 400: a
	// neighbour behind the same address (NAT) spending it with unauthenticated
	// or token-less DELETEs would otherwise hold every other owner's API
	// sign-out refused until the window ends. Successful logouts still spend
	// it, and each account's own budget behind it bounds them per owner.
	app.Use(limiter.New(limiter.Config{
		Next:               rateLimitOnlyFor(fiber.MethodDelete, "/api/v1/sessions/current"),
		Max:                config.RateLimits.LogoutMax,
		Expiration:         config.RateLimits.LogoutWindow,
		SkipFailedRequests: true,
		KeyGenerator:       keyGen,
		LimitReached: newAuthRateLimitHandler(handler, authRateLimitConfig{
			ErrorCode: "too_many_logout_attempts",
		}),
	}))
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodPost, "/api/v1/sessions"),
		Max:          config.RateLimits.LoginMax,
		Expiration:   config.RateLimits.LoginWindow,
		KeyGenerator: keyGen,
		LimitReached: newAuthRateLimitHandler(handler, authRateLimitConfig{
			ErrorCode: "too_many_login_attempts",
		}),
	}))
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodPost, "/api/v1/users"),
		Max:          config.RateLimits.RegisterMax,
		Expiration:   config.RateLimits.RegisterWindow,
		KeyGenerator: keyGen,
		LimitReached: newAuthRateLimitHandler(handler, authRateLimitConfig{
			ErrorCode: "too_many_register_attempts",
		}),
	}))
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodPost, "/api/v1/password-resets"),
		Max:          config.RateLimits.ForgotPasswordMax,
		Expiration:   config.RateLimits.ForgotPasswordWindow,
		KeyGenerator: keyGen,
		LimitReached: newAuthRateLimitHandler(handler, authRateLimitConfig{
			ErrorCode: "too_many_forgot_password_attempts",
		}),
	}))
	// WEB-70: the 2FA login challenge and the password-reset redeem each verify
	// a credential and used to draw on the /api catch-all alone (300/min) —
	// wide enough for a TOTP challenge hammered across many accounts behind one
	// address, or a redeem probing reset tokens with no service-level attempt
	// budget behind it at all (bcrypt on the new password runs only after
	// ResolveUserByResetToken accepts the token; the challenge pays bcrypt only
	// for a recovery code before an SSO-reached forced reset, after its
	// per-account budget booked the attempt).
	// The ceiling bounds that guessing directly. Same credential ceiling and
	// per-minute rate as login/register/forgot-password above, and registered
	// before the /api catch-all below for the same reason those three are:
	// mounted after it, the wider catch-all budget would refuse first on every
	// request past its own count and this row would never be the one answering.
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodPost, "/api/v1/sessions/2fa-challenge"),
		Max:          config.RateLimits.TOTPChallengeMax,
		Expiration:   config.RateLimits.TOTPChallengeWindow,
		KeyGenerator: keyGen,
		LimitReached: newAuthRateLimitHandler(handler, authRateLimitConfig{
			ErrorCode: "too_many_totp_challenge_attempts",
		}),
	}))
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodPost, "/api/v1/password-resets/redeem"),
		Max:          config.RateLimits.PasswordResetRedeemMax,
		Expiration:   config.RateLimits.PasswordResetRedeemWindow,
		KeyGenerator: keyGen,
		LimitReached: newAuthRateLimitHandler(handler, authRateLimitConfig{
			ErrorCode: "too_many_password_reset_redeem_attempts",
		}),
	}))
	// Another page can make the owner's browser send SSO requests, and they come
	// from the owner's address. What the owner did not click for on the app's own
	// page starts nothing, so it is refused before it is counted. A sign-out on
	// its way to the provider is not a sign-in attempt and is not counted.
	app.Use(api.SSORoutePrefix, api.RefuseUnclickedSSORequests(handler))
	app.Use(api.SSORoutePrefix, limiter.New(limiter.Config{
		Next:         api.ContinuesSignOutAtProvider(handler),
		Max:          config.RateLimits.LoginMax,
		Expiration:   config.RateLimits.LoginWindow,
		KeyGenerator: keyGen,
		LimitReached: newAuthRateLimitHandler(handler, authRateLimitConfig{
			ErrorCode: "too_many_sso_attempts",
		}),
	}))
	// POST /lang is the one unauthenticated route outside /api that reads a
	// request body, so the /api budget above does not reach it. CSRF keeps a
	// browser-origin attacker out, but it is not a volume control, and a body
	// reader on an unauthenticated path should not be the single surface in the
	// app with no cap at all. It costs a cookie write, so it takes the ordinary
	// API budget rather than a knob of its own.
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodPost, api.LanguageSwitchPath),
		Max:          config.RateLimits.APIMax,
		Expiration:   config.RateLimits.APIWindow,
		KeyGenerator: keyGen,
		LimitReached: newAPIRateLimitHandler(handler),
	}))
	app.Use("/api", limiter.New(limiter.Config{
		Max:          config.RateLimits.APIMax,
		Expiration:   config.RateLimits.APIWindow,
		KeyGenerator: keyGen,
		LimitReached: newAPIRateLimitHandler(handler),
	}))
	// The two probes sit outside /api and answer without a session; /readyz
	// runs a storage query per request. Each gets a per-client budget at the
	// API rate: a container or orchestrator probe polls every few seconds from
	// its own address, far inside it.
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodGet, "/healthz"),
		Max:          config.RateLimits.APIMax,
		Expiration:   config.RateLimits.APIWindow,
		KeyGenerator: keyGen,
		LimitReached: newAPIRateLimitHandler(handler),
	}))
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodGet, "/readyz"),
		Max:          config.RateLimits.APIMax,
		Expiration:   config.RateLimits.APIWindow,
		KeyGenerator: keyGen,
		LimitReached: newAPIRateLimitHandler(handler),
	}))
	// Per-IP limiter for the cookieless calendar-feed endpoint. It is not under
	// /api, so the /api limiter does not cover it; a public, tokened polling
	// surface must be independently capped so a leaked/guessed URL cannot be
	// hammered. Reuses the same spoof-proof key generator, but NOT the API
	// budget: this is the only cap on the surface, and since migration 032 moved
	// verification to a keyed MAC it bounds request count plus the residual
	// bcrypt of a pre-032 row. Keep it small — a calendar client polls once per
	// refresh interval, not hundreds of times a minute.
	//
	// app.Use is prefix-matched and method-agnostic, so mounting it on the bare
	// prefix alone would also spend this small budget on a bare "/calendar/feed",
	// a trailing slash, a nested path segment, or a POST — none of which reach
	// ServeCalendarFeed's verification at all, so none of them are what this
	// budget exists to bound. Next scopes it to api.IsCalendarFeedRequest, the
	// same predicate the CSRF and language skips below key on, so the three can
	// never disagree about which requests are "the feed".
	app.Use(api.CalendarFeedRateLimitPrefix, limiter.New(limiter.Config{
		Next:         func(c fiber.Ctx) bool { return !api.IsCalendarFeedRequest(c.Method(), c.Path()) },
		Max:          config.RateLimits.CalendarFeedMax,
		Expiration:   config.RateLimits.CalendarFeedWindow,
		KeyGenerator: keyGen,
		LimitReached: newCalendarFeedRateLimitHandler(handler),
	}))
	// WEB-14 SEC-H5: GET /calendar builds the month grid, sized independently of
	// the request by the clamp and iteration cap in internal/services
	// (CalendarMaximumNavigableMonth, maxProjectedCyclesInGrid) — but it is an
	// authenticated page outside /api, so the APIMax limiter above never
	// reaches it, and it had no cap of its own at all. Keyed the same as every
	// other authenticated-session limiter (keyGen). rateLimitOnlyFor keeps this
	// scoped to exactly GET (and its HEAD twin) /calendar, the same reasoning POST /lang's mount
	// above documents — /calendar/day/:date shares the prefix but not the
	// grid-building cost this budget exists to bound, and must not spend it.
	app.Use(limiter.New(limiter.Config{
		Next:         rateLimitOnlyFor(fiber.MethodGet, "/calendar"),
		Max:          config.RateLimits.CalendarMax,
		Expiration:   config.RateLimits.CalendarWindow,
		KeyGenerator: keyGen,
		LimitReached: newCalendarPageRateLimitHandler(handler),
	}))
	app.Use(handler.LanguageMiddleware)
	// Public static files and health probes set no cookie at all (a shared cache
	// would replay it), so the legacy-cookie expiries skip them too; the next
	// ordinary page the browser opens retires the cookies.
	app.Use(retirePrePrefixCookiesExceptPublicReads(handler))
	// The CSRF token extractor binds a form body, decoding a compressed one;
	// this holds that decode to the route's cap first.
	app.Use(handler.CompressedBodyCapGuard)
	app.Use(csrf.New(csrfMiddlewareConfig(config.CookieSecure, handler)))
}

const requestLoggerFormat = "${time} | ${status} | ${latency} | ${method} | ${request_path} | ${safe_error}\n"

// requestLoggerJSONFormat is the request log under LOG_FORMAT=json: one tag
// that writes the whole entry. It takes the built-in latency name because the
// logger measures a request's duration only for a format that names it; the
// tag's body is replaced in newRequestLogger.
const requestLoggerJSONFormat = "${latency}"

// writeJSONAccessEntry writes the fields of the text line, masked the same way.
func writeJSONAccessEntry(buffer logger.Buffer, c fiber.Ctx, data *logger.Data, _ string) (int, error) {
	return buffer.Write(logstamp.AccessLine(
		time.Now(),
		c.Response().StatusCode(),
		data.Stop.Sub(data.Start),
		c.Method(),
		api.SafeRequestLogPath(c),
		api.SafeLogError(data.ChainErr),
	))
}

// refusedBeforeRoutingKey marks, for newOvumcyErrorHandler, a request the
// request logger left out because the server refused it before routing.
const refusedBeforeRoutingKey = "refused_before_routing"

func newRequestLogger(output io.Writer) fiber.Handler {
	config := logger.Config{
		// A request the server refused while reading it (an unparsable head, a
		// body past its limit) runs through this chain with the refusal status
		// already seeded and no route to reach, so it would log as an ordinary
		// 404; newOvumcyErrorHandler logs it under its real status instead. Any
		// other request, header-less HTTP/1.0 included, enters at 200 and is
		// logged as usual.
		Next: func(c fiber.Ctx) bool {
			if c.Response().StatusCode() < fiber.StatusBadRequest {
				return false
			}
			c.Locals(refusedBeforeRoutingKey, true)
			return true
		},
		Format:     requestLoggerFormat,
		TimeFormat: time.RFC3339,
		TimeZone:   "UTC",
		CustomTags: map[string]logger.LogFunc{
			"request_path": func(buffer logger.Buffer, c fiber.Ctx, data *logger.Data, extraParam string) (int, error) {
				return buffer.WriteString(api.SafeRequestLogPath(c))
			},
			"safe_error": func(buffer logger.Buffer, c fiber.Ctx, data *logger.Data, extraParam string) (int, error) {
				return buffer.WriteString(api.SafeLogError(data.ChainErr))
			},
		},
	}
	if logstamp.JSON() {
		config.Format = requestLoggerJSONFormat
		config.CustomTags = map[string]logger.LogFunc{logger.TagLatency: writeJSONAccessEntry}
	}
	if output != nil {
		// Fiber v3 renamed logger.Config.Output to Stream (still an io.Writer).
		config.Stream = output
	}
	return logger.New(config)
}

func securityHeadersMiddleware(enableStrictTransportSecurity bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		setSecurityHeaders(c, enableStrictTransportSecurity)
		return c.Next()
	}
}

// restampSecurityHeadersAfter re-applies the security headers once next has
// answered. fasthttp's file server reports a miss, a directory without an
// index or a bad range through RequestCtx.Error, which resets the whole
// response, the headers securityHeadersMiddleware set included; the static
// middleware then falls through to the full-layout NotFound page, which would
// otherwise go out bare. An error answer is never stored: a 404 is
// heuristically cacheable, and that page renders for whoever is signed in.
func restampSecurityHeadersAfter(next fiber.Handler, enableStrictTransportSecurity bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		err := next(c)
		setSecurityHeaders(c, enableStrictTransportSecurity)
		if c.Response().StatusCode() >= fiber.StatusBadRequest {
			c.Set(fiber.HeaderCacheControl, "no-store")
		}
		return err
	}
}

func setSecurityHeaders(c fiber.Ctx, enableStrictTransportSecurity bool) {
	applySecurityHeaders(c.Set, c.Path(), enableStrictTransportSecurity)
}

// applySecurityHeaders is the one list of security headers, written through
// set so a fiber context and a raw fasthttp response share it.
func applySecurityHeaders(set func(name, value string), path string, enableStrictTransportSecurity bool) {
	set(headerXContentTypeOptions, xContentTypeOptionsNoSniff)
	set(headerReferrerPolicy, referrerPolicySameOrigin)
	set(headerPermissionsPolicy, permissionsPolicyDefault)
	set(headerCrossOriginOpenerPolicy, crossOriginOpenerPolicyDefault)
	set(headerCrossOriginResourcePolicy, crossOriginResourcePolicyDefault)
	set(headerXFrameOptions, xFrameOptionsDeny)
	set(headerContentSecurityPolicy, contentSecurityPolicyDefault)
	set(api.HeaderXRobotsTag, api.RobotsTagNoIndex)
	if enableStrictTransportSecurity {
		set(headerStrictTransportSecurity, strictTransportSecurityDefault)
	}
	// Segment-bounded: /staticfoo is not the static mount, and the NotFound page
	// it reaches renders for whoever is signed in.
	if path != "/static" && !strings.HasPrefix(path, "/static/") {
		set("Cache-Control", "no-store")
	}
}

// stampPreRoutingResponses makes the answers fiber writes before routing carry
// the security headers too. For a request method it does not know (501) and a
// request naming too many trailers (431) fiber replies with a bare status
// straight from its request handler, ahead of every middleware and without the
// configured error handler, so neither securityHeadersMiddleware nor
// newOvumcyErrorHandler ever sees them. A response that leaves the handler
// without a Content-Security-Policy is exactly such an answer — every routed one
// carries it — and is stamped here from the same header list.
func stampPreRoutingResponses(app *fiber.App, enableStrictTransportSecurity bool) {
	server := app.Server()
	inner := server.Handler
	server.Handler = func(ctx *fasthttp.RequestCtx) {
		inner(ctx)
		header := &ctx.Response.Header
		if len(header.Peek(headerContentSecurityPolicy)) != 0 {
			return
		}
		applySecurityHeaders(header.Set, string(ctx.Path()), enableStrictTransportSecurity)
		// A bare answer is never a cacheable static file, whatever path it names.
		header.Set("Cache-Control", "no-store")
		// No middleware ran, so the request logger wrote nothing either. The
		// method and path are left out: an unknown method is client-chosen bytes.
		log.Printf("request rejected before routing: %d", ctx.Response.StatusCode())
	}
}

func csrfMiddlewareConfig(cookieSecure bool, handler *api.Handler) csrf.Config {
	return csrf.Config{
		// Two unrelated skips share this predicate. The OIDC callback clause is
		// the sole exemption from CSRF VALIDATION: a mutating POST route the
		// middleware would otherwise reject for carrying no token, protected
		// instead by the sealed one-time state cookie (see
		// csrf_exemption_guard_test.go, which walks every mutating route and
		// expects exactly this one).
		//
		// The calendar-feed clause validates nothing to begin with: GET and HEAD
		// are safe methods, and fiber's csrf.New only ever reaches its
		// validation arm for the unsafe ones. What it skips is the SAFE-METHOD
		// arm's own side effect — on every GET or HEAD without a matching
		// cookie, csrf.New mints a fresh token and unconditionally sets it,
		// calendar clients included, which is the Set-Cookie the cookieless
		// feed's own contract forbids on every outcome
		// (docs/SECURITY_INVARIANTS.md → Calendar feed subscription). So this
		// is not a second validation exemption, and csrfGuardExpectedExemptions
		// in csrf_exemption_guard_test.go stays a single mutating route. See
		// api.IsCalendarFeedRequest's own godoc for why a mutating verb, or a
		// neighbour that merely shares the prefix's characters, never reaches
		// this skip.
		//
		// isCookielessPublicRead is a third skip of that safe-method kind: no
		// Set-Cookie on cacheable static files and health probes.
		Next: func(c fiber.Ctx) bool {
			if c.Method() == fiber.MethodPost && c.Path() == security.OIDCCallbackPath {
				return true
			}
			return api.IsCalendarFeedRequest(c.Method(), c.Path()) || isCookielessPublicRead(c.Method(), c.Path())
		},
		// Fiber v3 removed KeyLookup and ContextKey: the token source is now a
		// typed extractors.Extractor (see api.CSRFTokenExtractor, form-then-
		// header) and the token is read back via csrf.TokenFromContext.
		// `__Host-ovumcy_csrf` under COOKIE_SECURE (WEB-573). The prefix needs
		// Path=/, pinned rather than left to the framework default.
		CookieName:     api.CSRFCookieWireName(cookieSecure),
		CookiePath:     "/",
		CookieSameSite: "Lax",
		CookieHTTPOnly: true,
		CookieSecure:   cookieSecure,
		// Behavior-preserving pin: Fiber v2 used Expiration=1h; v3 renamed this
		// to IdleTimeout and defaults it to 30m. Pin 1h so the token lifetime
		// (and thus form/session validity window) is unchanged by the upgrade.
		IdleTimeout: time.Hour,
		// Every cookieless request is issued and stores a token, so the default
		// in-memory storage would grow with unauthenticated traffic; this one
		// holds a fixed number and evicts the oldest (see csrfTokenStoreCapacity).
		Storage: newAuditedBoundedTokenStore(csrfTokenStoreCapacity, handler.AuditLogEnabled()),
		// The rendered token is masked per render (BREACH) and the extractor
		// unmasks it; both rely on the raw token's width, pinned here.
		KeyGenerator: api.NewCSRFToken,
		Extractor:    api.WithPlainHTTPOriginLayer(api.CSRFTokenExtractor()),
		ErrorHandler: func(c fiber.Ctx, err error) error {
			handler.LogSecurityEvent(c, "csrf", "denied", api.SecurityEventField{
				Key:   "reason",
				Value: api.CSRFFailureReason(err),
			})
			return api.ErrCSRFRefused
		},
	}
}
