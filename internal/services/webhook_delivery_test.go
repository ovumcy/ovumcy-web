package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// webhookExternalSentinelIP is this suite's stand-in for "a destination out on
// the public internet", used by every over-block guard. It has to satisfy two
// things at once: globally reachable per the IANA special-purpose registry, so
// the private-address gate must let it through, and no TCP listener anywhere, so
// a test that really dials reaches nobody. RFC 5737 documentation space used to
// serve this role; the gate refuses it now, so the sentinel is the RFC 7723 port
// control protocol anycast address — registered globally reachable, reserved for
// a UDP protocol, and not announced by ordinary networks.
const webhookExternalSentinelIP = "2001:1::1"

// fakeResolver is the injected ipResolver seam: it maps hostnames to fixed
// answers so the resolve-and-check dialer can be tested without live DNS.
type fakeResolver struct {
	hosts map[string][]net.IPAddr
}

func (r fakeResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if addrs, ok := r.hosts[host]; ok {
		return addrs, nil
	}
	return nil, &net.DNSError{Err: "not found", Name: host, IsNotFound: true}
}

// resolverFor builds a fakeResolver mapping a single hostname to the given IPs.
func resolverFor(host string, ips ...string) fakeResolver {
	addrs := make([]net.IPAddr, 0, len(ips))
	for _, ip := range ips {
		addrs = append(addrs, net.IPAddr{IP: net.ParseIP(ip)})
	}
	return fakeResolver{hosts: map[string][]net.IPAddr{host: addrs}}
}

// hostnameTargetFor rewrites a server URL to use hostname (keeping its port and
// adding a path), so a test can drive delivery through the injected resolver
// instead of the server's literal IP.
func hostnameTargetFor(t *testing.T, serverURL, hostname string) string {
	t.Helper()
	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	return (&url.URL{Scheme: parsed.Scheme, Host: net.JoinHostPort(hostname, parsed.Port()), Path: "/hook"}).String()
}

// samplePayload is a representative reminder payload for the delivery tests.
func samplePayload() WebhookPayload {
	return WebhookPayload{
		Title:      "Period reminder",
		Message:    "Estimated next period around 2026-03-12.",
		Disclaimer: "Predictions are estimates, not medical advice or a method of contraception.",
		Type:       DueReminderTypePeriod,
		EventDate:  "2026-03-12",
		LeadDays:   3,
	}
}

// captureLogOutput redirects the standard logger for the duration of fn and
// returns everything written, so a test can assert what a delivery logged.
func captureLogOutput(t *testing.T, fn func()) string {
	t.Helper()
	var buffer bytes.Buffer
	originalWriter := log.Writer()
	originalFlags := log.Flags()
	log.SetOutput(&buffer)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(originalWriter)
		log.SetFlags(originalFlags)
	}()
	fn()
	return buffer.String()
}

func TestWebhookDeliverySucceedsOn2xx(t *testing.T) {
	var received atomic.Bool
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		received.Store(true)
		gotBody, _ = io.ReadAll(request.Body)
		if request.Header.Get("Content-Type") != "application/json" {
			t.Errorf("expected application/json, got %q", request.Header.Get("Content-Type"))
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	if err := deliverer.Deliver(context.Background(), server.URL, samplePayload()); err != nil {
		t.Fatalf("expected success on 2xx, got %v", err)
	}
	if !received.Load() {
		t.Fatal("server never received the request")
	}

	var decoded WebhookPayload
	if err := json.Unmarshal(gotBody, &decoded); err != nil {
		t.Fatalf("body was not valid JSON: %v", err)
	}
	if decoded.Disclaimer == "" {
		t.Fatal("payload must carry the mandatory disclaimer")
	}
}

func TestWebhookDeliveryFailsOnNon2xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	err := deliverer.Deliver(context.Background(), server.URL, samplePayload())
	if err == nil {
		t.Fatal("expected error on 500, got nil")
	}
}

// TestWebhookDeliveryRefusesRedirect proves the zero-redirect policy: a 302 to
// another location must fail delivery, so a redirect can never steer the request
// (or its body) to a second unvalidated origin.
func TestWebhookDeliveryRefusesRedirect(t *testing.T) {
	var secondaryHit atomic.Bool
	secondary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		secondaryHit.Store(true)
		writer.WriteHeader(http.StatusOK)
	}))
	defer secondary.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		http.Redirect(writer, &http.Request{}, secondary.URL, http.StatusFound)
	}))
	defer redirector.Close()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	err := deliverer.Deliver(context.Background(), redirector.URL, samplePayload())
	if err == nil {
		t.Fatal("expected a redirect to be refused, got nil error")
	}
	if secondaryHit.Load() {
		t.Fatal("SSRF: the redirect target was followed; zero-redirect policy breached")
	}
	// The returned error must not embed the full request URL (which could carry a
	// token) — only the host and a reason. The redirector's path must not appear.
	if strings.Contains(err.Error(), redirector.URL) {
		t.Fatalf("returned error leaked the full URL: %q", err.Error())
	}
}

// TestWebhookDeliveryRejectsNonHTTPScheme proves non-http(s) schemes are refused
// at delivery time (defence in depth over slice-1 save-time validation).
func TestWebhookDeliveryRejectsNonHTTPScheme(t *testing.T) {
	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	for _, target := range []string{
		"ftp://example.test/hook",
		"file:///etc/passwd",
		"gopher://example.test/1",
	} {
		err := deliverer.Deliver(context.Background(), target, samplePayload())
		// Pin the specific scheme-guard sentinel, not just "some error": under a
		// negated scheme check the disallowed scheme slips past the guard and the
		// HTTP client rejects it later with a *different* non-nil error, which a
		// bare err==nil assertion would accept (that is why the guard survived).
		if !errors.Is(err, ErrWebhookDeliveryURLScheme) {
			t.Fatalf("expected scheme %q refused with ErrWebhookDeliveryURLScheme, got %v", target, err)
		}
	}
}

// TestWebhookDeliveryRejectsHostlessAuthority pins the authority check at the
// DELIVERY boundary specifically. Save-time validation never revisits a row
// already in the database, so an endpoint stored before that check existed — or
// written straight to the column — reaches delivery unvalidated. A port-only
// authority is the case that matters: url.Parse gives "http://:8080/" a non-empty
// Host, so the pre-existing Host != "" test accepts it, and Go's dialer then reads
// the empty hostname as the unspecified address and connects to the local machine.
//
// The gate is deliberately OFF here: with it on the guarded resolver refuses an
// empty hostname anyway, which would hide whether this check does anything.
func TestWebhookDeliveryRejectsHostlessAuthority(t *testing.T) {
	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	for _, target := range []string{
		"http://:8080/hook",
		"http://:0/hook",
		"http://user:pass@/hook",
		"http://example.test:99999/hook",
		"http://example.test:0/hook",
	} {
		err := deliverer.Deliver(context.Background(), target, samplePayload())
		if !errors.Is(err, ErrWebhookDeliveryURLScheme) {
			t.Fatalf("expected authority %q refused with ErrWebhookDeliveryURLScheme, got %v", target, err)
		}
	}
}

// TestWebhookDeliveryRefusesOversizedResponseHeaders proves the envelope bounds the
// response HEADER block, not only the body. Headers are read before the body limit
// can apply and default to Go's 10 MiB, so an owner-controlled endpoint could make
// the pass buffer three orders of magnitude more than a webhook acknowledgement
// needs. The positive anchor is the second half: an ordinary small header set on
// the same server still succeeds, so the test cannot pass by refusing everything.
func TestWebhookDeliveryRefusesOversizedResponseHeaders(t *testing.T) {
	oversized := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		padding := strings.Repeat("x", 4096)
		for index := range 16 { // 64 KiB of headers, past the 16 KiB cap
			writer.Header().Set(fmt.Sprintf("X-Pad-%d", index), padding)
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer oversized.Close()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	if err := deliverer.Deliver(context.Background(), oversized.URL, samplePayload()); err == nil {
		t.Fatal("expected an oversized response header block to fail delivery")
	}

	modest := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("X-Small", "ok")
		writer.WriteHeader(http.StatusOK)
	}))
	defer modest.Close()

	if err := deliverer.Deliver(context.Background(), modest.URL, samplePayload()); err != nil {
		t.Fatalf("an ordinary header set must still succeed, got %v", err)
	}
}

// TestWebhookDeliveryHandlesOversizedBody proves an endpoint that returns a huge
// body does not make us buffer it unbounded: we only need the status, and the
// LimitReader caps the read. A 2xx with a large body still succeeds.
func TestWebhookDeliveryHandlesOversizedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		blob := bytes.Repeat([]byte("x"), 1<<20) // 1 MiB, far beyond the read cap
		_, _ = writer.Write(blob)
	}))
	defer server.Close()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	if err := deliverer.Deliver(context.Background(), server.URL, samplePayload()); err != nil {
		t.Fatalf("expected success on 2xx with oversized body, got %v", err)
	}
}

// countingReadCloser counts every byte a Read call returns, so a test can
// observe exactly how many bytes the deliverer pulled from a body — not how
// many bytes the source had available, and not how the transport or the OS
// buffered the rest.
type countingReadCloser struct {
	source io.ReadCloser
	read   *int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.source.Read(p)
	atomic.AddInt64(c.read, int64(n))
	return n, err
}

func (c *countingReadCloser) Close() error {
	return c.source.Close()
}

// bodyCountingTransport wraps a real http.RoundTripper and substitutes the
// response body with a countingReadCloser, so a test can see exactly how many
// bytes the deliverer's own `io.Copy(io.Discard, io.LimitReader(response.Body,
// webhookResponseReadLimit))` reads. io.LimitReader bounds the TOTAL read
// across every call to exactly its limit as long as the underlying source
// never runs dry before that limit, so this assertion is exact and does not
// depend on how much the network or the OS actually buffered.
type bodyCountingTransport struct {
	base http.RoundTripper
	read *int64
}

func (t *bodyCountingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	resp.Body = &countingReadCloser{source: resp.Body, read: t.read}
	return resp, nil
}

// TestWebhookDeliveryResponseBodyReadIsCappedAtTheConstant proves the
// response-body cap by COUNTING bytes actually consumed, not merely by
// asserting success on an oversized body (that is
// TestWebhookDeliveryHandlesOversizedBody, above). A server that serves far
// more than webhookResponseReadLimit still results in the deliverer reading
// EXACTLY webhookResponseReadLimit bytes from the response body: io.LimitReader
// bounds the total across every Read call, so the count is exact regardless of
// how much extra data the OS or the transport buffered underneath it.
//
// This path is identical for both delivery formats — it runs after
// client.httpClient.Do returns and depends only on the response, never on
// whether the outbound body was the JSON envelope or ntfy's plain text — so
// one test covers both.
func TestWebhookDeliveryResponseBodyReadIsCappedAtTheConstant(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		blob := bytes.Repeat([]byte("x"), 1<<20) // 1 MiB, far beyond the read cap
		_, _ = writer.Write(blob)
	}))
	defer server.Close()

	var bytesRead int64
	client := &webhookDeliveryClient{
		denied: isMetadataIP,
		policy: permissiveWebhookPolicy(),
		httpClient: &http.Client{
			Timeout:       webhookDeliveryTimeout,
			Transport:     &bodyCountingTransport{base: http.DefaultTransport, read: &bytesRead},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return errWebhookRedirect },
		},
	}

	if err := client.Deliver(context.Background(), server.URL, samplePayload()); err != nil {
		t.Fatalf("expected success on 2xx with oversized body, got %v", err)
	}

	if got := atomic.LoadInt64(&bytesRead); got != webhookResponseReadLimit {
		t.Fatalf("expected the deliverer to read exactly the capped %d bytes, read %d", webhookResponseReadLimit, got)
	}
}

// blockingTransport is a RoundTripper double that never completes on its own:
// it blocks until the REQUEST's own context is done, so a test can prove
// delivery is released by context cancellation alone. started signals once
// RoundTrip is actually in flight and blocked, so a test cancelling
// afterwards knows it interrupted a blocked call rather than racing a call
// that had not begun yet. observedCtxErr carries the context error
// blockingTransport itself saw on the request context, proving the transport
// — not just the caller — observed the cancellation.
type blockingTransport struct {
	started        chan struct{}
	observedCtxErr chan error
}

func (bt *blockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	close(bt.started)
	<-req.Context().Done()
	err := req.Context().Err()
	bt.observedCtxErr <- err
	return nil, err
}

// TestWebhookDeliveryReleasedByCallerContextCancellationNotClientTimeout
// proves delivery is unblocked by the CALLER's context being cancelled, not by
// any client-side timeout. The transport double blocks forever except on its
// request context being done, and the client's own http.Client.Timeout is set
// far larger than this test's own deadline, so a pass here cannot be
// explained by that timeout firing instead — only cancelling ctx can release
// it. This path is identical for both delivery formats: the request is built
// from the same context.WithTimeout(ctx, ...) derivation and goes through the
// same client.httpClient.Do call regardless of ?format=ntfy, so one test
// covers both.
func TestWebhookDeliveryReleasedByCallerContextCancellationNotClientTimeout(t *testing.T) {
	transport := &blockingTransport{
		started:        make(chan struct{}),
		observedCtxErr: make(chan error, 1),
	}
	client := &webhookDeliveryClient{
		denied: isMetadataIP,
		policy: permissiveWebhookPolicy(),
		httpClient: &http.Client{
			Timeout:       time.Hour, // far larger than this test's own deadline: irrelevant to the result
			Transport:     transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return errWebhookRedirect },
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	result := make(chan error, 1)
	go func() {
		result <- client.Deliver(ctx, "http://example.test/hook", samplePayload())
	}()

	select {
	case <-transport.started:
	case <-time.After(5 * time.Second):
		t.Fatal("transport never entered RoundTrip")
	}

	cancel() // the only signal this test relies on: the CALLER's own context

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("expected an error after the caller context was cancelled, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("delivery did not return promptly after the caller context was cancelled")
	}

	select {
	case observed := <-transport.observedCtxErr:
		if !errors.Is(observed, context.Canceled) {
			t.Fatalf("expected the blocking transport to observe context.Canceled, got %v", observed)
		}
	case <-time.After(time.Second):
		t.Fatal("blocking transport never reported its observed context error")
	}
}

// TestWebhookDeliveryHonorsContextTimeout proves a slow endpoint is cut off:
// delivery aborts when the caller's context deadline passes.
func TestWebhookDeliveryHonorsContextTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		<-release // block until the test releases it
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := deliverWithClientTimeout(t, ctx, server.URL)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected delivery to abort near the deadline, took %v", elapsed)
	}
}

// deliverWithClientTimeout runs a delivery against a client whose own timeout is
// short, so the slow-endpoint case does not wait the full 10s envelope budget.
func deliverWithClientTimeout(t *testing.T, ctx context.Context, target string) error {
	t.Helper()
	client := &webhookDeliveryClient{
		denied: isMetadataIP,
		policy: permissiveWebhookPolicy(),
		httpClient: &http.Client{
			Timeout: 200 * time.Millisecond,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return errWebhookRedirect
			},
		},
	}
	return client.Deliver(ctx, target, samplePayload())
}

// TestWebhookDeliveryLogsHostOnly is the no-secret-in-logs headline for
// delivery: on a failure, the captured log must contain the destination HOST but
// NEVER the URL path, query, or userinfo (an ntfy token commonly rides there).
func TestWebhookDeliveryLogsHostOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	// Embed a token in userinfo AND query so we can assert neither leaks.
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	parsed.User = url.UserPassword("user", "s3cr3t-token")
	parsed.Path = "/notify/abcdef-secret-topic"
	parsed.RawQuery = "auth=tk_live_51supersecrettoken"
	secretURL := parsed.String()
	host := parsed.Hostname()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	output := captureLogOutput(t, func() {
		_ = deliverer.Deliver(context.Background(), secretURL, samplePayload())
	})

	if !strings.Contains(output, "host="+host) {
		t.Fatalf("log should record the host, got: %q", output)
	}
	for _, secret := range []string{"s3cr3t-token", "tk_live_51supersecrettoken", "abcdef-secret-topic", "auth="} {
		if strings.Contains(output, secret) {
			t.Fatalf("log leaked secret substring %q: %q", secret, output)
		}
	}
}

// ASVS V16.4.1: a URL can carry a space, a quote or a line separator inside its
// host, and the owner chose it; it stays one quoted value of one log line.
func TestASVS_V16_4_1_WebhookHostCannotAddToItsLogLine(t *testing.T) {
	for target, want := range map[string]string{
		"ftp://[::1%25a%20status=200%20host=other]/": `host="::1%a status=200 host=other"`,
		"ftp://a%C2%85b%E2%80%A8c%FF/":               `host="a\u0085b\u2028c\xff"`,
		`ftp://[::1%25"a]/`:                          `host="::1%\"a"`,
		"ftp://ntfy.example/":                        `host=ntfy.example`,
		"ftp://[fe80::1%25eth0]/":                    `host=fe80::1%eth0`,
	} {
		output := captureLogOutput(t, func() {
			_ = NewWebhookDeliverer(false, permissiveWebhookPolicy()).Deliver(context.Background(), target, samplePayload())
		})
		if line := "webhook delivery skipped: reason=scheme_not_allowed " + want + "\n"; output != line {
			t.Errorf("%s logged %q, want %q", target, output, line)
		}
	}

	httpsOnly := newWebhookDelivererWithResolver(false, WebhookURLPolicy{}, fakeResolver{})
	for target, want := range map[string]string{
		"http://a%C2%85b/":     "webhook delivery skipped: reason=scheme_not_allowed host=\"a\\u0085b\"\n",
		"https://a%E2%80%A8b/": "webhook delivery failed: reason=transport_error host=\"a\\u2028b\"\n",
	} {
		output := captureLogOutput(t, func() {
			_ = httpsOnly.Deliver(context.Background(), target, samplePayload())
		})
		if output != want {
			t.Errorf("%s logged %q, want %q", target, output, want)
		}
	}
}

// ASVS V16.3.4: a delivery that stops at the TLS handshake says so in the log,
// apart from a target nobody listens on. The owner reads "unreachable" for both.
func TestASVS_V16_3_4_WebhookDeliveryNamesATLSFailure(t *testing.T) {
	untrusted := httptest.NewUnstartedServer(http.NotFoundHandler())
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
	untrusted.StartTLS()
	defer untrusted.Close()
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for name, tc := range map[string]struct{ server, reason string }{
		"untrusted certificate": {untrusted.URL, "tls_failed"},
		"no TLS on the port":    {strings.Replace(plain.URL, "http:", "https:", 1), "tls_failed"},
		"nobody listening":      {strings.Replace(closed.URL, "http:", "https:", 1), "transport_error"},
	} {
		var err error
		output := captureLogOutput(t, func() {
			err = NewWebhookDeliverer(false, permissiveWebhookPolicy()).Deliver(context.Background(), tc.server+"/secret-topic", samplePayload())
		})
		if want := "webhook delivery failed: reason=" + tc.reason + " host=127.0.0.1"; !strings.Contains(output, want) || strings.Contains(output, "secret-topic") {
			t.Errorf("%s: logged %q, want %q and no path", name, output, want)
		}
		var failure *webhookDeliveryError
		if !errors.As(err, &failure) || failure.reason != WebhookFailureUnreachable {
			t.Errorf("%s: error %v, want the owner's reason to stay %q", name, err, WebhookFailureUnreachable)
		}
	}
}

// TestWebhookDeliveryBlocksPrivateWhenGated proves the private-address gate (on
// by default under open registration): with the gate ON, a loopback literal is
// refused before any request; with the gate OFF (closed/invite default, or an
// explicit false), the same target is allowed (LAN self-hosting is legitimate)
// while a cloud-metadata literal is still refused.
func TestWebhookDeliveryBlocksPrivateWhenGated(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// Gate ON: 127.0.0.1 is private/loopback → refused, no request made.
	gated := NewWebhookDeliverer(true, permissiveWebhookPolicy())
	if err := gated.Deliver(context.Background(), server.URL, samplePayload()); err == nil {
		t.Fatal("expected private-address delivery to be refused when gated on")
	}
	if hits.Load() != 0 {
		t.Fatal("gated delivery should not have reached the server")
	}

	// Gate OFF (default): the same loopback target is allowed.
	open := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	if err := open.Deliver(context.Background(), server.URL, samplePayload()); err != nil {
		t.Fatalf("expected loopback delivery to succeed when gate is off, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly one request when gate is off, got %d", hits.Load())
	}

	// Gate OFF still refuses cloud metadata, before any dial.
	for _, metadataURL := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fd00:ec2::254]/latest/meta-data/"} {
		output := captureLogOutput(t, func() {
			if err := open.Deliver(context.Background(), metadataURL, samplePayload()); err == nil {
				t.Fatalf("expected %s to be refused with the gate off", metadataURL)
			}
		})
		if !strings.Contains(output, "reason=private_address_blocked") {
			t.Fatalf("expected the metadata refusal to log private_address_blocked, got %q", output)
		}
	}
}

// TestWebhookAddressClassifiers pins both deny sets: isPrivateIP (gate on) and
// isMetadataIP (gate off). Every metadata address must also be private, so
// turning the gate on never re-allows one.
func TestWebhookAddressClassifiers(t *testing.T) {
	cases := []struct {
		literal  string
		private  bool
		metadata bool
	}{
		{"127.0.0.1", true, false},
		{"10.0.0.5", true, false},
		{"192.168.1.10", true, false},
		{"172.16.0.1", true, false},
		{"169.254.0.1", true, true},
		{"169.254.169.254", true, true},
		{"::ffff:169.254.169.254", true, true}, // IPv4-mapped form of the metadata endpoint
		{"64:ff9b::a9fe:a9fe", true, true},     // NAT64 wrapping 169.254.169.254
		{"fd00:ec2::254", true, true},          // AWS IMDS over IPv6
		{"fd00:ec2::23", true, true},           // AWS EKS Pod Identity agent over IPv6
		{"fd20:ce::254", true, true},           // GCE metadata server over IPv6
		{"fd00:ec2::253", true, false},         // a ULA neighbour: LAN, not metadata
		{"168.63.129.16", true, true},          // Azure WireServer: a public address, denied as metadata
		{"64:ff9b::a83f:8110", true, true},     // NAT64 wrapping 168.63.129.16
		// ISATAP wrapping a metadata endpoint is refused with the gate off too, in
		// both interface-id spellings; a public wrap stays deliverable.
		{"2606:4700::5efe:169.254.169.254", true, true},
		{"2606:4700::200:5efe:169.254.169.254", true, true},
		{"2606:4700::5efe:168.63.129.16", true, true},
		{"2606:4700::5efe:8.8.8.8", false, false},
		{"168.63.129.17", false, false},  // its public neighbour stays deliverable
		{"192.0.0.192", true, true},      // Oracle Cloud metadata
		{"100.100.100.200", true, true},  // Alibaba Cloud metadata
		{"100.100.100.201", true, false}, // a CGNAT neighbour: private, not metadata
		{"fe80::1", true, false},
		{"::1", true, false},
		{"0.0.0.0", true, false},
		{"8.8.8.8", false, false},
		{"93.184.216.34", false, false},
		{"100.64.0.1", true, false},     // RFC 6598 CGNAT literal (net.IP.IsPrivate omits it)
		{"64:ff9b::a00:1", true, false}, // RFC 6052 NAT64 literal wrapping 10.0.0.1
		// WEB-433 H2: the RFC 8215 local-use NAT64 block is refused whole with the
		// gate off — the /96 and /64 layouts wrapping 169.254.169.254, and an
		// address in it that wraps nothing metadata-shaped.
		{"64:ff9b:1::a9fe:a9fe", true, true},
		{"64:ff9b:1:0:a9:fea9:fe00:0", true, true},
		{"64:ff9b:1::808:808", true, true},
		{"64:ff9b:2::a9fe:a9fe", false, false}, // just outside the /48: a public v6 neighbour
		{"203.0.113.10", true, false},          // TEST-NET-3: documentation space is not globally reachable
		{"192.31.196.1", false, false},         // AS112-v4 anycast: special-purpose but globally reachable (over-block guard)
	}
	for _, tc := range cases {
		ip := net.ParseIP(tc.literal)
		if ip == nil {
			t.Fatalf("test literal %q does not parse", tc.literal)
		}
		if got := isPrivateIP(ip); got != tc.private {
			t.Errorf("isPrivateIP(%q) = %v, want %v", tc.literal, got, tc.private)
		}
		if got := isMetadataIP(ip); got != tc.metadata {
			t.Errorf("isMetadataIP(%q) = %v, want %v", tc.literal, got, tc.metadata)
		}
	}
}

// TestWebhookDeliveryBlocksHostnameResolvingToPrivate proves the resolve-and-check
// denylist: with the gate ON, a HOSTNAME (not an IP literal) that resolves to a
// private/loopback address is refused before any request reaches the server, and
// the log records the reason + host only — never the resolved IP.
func TestWebhookDeliveryBlocksHostnameResolvingToPrivate(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	const hostname = "attacker.example"
	target := hostnameTargetFor(t, server.URL, hostname)
	// The hostname resolves to the loopback server IP — the trivial bypass the gate
	// must now catch even though the target is expressed as a name.
	deliverer := newWebhookDelivererWithResolver(true, permissiveWebhookPolicy(), resolverFor(hostname, "127.0.0.1"))

	output := captureLogOutput(t, func() {
		if err := deliverer.Deliver(context.Background(), target, samplePayload()); err == nil {
			t.Fatal("expected hostname resolving to a private address to be refused when gated on")
		}
	})
	if hits.Load() != 0 {
		t.Fatalf("gated delivery reached the server %d time(s); the dial was not blocked", hits.Load())
	}
	if !strings.Contains(output, "reason=private_address_blocked") {
		t.Fatalf("expected private_address_blocked reason, got: %q", output)
	}
	if !strings.Contains(output, "host="+hostname) {
		t.Fatalf("expected host=%s in log, got: %q", hostname, output)
	}
	if strings.Contains(output, "127.0.0.1") {
		t.Fatalf("log leaked the resolved IP: %q", output)
	}
}

// TestWebhookDeliveryAllowsHostnameResolvingToPublic proves the gate does not
// over-block: with the gate ON, a hostname resolving to a globally reachable
// address passes the private-address guard and fails later only on the dial
// itself (nothing listens on the sentinel).
//
// The verdict is read from the LOG, not from errors.Is: Deliver deliberately
// returns a host-only, non-wrapping error so the URL cannot leak through an error
// chain, so errors.Is(err, errWebhookPrivateAddress) is false for a blocked
// target too — this assertion used to be unable to fail.
func TestWebhookDeliveryAllowsHostnameResolvingToPublic(t *testing.T) {
	const hostname = "ntfy.example.io"
	deliverer := newWebhookDelivererWithResolver(true, permissiveWebhookPolicy(), resolverFor(hostname, webhookExternalSentinelIP))
	target := "http://" + hostname + "/hook"

	// A short deadline so the dial to the unanswered sentinel aborts quickly
	// instead of waiting the full 10s envelope.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	output := captureLogOutput(t, func() {
		if err := deliverer.Deliver(ctx, target, samplePayload()); err == nil {
			t.Fatal("expected the unanswered public target to fail the dial")
		}
	})
	if strings.Contains(output, "reason=private_address_blocked") {
		t.Fatalf("public-resolving hostname was wrongly blocked as private: %q", output)
	}
}

// TestWebhookDeliveryBlocksMixedPublicPrivateAnswer proves the any-record rule /
// DNS-rebinding defense: if a resolver returns a public AND a private address for
// the same hostname, the whole target is refused before any dial.
func TestWebhookDeliveryBlocksMixedPublicPrivateAnswer(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	const hostname = "rebind.example"
	target := hostnameTargetFor(t, server.URL, hostname)
	// Public first, then the loopback server IP: the guard must reject on the private
	// record regardless of order and never reach the server.
	deliverer := newWebhookDelivererWithResolver(true, permissiveWebhookPolicy(), resolverFor(hostname, webhookExternalSentinelIP, "127.0.0.1"))

	err := deliverer.Deliver(context.Background(), target, samplePayload())
	if err == nil {
		t.Fatal("expected a mixed public/private answer to be refused when gated on")
	}
	if hits.Load() != 0 {
		t.Fatalf("mixed-answer delivery reached the server %d time(s)", hits.Load())
	}
}

// TestWebhookDeliveryBlocksHostnameResolvingToCarrierRanges proves the
// resolve-and-check denylist also covers the two ranges Go's stdlib classifiers
// miss: RFC 6598 CGNAT (100.64.0.0/10, which net.IP.IsPrivate omits) and the RFC
// 6052 NAT64 well-known prefix (64:ff9b::/96) wrapping a private IPv4. With the
// gate ON, a HOSTNAME resolving to either is refused before any destination is
// contacted — reason=private_address_blocked is logged ONLY when the guarded
// dialer returns errWebhookPrivateAddress from its pre-dial check, so that reason
// proves no dial happened — and the log records the reason + host only, never the
// resolved IP. Non-vacuous: against a classifier omitting these ranges the guard
// would pass them and the logged reason would be transport_error.
func TestWebhookDeliveryBlocksHostnameResolvingToCarrierRanges(t *testing.T) {
	cases := map[string]string{
		"cgnat_rfc6598": "100.64.0.1",     // carrier-grade NAT space
		"nat64_rfc6052": "64:ff9b::a00:1", // NAT64 wrapping 10.0.0.1
	}
	for name, resolvedIP := range cases {
		t.Run(name, func(t *testing.T) {
			const hostname = "carrier.example"
			target := "http://" + hostname + "/hook"
			deliverer := newWebhookDelivererWithResolver(true, permissiveWebhookPolicy(), resolverFor(hostname, resolvedIP))

			// A short deadline bounds the regression path only: a classifier that
			// missed the range would fall through to a real dial of the unroutable
			// IP. The fixed classifier refuses before any dial, so this never waits.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			output := captureLogOutput(t, func() {
				if err := deliverer.Deliver(ctx, target, samplePayload()); err == nil {
					t.Fatalf("expected hostname resolving to %s to be refused when gated on", resolvedIP)
				}
			})
			if !strings.Contains(output, "reason=private_address_blocked") {
				t.Fatalf("expected private_address_blocked (guard fired before any dial), got: %q", output)
			}
			if !strings.Contains(output, "host="+hostname) {
				t.Fatalf("expected host=%s in log, got: %q", hostname, output)
			}
			if strings.Contains(output, resolvedIP) {
				t.Fatalf("log leaked the resolved IP %q: %q", resolvedIP, output)
			}
		})
	}
}

// TestWebhookDeliveryBlocksHostnameResolvingToSpecialPurposeRanges is the
// delivery-level half of the registry widening: the ranges below used to reach
// the dialer with the gate ON, because the classifier only knew the ranges
// somebody had reported. reason=private_address_blocked is logged ONLY when the
// guarded dialer refuses before dialing, so that reason proves no packet left;
// against the old classifier each case fell through to a real dial and logged
// transport_error instead.
//
// TestIsPrivateIPWalksTheSpecialPurposeRegistries covers the whole registry at
// the classifier; these four are the ones an operator can actually be pointed at.
func TestWebhookDeliveryBlocksHostnameResolvingToSpecialPurposeRanges(t *testing.T) {
	cases := map[string]string{
		"benchmarking_rfc2544":         "198.18.0.1",
		"protocol_assignments_rfc6890": "192.0.0.1",
		"reserved_rfc1112":             "240.0.0.1",
		"documentation_rfc5737":        "203.0.113.10",
	}
	for name, resolvedIP := range cases {
		t.Run(name, func(t *testing.T) {
			const hostname = "special.example"
			target := "http://" + hostname + "/hook"
			deliverer := newWebhookDelivererWithResolver(true, permissiveWebhookPolicy(), resolverFor(hostname, resolvedIP))

			// A short deadline bounds the regression path only: a classifier missing
			// the range would fall through to a real dial. The fixed one never dials.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			output := captureLogOutput(t, func() {
				if err := deliverer.Deliver(ctx, target, samplePayload()); err == nil {
					t.Fatalf("expected hostname resolving to %s to be refused when gated on", resolvedIP)
				}
			})
			if !strings.Contains(output, "reason=private_address_blocked") {
				t.Fatalf("expected private_address_blocked (guard fired before any dial), got: %q", output)
			}
			if strings.Contains(output, resolvedIP) {
				t.Fatalf("log leaked the resolved IP %q: %q", resolvedIP, output)
			}
		})
	}
}

// TestIsPrivateIP pins the core address classifier shared by the literal
// pre-check and the guarded dialer.
func TestIsPrivateIP(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1":    true,
		"10.0.0.5":     true,
		"192.168.1.10": true,
		"172.16.0.1":   true,
		"169.254.0.1":  true, // link-local unicast
		// The cloud instance-metadata address, the single most valuable target an
		// SSRF reaches for. Covered by IsLinkLocalUnicast() above, pinned by name so
		// a future narrowing of that check is named rather than merely counted.
		"169.254.169.254": true,
		"224.0.0.1":       true, // link-local multicast
		// IPv4-mapped IPv6 loopback: the control for embeddedIPv4s' To4() != nil
		// early return, which leaves this form to the terminal checks rather than
		// decoding it (its prefix ::ffff:0:0/96 is NOT the IPv4-translated one).
		"::ffff:127.0.0.1": true,
		"::1":              true,
		"fe80::1":          true, // IPv6 link-local
		"fc00::1":          true, // IPv6 ULA (private)
		"0.0.0.0":          true, // unspecified
		"::":               true, // IPv6 unspecified
		"8.8.8.8":          false,
		"2606:4700::1":     false, // public IPv6
		// The IANA special-purpose registries decide the rest; the walk over every
		// entry is TestIsPrivateIPWalksTheSpecialPurposeRegistries. Two samples stay
		// here so this map's own picture is not misleading: documentation space is
		// refused, globally reachable special-purpose space is not.
		"192.0.2.1":    true,  // TEST-NET-1 (RFC 5737), not globally reachable
		"192.31.196.1": false, // AS112-v4 anycast (RFC 7535), globally reachable
		// RFC 6598 CGNAT (100.64.0.0/10): internal/carrier space that Go's
		// net.IP.IsPrivate() omits, so the gate must still block it — with the /10
		// boundaries staying public to guard against over-block.
		"100.64.0.1":      true,
		"100.127.255.255": true,
		"100.63.255.255":  false, // just below the /10
		"100.128.0.0":     false, // just above the /10
		// RFC 6052 NAT64 well-known prefix (64:ff9b::/96): classified by the
		// embedded IPv4 (last 4 bytes). A wrapped private / CGNAT v4 is blocked; a
		// wrapped PUBLIC v4 stays allowed (it routes to the public internet).
		"64:ff9b::a00:1":   true,  // wraps 10.0.0.1
		"64:ff9b::6440:1":  true,  // wraps 100.64.0.1 (CGNAT)
		"64:ff9b::808:808": false, // wraps 8.8.8.8 (public)
		// The remaining IPv6-embeds-IPv4 transition forms, each classified by what it
		// wraps exactly as NAT64 is (GHSA-hg2x-v5cc-m384 reported the first two; the
		// rest were found while measuring that report). A wrapper around a PUBLIC v4
		// stays allowed in every form, so these are not blanket prefix blocks.
		"2002:7f00:1::":      true,  // 6to4 (RFC 3056) wrapping 127.0.0.1
		"2002:a00:1::":       true,  // 6to4 wrapping 10.0.0.1
		"2002:a9fe:a9fe::":   true,  // 6to4 wrapping 169.254.169.254 (link-local metadata)
		"2002:808:808::":     false, // 6to4 wrapping 8.8.8.8 stays allowed
		"::10.0.0.1":         true,  // IPv4-compatible (RFC 4291, deprecated)
		"::127.0.0.1":        true,  // IPv4-compatible wrapping loopback
		"::8.8.8.8":          false, // IPv4-compatible wrapping a public v4
		"::ffff:0:127.0.0.1": true,  // IPv4-translated (RFC 2765 SIIT, ::ffff:0:0:0/96)
		"::ffff:0:8.8.8.8":   false, // same form, public v4
		// Teredo (RFC 4380) embeds TWO v4 addresses. Each half is pinned alone, or a
		// classifier that decoded only one of them would still pass this map.
		"2001:0:a00:1:0:0:f5ff:fffe":   true, // server v4 = 10.0.0.1
		"2001:0:808:808:0:0:f5ff:fffe": true, // public server, client ^0x0afffffe = 10.0.0.1
		// Server 65.54.227.120, client 8.8.8.8 (stored inverted as f7f7:f7f7). The
		// textbook example ends 3fff:fdd2 — client 192.0.2.45, documentation space —
		// which is now refused, so it can no longer stand for "both halves public".
		"2001:0:4136:e378:8000:63bf:f7f7:f7f7": false, // both halves public
		// ISATAP (RFC 5214): any /64 prefix, interface id 0000:5efe:a.b.c.d, or
		// 0200:5efe:a.b.c.d when the wrapped v4 is globally unique (u/l bit set).
		// Classified by the wrapped v4; a neighbouring interface id is not ISATAP.
		"2606:4700::5efe:10.0.0.1":     true,  // global prefix, wraps 10.0.0.1
		"2606:4700::200:5efe:10.0.0.1": true,  // u/l-bit variant, wraps 10.0.0.1
		"2606:4700::5efe:127.0.0.1":    true,  // wraps loopback
		"2606:4700::5efe:8.8.8.8":      false, // wraps a public v4, stays allowed
		"2606:4700::200:5efe:8.8.8.8":  false, // u/l-bit variant, public
		"2606:4700:1:2:0:5efe:a00:1":   true,  // another /64, wraps 10.0.0.1
		"2606:4700::5efd:10.0.0.1":     false, // one bit off the marker: not ISATAP
		"2606:4700::100:5efe:10.0.0.1": false, // other bit set in the first group: not ISATAP
		// The ISATAP identifier is recognised under ANY prefix, including one that is
		// itself a transition form wrapping a PUBLIC v4: the ISATAP-wrapped 10.0.0.1
		// must still refuse, so a decode keyed on the prefix would let these through.
		// The Teredo row wraps 192.168.0.1: its inverted client half is the public
		// 63.87.255.254, where 10.0.0.1 would invert into the blocked 240.0.0.0/4.
		"2002:808:808:0:0:5efe:a00:1":  true, // 6to4 prefix (8.8.8.8) + ISATAP id (10.0.0.1)
		"2001:0:808:808:0:5efe:c0a8:1": true, // Teredo prefix (both halves public) + ISATAP id (192.168.0.1)
		// Each byte of the identifier is load-bearing: a row per byte, wrapping a
		// private v4 so a check that dropped that byte would read the address as
		// ISATAP and refuse it.
		"2606:4700:0:0:1:5efe:a00:1":   false, // byte 9 != 0
		"2606:4700:0:0:0:5afe:a00:1":   false, // byte 10 != 0x5e
		"2606:4700:0:0:0:5eff:a00:1":   false, // byte 11 != 0xfe
		"2606:4700:0:0:400:5efe:a00:1": false, // byte 8 carries a bit other than u/l
		// Ranges that are internal without wrapping anything, each with the boundary
		// just outside it pinned so the fix cannot widen into an over-block.
		"fec0::1":            true,  // deprecated IPv6 site-local (RFC 3879)
		"feff:ffff::1":       true,  // top of fec0::/10
		"fe7f:ffff::1":       false, // just below fec0::/10, and not link-local
		"0.1.2.3":            true,  // RFC 1122 "this network", beyond the unspecified address
		"0.255.255.255":      true,  // top of 0.0.0.0/8
		"1.0.0.1":            false, // just above 0.0.0.0/8
		"64:ff9b:1::a00:1":   true,  // RFC 8215 local-use NAT64, private wholesale
		"64:ff9b:1::808:808": true,  // ... including a public-looking wrap: the BLOCK is local-use
		"64:ff9b:2::808:808": false, // just outside the /48
		// TEST-NET-3 is refused with the other documentation prefixes; the suite's
		// external sentinel is now a globally reachable address (see
		// webhookExternalSentinelIP).
		"203.0.113.10": true,
	}
	for literal, want := range cases {
		ip := net.ParseIP(literal)
		if ip == nil {
			t.Fatalf("test setup: %q did not parse as an IP", literal)
		}
		if got := isPrivateIP(ip); got != want {
			t.Errorf("isPrivateIP(%q) = %v, want %v", literal, got, want)
		}
	}
}

// stubDial is an injectable dialFunc: it records the address it was asked to dial
// and returns a canned conn/error, so guardedDialContext's dial-result branches
// are exercised without a real socket to a non-loopback host.
type stubDial struct {
	lastAddr string
	calls    int
	conn     net.Conn
	err      error
}

func (s *stubDial) dial(_ context.Context, _, addr string) (net.Conn, error) {
	s.calls++
	s.lastAddr = addr
	return s.conn, s.err
}

// TestGuardedDialContext exercises every branch of the resolve-and-check dialer
// directly through injected seams (no live DNS, no routable socket): IP-literal
// vs resolved host, resolver error, empty answer, private rejection, and the dial
// success/failure and malformed-address paths.
func TestGuardedDialContext(t *testing.T) {
	ctx := context.Background()

	t.Run("public literal dials and returns the conn", func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = client.Close() }()
		defer func() { _ = server.Close() }()
		stub := &stubDial{conn: client}
		dialFn := guardedDialContext(stub.dial, fakeResolver{}, isPrivateIP)

		conn, err := dialFn(ctx, "tcp", "8.8.8.8:443")
		if err != nil {
			t.Fatalf("expected a public literal to dial, got %v", err)
		}
		if conn != client {
			t.Fatal("guarded dialer did not return the dialed conn")
		}
		if stub.lastAddr != "8.8.8.8:443" {
			t.Fatalf("dialed the wrong address: %q", stub.lastAddr)
		}
	})

	t.Run("private literal is refused before dialing", func(t *testing.T) {
		stub := &stubDial{}
		dialFn := guardedDialContext(stub.dial, fakeResolver{}, isPrivateIP)

		_, err := dialFn(ctx, "tcp", "127.0.0.1:443")
		if !errors.Is(err, errWebhookPrivateAddress) {
			t.Fatalf("expected private-address refusal, got %v", err)
		}
		if stub.calls != 0 {
			t.Fatal("a private literal must not reach the dial")
		}
	})

	t.Run("resolved public host dials the validated IP", func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = client.Close() }()
		defer func() { _ = server.Close() }()
		stub := &stubDial{conn: client}
		dialFn := guardedDialContext(stub.dial, resolverFor("ntfy.example.io", "8.8.8.8"), isPrivateIP)

		if _, err := dialFn(ctx, "tcp", "ntfy.example.io:443"); err != nil {
			t.Fatalf("expected resolved public host to dial, got %v", err)
		}
		if stub.lastAddr != "8.8.8.8:443" {
			t.Fatalf("expected the resolved IP to be dialed, got %q", stub.lastAddr)
		}
	})

	t.Run("dual-stack answer dials IPv4 first", func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = client.Close() }()
		defer func() { _ = server.Close() }()
		stub := &stubDial{conn: client}
		dialFn := guardedDialContext(stub.dial, resolverFor("ntfy.example.io", "2001:4860:4860::8888", "8.8.8.8"), isMetadataIP)

		if _, err := dialFn(ctx, "tcp", "ntfy.example.io:443"); err != nil {
			t.Fatalf("expected the dual-stack host to dial, got %v", err)
		}
		if stub.calls != 1 || stub.lastAddr != "8.8.8.8:443" {
			t.Fatalf("expected one dial to the IPv4 record, got %d dial(s), last %q", stub.calls, stub.lastAddr)
		}
	})

	t.Run("failed IPv4 falls back to IPv6 within a split budget", func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = client.Close() }()
		defer func() { _ = server.Close() }()
		var dialed []string
		var budgets []time.Duration
		dial := func(attemptCtx context.Context, _ string, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			deadline, ok := attemptCtx.Deadline()
			if !ok {
				t.Fatal("each dial attempt must carry its own deadline")
			}
			budgets = append(budgets, time.Until(deadline))
			if addr == "8.8.8.8:443" {
				return nil, errors.New("connect: no route to host")
			}
			return client, nil
		}
		dialFn := guardedDialContext(dial, resolverFor("ntfy.example.io", "2001:4860:4860::8888", "8.8.8.8"), isMetadataIP)

		if _, err := dialFn(ctx, "tcp", "ntfy.example.io:443"); err != nil {
			t.Fatalf("expected the IPv6 record to connect after the IPv4 one failed, got %v", err)
		}
		if len(dialed) != 2 || dialed[0] != "8.8.8.8:443" || dialed[1] != "[2001:4860:4860::8888]:443" {
			t.Fatalf("expected IPv4 then IPv6, got %v", dialed)
		}
		if budgets[0] > webhookPhaseTimeout/2 {
			t.Fatalf("the first of two attempts must get at most half the phase budget, got %v", budgets[0])
		}
	})

	t.Run("resolver error propagates without dialing", func(t *testing.T) {
		stub := &stubDial{}
		dialFn := guardedDialContext(stub.dial, fakeResolver{}, isPrivateIP) // empty map → unknown host errors

		if _, err := dialFn(ctx, "tcp", "unknown.example:443"); err == nil {
			t.Fatal("expected the resolver error to surface")
		}
		if stub.calls != 0 {
			t.Fatal("a resolver failure must not reach the dial")
		}
	})

	t.Run("empty resolver answer is refused", func(t *testing.T) {
		stub := &stubDial{}
		dialFn := guardedDialContext(stub.dial, resolverFor("empty.example"), isPrivateIP) // no IPs

		if _, err := dialFn(ctx, "tcp", "empty.example:443"); err == nil {
			t.Fatal("expected an empty answer to be refused")
		}
		if stub.calls != 0 {
			t.Fatal("an empty answer must not reach the dial")
		}
	})

	t.Run("dial failure surfaces the dial error", func(t *testing.T) {
		wantErr := errors.New("connection refused")
		stub := &stubDial{err: wantErr}
		dialFn := guardedDialContext(stub.dial, fakeResolver{}, isPrivateIP)

		if _, err := dialFn(ctx, "tcp", "8.8.8.8:443"); !errors.Is(err, wantErr) {
			t.Fatalf("expected the dial error to surface, got %v", err)
		}
	})

	t.Run("malformed address surfaces the split error", func(t *testing.T) {
		stub := &stubDial{}
		dialFn := guardedDialContext(stub.dial, fakeResolver{}, isPrivateIP)

		if _, err := dialFn(ctx, "tcp", "no-port-here"); err == nil {
			t.Fatal("expected SplitHostPort to reject a portless address")
		}
		if stub.calls != 0 {
			t.Fatal("a malformed address must not reach the dial")
		}
	})
}

// TestWebhookDeliveryGateOffGuardsHostnameForMetadataOnly pins the gate-off path:
// WEBHOOK_BLOCK_PRIVATE_ADDRESSES off still installs the resolve-and-check dialer,
// in metadata-only mode. A hostname resolving to a LAN address (the loopback test
// server stands in for it) is delivered through the validated IP; a hostname
// resolving to the metadata endpoint is refused before any dial. Both go through
// the injected resolver, so a gate-off path that fell back to the stock dialer
// would resolve "lan.example" through real DNS and fail the first half.
func TestWebhookDeliveryGateOffGuardsHostnameForMetadataOnly(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	const lanHost = "lan.example"
	deliverer := newWebhookDelivererWithResolver(false, permissiveWebhookPolicy(), resolverFor(lanHost, "127.0.0.1"))
	if err := deliverer.Deliver(context.Background(), hostnameTargetFor(t, server.URL, lanHost), samplePayload()); err != nil {
		t.Fatalf("gate-off delivery to a LAN hostname must succeed, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly one delivery to the LAN hostname, got %d", hits.Load())
	}

	const metadataHost = "metadata.example"
	rebinding := newWebhookDelivererWithResolver(false, permissiveWebhookPolicy(), resolverFor(metadataHost, webhookExternalSentinelIP, "169.254.169.254"))
	output := captureLogOutput(t, func() {
		if err := rebinding.Deliver(context.Background(), hostnameTargetFor(t, server.URL, metadataHost), samplePayload()); err == nil {
			t.Fatal("gate-off delivery to a hostname with a metadata record must be refused")
		}
	})
	if hits.Load() != 1 {
		t.Fatalf("metadata-resolving delivery reached the server; hits=%d", hits.Load())
	}
	if !strings.Contains(output, "reason=private_address_blocked") {
		t.Fatalf("expected private_address_blocked reason, got: %q", output)
	}
	if strings.Contains(output, "169.254.169.254") {
		t.Fatalf("log leaked the resolved IP: %q", output)
	}
}

// TestWebhookDeliveryRefusesAzureWireServerInEveryMode pins OVW-025: 168.63.129.16
// is a public address, so only the metadata denylist refuses it — with the
// private-address gate on as well as off.
func TestWebhookDeliveryRefusesAzureWireServerInEveryMode(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	const wireServerHost = "wireserver.example"
	for _, gate := range []bool{true, false} {
		deliverer := newWebhookDelivererWithResolver(gate, permissiveWebhookPolicy(), resolverFor(wireServerHost, "168.63.129.16"))
		output := captureLogOutput(t, func() {
			if err := deliverer.Deliver(context.Background(), hostnameTargetFor(t, server.URL, wireServerHost), samplePayload()); err == nil {
				t.Fatalf("gate=%v: delivery to a hostname resolving to Azure WireServer must be refused", gate)
			}
		})
		if !strings.Contains(output, "reason=private_address_blocked") {
			t.Fatalf("gate=%v: expected private_address_blocked reason, got: %q", gate, output)
		}
		if !WebhookHostRefusedByAddressPolicy("168.63.129.16", gate) {
			t.Fatalf("gate=%v: the settings ledger must report the WireServer literal as refused", gate)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("a WireServer-resolving delivery reached the server; hits=%d", hits.Load())
	}
}

// TestWebhookDeliveryURLParseFailure covers the unparseable-URL branch: a control
// character in the URL makes url.Parse fail, and the error must not echo the URL.
func TestWebhookDeliveryURLParseFailure(t *testing.T) {
	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	output := captureLogOutput(t, func() {
		if err := deliverer.Deliver(context.Background(), "http://exa\x7fmple.test/\x00secret", samplePayload()); err == nil {
			t.Fatal("expected parse failure, got nil")
		}
	})
	if strings.Contains(output, "secret") {
		t.Fatalf("parse-failure log leaked URL content: %q", output)
	}
}

// captureDelivery is the shared recorder for the ntfy-format tests: one
// request's method, path, headers, and body, snapshotted under the handler.
type captureDelivery struct {
	method string
	path   string
	title  string
	tags   string
	ctype  string
	body   string
}

// TestWebhookDeliveryNtfyFormatSendsNativeEnvelope pins the ?format=ntfy
// opt-in: the request must carry the title and tag as ntfy headers, a
// text/plain body of message + blank line + disclaimer, and still POST to the
// exact URL the owner configured (query param riding along untouched).
func TestWebhookDeliveryNtfyFormatSendsNativeEnvelope(t *testing.T) {
	payload := samplePayload()
	var captured captureDelivery
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		bodyBytes, _ := io.ReadAll(request.Body)
		captured = captureDelivery{
			method: request.Method,
			path:   request.URL.RequestURI(),
			title:  request.Header.Get("X-Title"),
			tags:   request.Header.Get("X-Tags"),
			ctype:  request.Header.Get("Content-Type"),
			body:   string(bodyBytes),
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	if err := deliverer.Deliver(context.Background(), server.URL+"/ovumcy?auth=tok&format=ntfy", payload); err != nil {
		t.Fatalf("ntfy-format delivery must succeed on 2xx, got %v", err)
	}
	if captured.method != http.MethodPost {
		t.Fatalf("expected POST, got %s", captured.method)
	}
	if captured.path != "/ovumcy?auth=tok&format=ntfy" {
		t.Fatalf("ntfy-format must keep the owner URL (params and order) untouched, got %q", captured.path)
	}
	if captured.title != payload.Title {
		t.Fatalf("X-Title must carry the payload title %q, got %q", payload.Title, captured.title)
	}
	if captured.tags != "drop_of_blood" {
		t.Fatalf("period reminder must tag drop_of_blood, got %q", captured.tags)
	}
	if captured.ctype != "text/plain" {
		t.Fatalf("ntfy-format body must be text/plain, got %q", captured.ctype)
	}
	expectedBody := payload.Message + "\n\n" + payload.Disclaimer
	if captured.body != expectedBody {
		t.Fatalf("ntfy-format body must be message + blank line + disclaimer:\n want %q\n got  %q", expectedBody, captured.body)
	}
}

// TestWebhookDeliveryNtfyFormatEncodesNonASCIITitle pins that a localized
// title leaves as an RFC 2047 encoded word rather than raw UTF-8 header bytes,
// and that it decodes back to the exact title ntfy should display.
func TestWebhookDeliveryNtfyFormatEncodesNonASCIITitle(t *testing.T) {
	payload := samplePayload()
	payload.Title = "Напоминание о менструации"
	var rawTitle string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		rawTitle = request.Header.Get("X-Title")
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if err := NewWebhookDeliverer(false, permissiveWebhookPolicy()).Deliver(context.Background(), server.URL+"/t?format=ntfy", payload); err != nil {
		t.Fatalf("ntfy-format delivery must succeed on 2xx, got %v", err)
	}
	for index := range len(rawTitle) {
		if rawTitle[index] >= 0x80 {
			t.Fatalf("X-Title must be ASCII on the wire, got %q", rawTitle)
		}
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(rawTitle)
	if err != nil {
		t.Fatalf("X-Title %q is not a decodable RFC 2047 header: %v", rawTitle, err)
	}
	if decoded != payload.Title {
		t.Fatalf("X-Title must decode to %q, got %q", payload.Title, decoded)
	}
}

// TestWebhookDeliveryNtfyFormatOvulationTag pins the ovulation-kind tag branch
// of ntfyTagsForReminderType (and, through the table's default row, that an
// unknown kind falls back to the period tag rather than an empty header).
func TestWebhookDeliveryNtfyFormatOvulationTag(t *testing.T) {
	cases := []struct {
		name         string
		reminderType string
		expectedTag  string
	}{
		{"ovulation maps to sparkles", DueReminderTypeOvulation, "sparkles"},
		{"period maps to drop_of_blood", DueReminderTypePeriod, "drop_of_blood"},
		{"unknown kind falls back to drop_of_blood", "fertility-window", "drop_of_blood"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := ntfyTagsForReminderType(testCase.reminderType); got != testCase.expectedTag {
				t.Fatalf("ntfyTagsForReminderType(%q) = %q, want %q", testCase.reminderType, got, testCase.expectedTag)
			}
		})
	}
}

// TestWebhookDeliveryUnrelatedQueryParamsKeepJSONEnvelope pins the default:
// query parameters that are NOT format=ntfy (a token param, or an explicit
// format=json) must leave the generic JSON envelope — and its Content-Type —
// byte-for-byte in place, so no existing consumer changes behavior.
func TestWebhookDeliveryUnrelatedQueryParamsKeepJSONEnvelope(t *testing.T) {
	for _, target := range []string{
		"/hook?auth=tok",
		"/hook?format=json",
		"/hook?format=ntfyish",
	} {
		var gotTitle, gotTags, gotCtype string
		var gotBody []byte
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			gotTitle = request.Header.Get("X-Title")
			gotTags = request.Header.Get("X-Tags")
			gotCtype = request.Header.Get("Content-Type")
			gotBody, _ = io.ReadAll(request.Body)
			writer.WriteHeader(http.StatusOK)
		}))
		deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
		if err := deliverer.Deliver(context.Background(), server.URL+target, samplePayload()); err != nil {
			t.Fatalf("default-format delivery to %q must succeed, got %v", target, err)
		}
		server.Close()
		if gotTitle != "" || gotTags != "" {
			t.Fatalf("%q must not set ntfy headers, got title=%q tags=%q", target, gotTitle, gotTags)
		}
		if gotCtype != "application/json" {
			t.Fatalf("%q must stay application/json, got %q", target, gotCtype)
		}
		var decoded WebhookPayload
		if err := json.Unmarshal(gotBody, &decoded); err != nil {
			t.Fatalf("%q body must remain the JSON envelope: %v", target, err)
		}
		if decoded.Disclaimer == "" {
			t.Fatalf("%q JSON envelope lost the mandatory disclaimer", target)
		}
	}
}

// TestWebhookDeliveryNtfyFormatSkipsUnsafeTitleHeader pins headerSafeValue's
// degradation: a title carrying a control character must be dropped from
// X-Title (the request would otherwise fail to write at the transport layer)
// while the delivery itself still succeeds with the plain-text body.
func TestWebhookDeliveryNtfyFormatSkipsUnsafeTitleHeader(t *testing.T) {
	payload := samplePayload()
	payload.Title = "Broken\n title"
	var gotTitle, gotContentType string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		gotTitle = request.Header.Get("X-Title")
		gotContentType = request.Header.Get("Content-Type")
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	deliverer := NewWebhookDeliverer(false, permissiveWebhookPolicy())
	if err := deliverer.Deliver(context.Background(), server.URL+"/t?format=ntfy", payload); err != nil {
		t.Fatalf("delivery must succeed without the unsafe title header, got %v", err)
	}
	if gotContentType != "text/plain" {
		t.Fatalf("expected the ntfy plain-text delivery, got Content-Type %q", gotContentType)
	}
	if gotTitle != "" {
		t.Fatalf("unsafe title must be dropped from X-Title, got %q", gotTitle)
	}
}
