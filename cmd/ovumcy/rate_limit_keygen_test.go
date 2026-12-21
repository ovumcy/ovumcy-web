package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/valyala/fasthttp"
)

func TestTrustedProxyMatcher(t *testing.T) {
	// "  " trims to empty and is skipped; "bogus/cidr/x" looks like a CIDR but
	// fails to parse and is dropped rather than panicking.
	matcher := newTrustedProxyMatcher([]string{"203.0.113.7", "10.0.0.0/8", "2001:db8::/32", "  ", "bogus/cidr/x"})

	cases := []struct {
		ip   string
		want bool
	}{
		{"203.0.113.7", true},   // exact IPv4 match
		{"203.0.113.8", false},  // not listed
		{"10.255.1.1", true},    // inside the IPv4 CIDR
		{"11.0.0.1", false},     // outside the IPv4 CIDR
		{"2001:db8::99", true},  // inside the IPv6 CIDR
		{"2001:dead::1", false}, // outside the IPv6 CIDR
	}
	for _, tc := range cases {
		if got := matcher.contains(net.ParseIP(tc.ip)); got != tc.want {
			t.Errorf("contains(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
	if matcher.contains(nil) {
		t.Error("contains(nil) must be false")
	}
}

func TestRightmostUntrustedIP(t *testing.T) {
	// Trust boundary: a single front proxy (203.0.113.7) plus a 10.0.0.0/8
	// internal range. The direct socket peer is NOT part of the X-Forwarded-For
	// list, so the chain holds only forwarded hops, leftmost = client-supplied.
	trusted := newTrustedProxyMatcher([]string{"203.0.113.7", "10.0.0.0/8"})

	cases := []struct {
		name      string
		forwarded []string
		want      string
	}{
		{"rightmost untrusted after a trusted hop", []string{"198.51.100.1", "192.0.2.55", "203.0.113.7"}, "192.0.2.55"},
		{"skips multiple trusted hops", []string{"192.0.2.55", "203.0.113.7", "10.1.2.3"}, "192.0.2.55"},
		{"spoofed trusted-looking prefix is ignored", []string{"203.0.113.7", "192.0.2.55", "203.0.113.7"}, "192.0.2.55"},
		{"all hops trusted yields empty", []string{"203.0.113.7", "10.9.9.9"}, ""},
		{"empty list yields empty", nil, ""},
		// WEB-433 H1: an unparsable hop may be the one our proxy appended, so the
		// client-supplied hop left of it must never become the key.
		{"invalid rightmost token stops the walk", []string{"192.0.2.55", "not-an-ip"}, ""},
		{"invalid hop behind a trusted hop stops the walk", []string{"192.0.2.55", "not-an-ip", "203.0.113.7"}, ""},
		{"port-suffixed IPv4 hop is the client", []string{"198.51.100.1", "192.0.2.55:5678"}, "192.0.2.55"},
		{"port-suffixed IPv6 hop is the client", []string{"198.51.100.1", "[2001:db8::1]:443"}, "2001:db8::1"},
		{"port-suffixed trusted hop is skipped", []string{"192.0.2.55", "10.1.2.3:80"}, "192.0.2.55"},
		// An empty entry right of the client can only be a proxy's, so it stops
		// the walk like any unparsable hop; one left of it is never reached.
		{"empty appended entry stops the walk", []string{"192.0.2.55", " ", ""}, ""},
		{"empty entry left of the client is never reached", []string{"198.51.100.1", "", "192.0.2.55"}, "192.0.2.55"},
		{"untrusted IPv6 hop", []string{"2001:db8::1"}, "2001:db8::1"},
		// net.SplitHostPort passes each of these; none is an address a proxy writes.
		{"empty port stops the walk", []string{"192.0.2.55", "198.51.100.1:"}, ""},
		{"non-numeric port stops the walk", []string{"192.0.2.55", "198.51.100.1:abc"}, ""},
		{"port above 65535 stops the walk", []string{"192.0.2.55", "198.51.100.1:65536"}, ""},
		{"bracketed IPv4 stops the walk", []string{"192.0.2.55", "[198.51.100.1]:80"}, ""},
		{"highest port is accepted", []string{"192.0.2.55", "198.51.100.1:65535"}, "198.51.100.1"},
		{"lowest port is accepted", []string{"192.0.2.55", "198.51.100.1:1"}, "198.51.100.1"},
		{"port zero stops the walk", []string{"192.0.2.55", "198.51.100.1:0"}, ""},
		{"zero-padded port stops the walk", []string{"192.0.2.55", "198.51.100.1:080"}, ""},
		{"zero-padded IPv6 port stops the walk", []string{"192.0.2.55", "[2001:db8::1]:0443"}, ""},
		{"signed port stops the walk", []string{"192.0.2.55", "198.51.100.1:+80"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rightmostUntrustedIP(tc.forwarded, trusted); got != tc.want {
				t.Fatalf("rightmostUntrustedIP(%#v) = %q, want %q", tc.forwarded, got, tc.want)
			}
		})
	}
}

// TestFiberCIPUnderForwardedForCanReturnAClientEntry pins the fiber behaviour
// rateLimitKeyGenerator exists to avoid (mechanism: its comment), on the shipped
// fiberConfig. A fiber upgrade that changes it fails here, and the comments and
// docs that cite it (rateLimitKeyGenerator, docs/SECURITY_INVARIANTS.md) must be
// re-read.
func TestFiberCIPUnderForwardedForCanReturnAClientEntry(t *testing.T) {
	// app.Test's socket peer is 0.0.0.0, so it is listed as the trusted peer.
	proxy := proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0", "203.0.113.7", "10.0.0.0/8"}}
	app := fiber.New(fiberConfig(proxy, nil))
	var got string
	app.Get("/probe", func(c fiber.Ctx) error {
		got = c.IP()
		return c.SendStatus(fiber.StatusNoContent)
	})

	cases := []struct {
		name      string
		forwarded string
		want      string
	}{
		{"client then trusted proxy", "198.51.100.1, 203.0.113.7", "198.51.100.1"},
		// Fiber 3.6 stepped over this hop and returned the client entry; 3.7
		// ends the walk at the socket peer.
		{"a port-suffixed hop ends the walk at the peer", "198.51.100.1, 192.0.2.55:5678", "0.0.0.0"},
		{"every hop trusted yields the leftmost", "10.1.1.1, 203.0.113.7, 10.2.2.2", "10.1.1.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got = ""
			req := httptest.NewRequest(http.MethodGet, "/probe", nil)
			req.Header.Set("X-Forwarded-For", tc.forwarded)
			resp, err := app.Test(req, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			_ = resp.Body.Close()
			if got != tc.want {
				t.Fatalf("c.IP() for %q = %q, want %q", tc.forwarded, got, tc.want)
			}
		})
	}
}

// TestRateLimitKeyReadsEveryForwardedForLine: a proxy may append its hop as a
// second X-Forwarded-For line instead of extending the first; the walk must see
// that line's port-suffixed client, not stop at the client-written first line.
func TestRateLimitKeyReadsEveryForwardedForLine(t *testing.T) {
	proxy := proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}}
	app := fiber.New(fiberConfig(proxy, nil))
	keyFor := rateLimitKeyGenerator(proxy)
	var key string
	app.Get("/probe", func(c fiber.Ctx) error {
		key = keyFor(c)
		return c.SendStatus(fiber.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Add("X-Forwarded-For", "198.51.100.1")
	req.Header.Add("X-Forwarded-For", "203.0.113.7:5678")
	resp, err := app.Test(req, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = resp.Body.Close()
	if key != "203.0.113.7" {
		t.Fatalf("key = %q, want the port-suffixed client from the last X-Forwarded-For line", key)
	}
}

// TestServerRefusesAForwardedForTrailer: a chunked request could carry
// X-Forwarded-For as a trailer, which would land after every hop our proxy
// appended — the rightmost hop, chosen by the client. fasthttp refuses that
// trailer (isBadTrailer) before any handler runs; this pins that, and the key's
// own forwardedHops reads the header section only, so it holds without it.
func TestServerRefusesAForwardedForTrailer(t *testing.T) {
	// app.Test re-serializes the request and drops trailers, so this one goes
	// over a real loopback socket as raw bytes; loopback is the trusted peer.
	proxy := proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"127.0.0.1"}}
	app := fiber.New(fiberConfig(proxy, nil))
	app.Post("/probe", func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusNoContent)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	served := make(chan error, 1)
	go func() { served <- app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })

	send := func(trailer string) string {
		t.Helper()
		conn, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer func() { _ = conn.Close() }()
		raw := "POST /probe HTTP/1.1\r\nHost: example.com\r\nTransfer-Encoding: chunked\r\n" +
			"X-Forwarded-For: 203.0.113.7\r\n\r\n" +
			"4\r\nbody\r\n0\r\n" + trailer + "\r\n"
		if _, err := conn.Write([]byte(raw)); err != nil {
			t.Fatalf("write: %v", err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		answer := make([]byte, 4096)
		n, err := io.ReadAtLeast(conn, answer, 1)
		if err != nil {
			select {
			case serveErr := <-served:
				t.Fatalf("read: %v (server stopped: %v)", err, serveErr)
			default:
				t.Fatalf("read: %v", err)
			}
		}
		return string(answer[:n])
	}

	// Positive control: the same chunked request without the trailer reaches
	// the handler, so the 400 below can only come from the trailer.
	if got := send(""); !strings.HasPrefix(got, "HTTP/1.1 204 ") {
		t.Fatalf("the request without a trailer must reach the handler, got %q", got)
	}
	if got := send("X-Forwarded-For: 198.51.100.77\r\n"); !strings.HasPrefix(got, "HTTP/1.1 400 ") {
		t.Fatalf("a request with an X-Forwarded-For trailer must be refused before routing, got %q", got)
	}
}

// TestHeaderSectionValuesLeavesOutTrailers pins what forwardedHops relies on:
// RequestHeader.All yields the header section only. fasthttp refuses an
// X-Forwarded-For trailer at parse and at SetTrailer/AddTrailer, so the
// closest reachable form is a permitted trailer field parsed into the trailer
// section; PeekAllTrailer returns it, which anchors that it was parsed (since
// fasthttp 1.83 PeekAll leaves received trailers out too).
func TestHeaderSectionValuesLeavesOutTrailers(t *testing.T) {
	raw := "POST /probe HTTP/1.1\r\nHost: example.com\r\nTransfer-Encoding: chunked\r\n" +
		"Trailer: X-Probe\r\nX-Probe: 203.0.113.7\r\n\r\n" +
		"4\r\nbody\r\n0\r\nX-Probe: 198.51.100.77\r\n\r\n"
	var req fasthttp.Request
	if err := req.Read(bufio.NewReader(strings.NewReader(raw))); err != nil {
		t.Fatalf("read: %v", err)
	}
	var all []string
	for _, value := range req.Header.PeekAllTrailer("X-Probe") {
		all = append(all, string(value))
	}
	if !slices.Contains(all, "198.51.100.77") {
		t.Fatalf("PeekAllTrailer = %q: the trailer was not parsed, so this test proves nothing", all)
	}
	if got := headerSectionValues(&req.Header, []byte("X-Probe")); !slices.Equal(got, []string{"203.0.113.7"}) {
		t.Fatalf("headerSectionValues = %q, want only the header-section value", got)
	}
}

// TestRateLimitKeyGeneratorBucketing drives the generator through the real fiber
// limiter to assert how requests share (or split) per-IP buckets. fiber's
// app.Test connection always reports a 0.0.0.0 socket peer, so cases that need a
// trusted peer list "0.0.0.0" in TRUSTED_PROXIES; cases that need an untrusted
// peer list something else. With Max=2 the third request reveals the bucketing:
// a shared key trips (429), distinct keys do not.
func TestRateLimitKeyGeneratorBucketing(t *testing.T) {
	const maxReqs = 2

	cases := []struct {
		name       string
		proxy      proxySettings
		headerName string
		values     []string // one header value per sequential request
		wantTrip   bool     // expect the final request to be 429
		explain    string
	}{
		{
			name:       "spoofed X-Forwarded-For prefix shares one bucket",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			// Rotating spoofed leftmost entries with a fixed real client (the
			// rightmost hop a trusted proxy would have appended).
			values:   []string{"198.51.100.1, 203.0.113.7", "198.51.100.2, 203.0.113.7", "198.51.100.3, 203.0.113.7"},
			wantTrip: true,
			explain:  "rotating a spoofed X-Forwarded-For prefix must not mint fresh buckets",
		},
		{
			name:       "distinct real clients get distinct buckets",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			// Fixed spoofed prefix, rotating the rightmost (real) client.
			values:   []string{"198.51.100.9, 203.0.113.1", "198.51.100.9, 203.0.113.2", "198.51.100.9, 203.0.113.3"},
			wantTrip: false,
			explain:  "the key must follow the rightmost untrusted (real) client, so distinct clients do not collide",
		},
		{
			// WEB-433 H1: fiber's c.IPs() drops a host:port entry under
			// EnableIPValidation, which handed the key to the spoofed hop.
			name:       "spoofed prefix left of a port-suffixed real client shares one bucket",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			values:     []string{"198.51.100.1, 203.0.113.7:5678", "198.51.100.2, 203.0.113.7:5679", "198.51.100.3, 203.0.113.7:5680"},
			wantTrip:   true,
			explain:    "rotating the hop left of a port-suffixed real client must not mint fresh buckets",
		},
		{
			name:       "distinct port-suffixed real clients get distinct buckets",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			values:     []string{"198.51.100.9, 203.0.113.1:5678", "198.51.100.9, 203.0.113.2:5678", "198.51.100.9, 203.0.113.3:5678"},
			wantTrip:   false,
			explain:    "the key must follow the port-suffixed real client, so distinct clients do not collide",
		},
		{
			name:       "an unparsable appended hop keys on the peer",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			values:     []string{"198.51.100.1, unknown", "198.51.100.2, unknown", "198.51.100.3, unknown"},
			wantTrip:   true,
			explain:    "an unparsable hop must fall back to the socket peer, not to the spoofed hop left of it",
		},
		{
			name:       "rotating addresses inside one IPv6 /64 share one bucket",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			values:     []string{"2001:db8:1:2::1", "2001:db8:1:2:aaaa::2", "2001:db8:1:2:ffff:ffff:ffff:ffff"},
			wantTrip:   true,
			explain:    "a client holding a /64 must not mint a fresh bucket per address",
		},
		{
			name:       "distinct IPv6 /64s get distinct buckets",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			values:     []string{"2001:db8:1:1::1", "2001:db8:1:2::1", "2001:db8:1:3::1"},
			wantTrip:   false,
			explain:    "the /64 aggregation must not merge neighbouring subscribers",
		},
		{
			name:       "untrusted direct peer ignores X-Forwarded-For",
			proxy:      proxySettings{Enabled: true, Header: "X-Forwarded-For", TrustedProxies: []string{"10.10.10.10"}},
			headerName: "X-Forwarded-For",
			// Peer (0.0.0.0) is not trusted, so the forwarded header is ignored
			// and every request keys on the socket peer.
			values:   []string{"203.0.113.1, 203.0.113.7", "203.0.113.2, 203.0.113.7", "203.0.113.3, 203.0.113.7"},
			wantTrip: true,
			explain:  "an untrusted direct peer must key on the socket peer and ignore X-Forwarded-For",
		},
		{
			name:       "proxy support disabled ignores X-Forwarded-For",
			proxy:      proxySettings{Enabled: false, Header: "X-Forwarded-For", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Forwarded-For",
			values:     []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"},
			wantTrip:   true,
			explain:    "with proxy support off every request must key on the socket peer",
		},
		{
			name:       "trusted single-value header keys on its value",
			proxy:      proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"0.0.0.0"}},
			headerName: "X-Real-IP",
			values:     []string{"203.0.113.5", "203.0.113.5", "203.0.113.5"},
			wantTrip:   true,
			explain:    "a trusted single-value header (proxy-overwritten) keys on its value",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New(fiberConfig(tc.proxy, nil))
			app.Use(limiter.New(limiter.Config{
				Max:          maxReqs,
				Expiration:   time.Minute,
				KeyGenerator: rateLimitKeyGenerator(tc.proxy),
			}))
			app.Get("/probe", func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusNoContent)
			})

			lastStatus := 0
			for i, value := range tc.values {
				req := httptest.NewRequest(http.MethodGet, "/probe", nil)
				req.Header.Set(tc.headerName, value)
				resp, err := app.Test(req, testConfigNoTimeout)
				if err != nil {
					t.Fatalf("request %d failed: %v", i, err)
				}
				lastStatus = resp.StatusCode
				_ = resp.Body.Close()
			}

			tripped := lastStatus == http.StatusTooManyRequests
			if tripped != tc.wantTrip {
				t.Fatalf("%s: final request tripped=%v (status %d), want tripped=%v", tc.explain, tripped, lastStatus, tc.wantTrip)
			}
		})
	}
}

func TestClientAddressKeyAggregatesIPv6ByItsSlash64(t *testing.T) {
	cases := []struct{ in, want string }{
		{"2001:db8:1:2:3:4:5:6", "2001:db8:1:2::/64"},
		{"2001:db8:1:2::", "2001:db8:1:2::/64"},
		{"::1", "::/64"},
		{"203.0.113.7", "203.0.113.7"},
		{"::ffff:203.0.113.7", "::ffff:203.0.113.7"},
		{"::ffff:cb00:7107", "::ffff:cb00:7107"},
		// A zone-scoped address does not parse as an IP, so it is returned as it
		// came and is not folded into its /64.
		{"fe80::1%eth0", "fe80::1%eth0"},
		{"not-an-address", "not-an-address"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := clientAddressKey(tc.in); got != tc.want {
			t.Errorf("clientAddressKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The peer and X-Forwarded-For paths hand clientAddressKey a net.IP rendering,
// which prints an IPv4-mapped address in its plain dotted form, so a mapped hop
// and the plain one share a bucket there.
func TestRightmostUntrustedIPRendersAMappedHopAsPlainIPv4(t *testing.T) {
	trusted := newTrustedProxyMatcher([]string{"10.0.0.0/8"})
	mapped := rightmostUntrustedIP([]string{"::ffff:203.0.113.7"}, trusted)
	plain := rightmostUntrustedIP([]string{"203.0.113.7"}, trusted)
	if mapped != "203.0.113.7" || clientAddressKey(mapped) != clientAddressKey(plain) {
		t.Fatalf("mapped hop keyed %q, plain hop keyed %q; want one bucket", clientAddressKey(mapped), clientAddressKey(plain))
	}
}
