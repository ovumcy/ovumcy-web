package main

import (
	"bytes"
	"log"
	"net"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/valyala/fasthttp"
)

// trustedProxyMatcher classifies an address as a trusted proxy using the same
// rules fiber applies when building its own trusted set (App.handleTrustedProxy):
// a TRUSTED_PROXIES entry containing "/" is parsed as a CIDR range, anything
// else is matched by exact net.IP string. Keeping our own copy lets the rate-
// limit key generator reuse fiber's exact trust boundary, so an address we treat
// as "a proxy hop" is one fiber would also have trusted as the peer.
type trustedProxyMatcher struct {
	exact  map[string]struct{}
	ranges []*net.IPNet
}

func newTrustedProxyMatcher(entries []string) trustedProxyMatcher {
	matcher := trustedProxyMatcher{exact: make(map[string]struct{}, len(entries))}
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if _, ipNet, err := net.ParseCIDR(entry); err == nil {
				matcher.ranges = append(matcher.ranges, ipNet)
			}
			continue
		}
		matcher.exact[entry] = struct{}{}
	}
	return matcher
}

func (m trustedProxyMatcher) contains(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if _, ok := m.exact[ip.String()]; ok {
		return true
	}
	for _, ipNet := range m.ranges {
		if ipNet.Contains(ip) {
			return true
		}
	}
	return false
}

// rightmostUntrustedIP walks an X-Forwarded-For chain from the right (the hop
// closest to us, appended by our own trusted proxy) toward the left and returns
// the first address that is not itself a trusted proxy: the real client as seen
// from the edge of our trusted chain. Entries further left are client-supplied
// and spoofable, so they are ignored. Returns "" when every hop is trusted, the
// list is empty, or a hop does not parse, letting the caller fall back to the
// direct peer.
//
// A hop that does not parse — an empty one included — stops the walk instead of
// being stepped over: it may be the one our proxy appended, and whatever lies
// left of it is the client's to choose.
func rightmostUntrustedIP(forwarded []string, trusted trustedProxyMatcher) string {
	for i := len(forwarded) - 1; i >= 0; i-- {
		ip := parseForwardedHop(strings.TrimSpace(forwarded[i]))
		if ip == nil {
			return ""
		}
		if !trusted.contains(ip) {
			return ip.String()
		}
	}
	return ""
}

// parseForwardedHop reads one X-Forwarded-For entry as an address, accepting
// the v4:port and [v6]:port forms some proxies append. Nil when it is none of
// these: net.SplitHostPort alone also passes an empty, non-numeric, zero or
// zero-padded port and a bracketed IPv4 host.
func parseForwardedHop(hop string) net.IP {
	if ip := net.ParseIP(hop); ip != nil {
		return ip
	}
	host, port, err := net.SplitHostPort(hop)
	if err != nil {
		return nil
	}
	if !isForwardedPort(port) {
		return nil
	}
	if strings.HasPrefix(hop, "[") != strings.Contains(host, ":") {
		return nil
	}
	return net.ParseIP(host)
}

// isForwardedPort accepts 1..65535 written without a leading zero.
func isForwardedPort(port string) bool {
	if port == "" || port[0] == '0' {
		return false
	}
	_, err := strconv.ParseUint(port, 10, 16)
	return err == nil
}

// forwardedHops splits every X-Forwarded-For line of the request's header
// section, in order, without fiber's IP validation: c.IPs() drops a host:port
// entry silently, which would hand the walk the client-supplied hop to its left.
// Header section only: a chunked body's trailers come after anything our proxy
// appended and are the client's to write (fasthttp before 1.83 returned them
// from PeekAll; Header.All has never yielded them). fasthttp
// refuses an X-Forwarded-* trailer today (TestServerRefusesAForwardedForTrailer);
// the key does not rest on that list (TestHeaderSectionValuesLeavesOutTrailers).
func forwardedHops(c fiber.Ctx) []string {
	return headerSectionValues(&c.Request().Header, xForwardedForKey)
}

var xForwardedForKey = []byte(fiber.HeaderXForwardedFor)

// headerSectionValues splits every comma-separated value of the named field in
// the header section; trailer fields are left out.
func headerSectionValues(header *fasthttp.RequestHeader, name []byte) []string {
	var values []string
	for key, value := range header.All() {
		if bytes.EqualFold(key, name) {
			values = append(values, strings.Split(string(value), ",")...)
		}
	}
	return values
}

// rateLimitKeyGenerator builds the per-request key for fiber's rate limiters.
//
// Fiber's default key is c.IP(). With ProxyHeader=X-Forwarded-For and a trusted
// peer, c.IP() walks the chain from the right and, when every hop is trusted,
// returns the leftmost — an entry the original client wrote, so a client whose
// own address falls inside TRUSTED_PROXIES can rotate it to mint a fresh
// rate-limit bucket per request. (Fiber 3.6 also stepped over a hop it could not
// validate, an ip:port hop for one, which handed any client that rotation; since
// 3.7 such a hop ends the walk at the socket peer.) This is
// the one code-side explanation of that fiber behaviour (docs: SECURITY_INVARIANTS.md);
// TestFiberCIPUnderForwardedForCanReturnAClientEntry pins it on fiberConfig.
// These edge limiters key on IP alone (unlike the per-identity auth limiters in
// internal/services, which also bucket on email/user id), so the IP key must be
// attacker-proof on its own.
//
// The key is derived from our trust boundary outward:
//   - Proxy support off, or the direct peer is not a trusted proxy: the only
//     attacker-proof address is the socket peer, so key on it and ignore every
//     forwarded header (all client-controlled in that position).
//   - Peer is a trusted proxy and the header is X-Forwarded-For: key on the
//     rightmost untrusted hop (see rightmostUntrustedIP); fall back to the peer
//     when every hop is trusted or a hop does not parse.
//   - Peer is a trusted proxy and the header is a single-value header the proxy
//     overwrites (for example X-Real-IP): defer to fiber's parsed c.IP().
func rateLimitKeyGenerator(proxy proxySettings) func(fiber.Ctx) string {
	trusted := newTrustedProxyMatcher(proxy.TrustedProxies)
	headerIsXForwardedFor := strings.EqualFold(strings.TrimSpace(proxy.Header), fiber.HeaderXForwardedFor)
	return func(c fiber.Ctx) string {
		peer := c.RequestCtx().RemoteIP()
		if !proxy.Enabled || !trusted.contains(peer) {
			return clientAddressKey(peer.String())
		}
		if !headerIsXForwardedFor {
			return clientAddressKey(c.IP())
		}
		if client := rightmostUntrustedIP(forwardedHops(c), trusted); client != "" {
			return clientAddressKey(client)
		}
		return clientAddressKey(peer.String())
	}
}

// clientAddressKey buckets an IPv6 client by its /64: one subscriber routinely
// holds a whole /64 and can draw a fresh address per request, so a per-address
// key would hand it a fresh budget each time and grow the limiter's map with
// every one. An IPv4 address stays exact, and its IPv4-mapped IPv6 spelling
// shares its bucket. A value that does not parse is returned as it came.
func clientAddressKey(address string) string {
	ip := net.ParseIP(address)
	if ip == nil {
		return address
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// proxyHeaderRateLimitWarning returns a non-empty operator note when trust-proxy
// is enabled but PROXY_HEADER resolves to X-Forwarded-For. Neither the edge rate
// limiters nor the per-client auth-attempt buckets trust that header blindly —
// both key on rateLimitKeyGenerator's rightmost untrusted hop (the buckets via
// api.ClientKeyMiddleware). The residual is that fiber's c.IP() can still return
// a client-supplied entry wherever else it is read (why: rateLimitKeyGenerator),
// so PROXY_HEADER should still name a header the proxy overwrites with the real
// client IP (for example X-Real-IP).
func proxyHeaderRateLimitWarning(proxy proxySettings) string {
	if proxy.Enabled && strings.EqualFold(strings.TrimSpace(proxy.Header), fiber.HeaderXForwardedFor) {
		return "NOTE: TRUST_PROXY_ENABLED=true with PROXY_HEADER=X-Forwarded-For — the rate limiters and the per-client auth-attempt buckets key on the rightmost untrusted X-Forwarded-For hop and are not spoofable, but fiber's c.IP() can still return a client-supplied entry: it returns the leftmost hop when every hop is trusted. Set PROXY_HEADER to a header your proxy overwrites with the real client IP (for example X-Real-IP) for spoof-proof c.IP() values."
	}
	return ""
}

type authRateLimitConfig struct {
	ErrorCode string
}

func newAuthRateLimitHandler(handler *api.Handler, config authRateLimitConfig) fiber.Handler {
	return func(c fiber.Ctx) error {
		logRateLimitHit(c)
		handler.LogSecurityEvent(c, "rate_limit", "blocked",
			api.SecurityEventField{Key: "scope", Value: "auth"},
			api.SecurityEventField{Key: "reason", Value: config.ErrorCode},
		)
		return handler.RespondAuthRateLimited(c, config.ErrorCode)
	}
}

func newAPIRateLimitHandler(handler *api.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		logRateLimitHit(c)
		handler.LogSecurityEvent(c, "rate_limit", "blocked",
			api.SecurityEventField{Key: "scope", Value: rateLimitScope(c)},
			api.SecurityEventField{Key: "reason", Value: "too many requests"},
		)
		return handler.RespondAPIRateLimited(c)
	}
}

// newCalendarFeedRateLimitHandler is the LimitReached handler for the per-IP
// calendar-feed limiter. The feed has no UI, so its 429 is never rendered as a
// page — but it answers through the shared rate-limit envelope like every other
// limiter (preserving the limiter-set Retry-After header and echoing it as
// retry_after_seconds) rather than the bare status it used to return: the
// envelope is an app-wide contract, and one surface answering a bodyless 429
// was the same split this change closes elsewhere. Nothing about the request is
// echoed — the spec is the shared global one, so the subscribe token in the
// path cannot reach the body. logRateLimitHit masks that token in the path via
// SafeRequestLogPath, so the rate-limit log line never carries it either.
func newCalendarFeedRateLimitHandler(handler *api.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		logRateLimitHit(c)
		handler.LogSecurityEvent(c, "rate_limit", "blocked",
			api.SecurityEventField{Key: "scope", Value: "calendar_feed"},
			api.SecurityEventField{Key: "reason", Value: "too many requests"},
		)
		return handler.RespondCalendarFeedRateLimited(c)
	}
}

func rateLimitScope(c fiber.Ctx) string {
	path := httpx.RoutingNormalizedPath(c.Path())
	switch {
	case strings.HasPrefix(path, "/api/v1/users/current"):
		return "settings"
	case isV1AuthPath(path), strings.HasPrefix(path, "/auth/oidc"):
		return "auth"
	default:
		return "api"
	}
}

// newCalendarPageRateLimitHandler is the LimitReached handler for GET
// /calendar's own budget (WEB-14 SEC-H5). It answers through the same
// negotiated envelope as the general API limiter (JSON when asked, the mapped
// HTML/flash form otherwise) — RespondAPIRateLimited's default case already
// covers a page outside every named prefix, so no new response arm is needed.
func newCalendarPageRateLimitHandler(handler *api.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		logRateLimitHit(c)
		handler.LogSecurityEvent(c, "rate_limit", "blocked",
			api.SecurityEventField{Key: "scope", Value: "calendar"},
			api.SecurityEventField{Key: "reason", Value: "too many requests"},
		)
		return handler.RespondAPIRateLimited(c)
	}
}

// isV1AuthPath returns true for the v1 auth surface (sessions, users
// creation, password-reset flow). Used by rateLimitScope to classify rate-
// limit events so the security log preserves the "auth" scope across the
// /api/v1/* migration.
func isV1AuthPath(path string) bool {
	switch path {
	case "/api/v1/users", "/api/v1/sessions", "/api/v1/sessions/current",
		"/api/v1/sessions/2fa-challenge", "/api/v1/password-resets",
		"/api/v1/password-resets/redeem":
		return true
	}
	return false
}

// rateLimitOnlyFor returns a Next predicate for fiber's limiter middleware
// that lets the limiter run only when the request's method and path match
// exactly. Fiber's Use() is path-prefix-matched and method-agnostic; without
// this filter a limiter wired to "/api/v1/sessions" would also fire on
// sibling routes such as POST /api/v1/sessions/2fa-challenge that share the
// prefix, silently broadening the rate-limit budget.
//
// "Exactly" is measured on the routing normalization (httpx.RoutingNormalizedPath),
// not on the raw bytes: the scope has to be as wide as the set of spellings
// that reach the guarded handler, and no wider. Normalizing does not turn the
// comparison into a prefix match — /api/v1/sessions/2fa-challenge normalizes to
// itself and still misses /api/v1/sessions. Comparing the raw path instead is
// what let POST /LANG and POST /lang/ reach the language handler while this
// predicate waved them through uncounted.
//
// The method needs no such treatment: fiber resolves the verb to an int against
// its canonical constants and answers 501 before any middleware runs when the
// lookup fails, so c.Method() inside a limiter is always one of those constants.
// A GET scope also charges HEAD: api.RegisterRoutes gives every GET route a HEAD
// twin running the same handler chain, so HEAD reaches the guarded handler and
// would otherwise spend nothing.
func rateLimitOnlyFor(method, path string) func(fiber.Ctx) bool {
	scopedPath := httpx.RoutingNormalizedPath(path)
	return func(c fiber.Ctx) bool {
		requestMethod := c.Method()
		methodMatches := requestMethod == method || (method == fiber.MethodGet && requestMethod == fiber.MethodHead)
		return !methodMatches || httpx.RoutingNormalizedPath(c.Path()) != scopedPath
	}
}

func logRateLimitHit(c fiber.Ctx) {
	retryAfter := strings.TrimSpace(string(c.Response().Header.Peek(fiber.HeaderRetryAfter)))
	if retryAfter == "" {
		retryAfter = "unknown"
	}

	log.Printf("rate limit reached: method=%s path=%s retry_after=%s", c.Method(), api.SafeRequestLogPath(c), retryAfter)
}
