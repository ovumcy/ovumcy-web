package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Webhook outbound delivery (issue #124, slice 3). This file owns the SINGLE
// egress point for owner-configured webhook reminders. It is security-critical:
// the URL it POSTs to is fully owner-controlled (self-hosted ntfy/Gotify/Apprise
// commonly live on the LAN), so the request envelope is hardened rather than the
// destination blocked.
//
// Envelope hardening (all mandatory, none configurable away):
//
//   - Hard total timeout via context.WithTimeout plus a matching client Timeout,
//     so a slow or hung endpoint cannot stall the notify pass; underneath it each
//     phase — dial, TLS handshake, response headers — carries its own smaller
//     budget so none can eat the whole of it. The connection itself carries the
//     same deadline: net/http hands a 101 answer's connection over to the caller
//     and from then on neither of the two ends a read on it.
//   - DisableKeepAlives: each delivery is a one-shot connection; we never pool to
//     an owner-controlled host.
//   - ZERO redirects: CheckRedirect always returns an error, so a 3xx response
//     cannot steer the request (or its body) to a second, unvalidated origin
//     after the scheme/host check passed (SSRF-via-redirect).
//   - Response body capped by io.LimitReader: we only need the status code, so we
//     read at most a few KB and discard the rest — a hostile endpoint cannot make
//     us buffer an unbounded body.
//   - Scheme allowlist http/https ONLY, re-checked here even though slice-1
//     save-time validation already enforced it (defence in depth: the decrypt
//     path or a direct DB edit could in principle yield another scheme).
//
// No-secret-in-transport/logs invariant: the webhook URL may embed an ntfy bearer
// token in its userinfo or query, so this file logs the HOSTNAME ONLY (never the
// full URL, path, query, or userinfo) and never logs the request/response body.

const (
	// webhookDeliveryTimeout is the hard total budget for one delivery: DNS +
	// connect + TLS + request + reading the (capped) response. It bounds how long
	// a single unresponsive owner endpoint can hold one place of the notify pass
	// (notifyPassConcurrency).
	webhookDeliveryTimeout = 10 * time.Second
	// webhookResponseReadLimit caps how many bytes of the response body we read.
	// We only need the status code; anything beyond this is drained-and-ignored so
	// a hostile endpoint cannot make us buffer an unbounded body.
	webhookResponseReadLimit = 8 * 1024
	// webhookResponseHeaderLimit caps the response HEADER block, which is read
	// before the body limit above can apply and otherwise takes Go's 10 MiB
	// default. A webhook acknowledgement needs a status line and a handful of
	// headers; 16 KiB is generous for that and still bounded.
	webhookResponseHeaderLimit = 16 * 1024
	// webhookPhaseTimeout bounds the dial (DNS + TCP connect), the TLS handshake
	// and the wait for response headers individually. The total client budget still
	// applies on top; this stops one phase from spending all of it.
	webhookPhaseTimeout = 5 * time.Second
	// webhookUserAgent identifies our POSTs without revealing anything sensitive.
	webhookUserAgent = "ovumcy-webhook/1"
	// webhookFormatQueryParam is the URL query key that selects a delivery
	// format for one stored webhook URL. The opt-in lives in the URL itself —
	// already owner-controlled and encrypted at rest — so no settings column
	// or schema change is involved in choosing a format.
	webhookFormatQueryParam = "format"
	// webhookFormatNtfy is the value of the format query param that selects
	// ntfy-native plain-text delivery. ntfy renders a plain-body topic POST
	// verbatim as the notification, so the default JSON envelope otherwise
	// reaches the phone as a raw JSON blob.
	webhookFormatNtfy = "ntfy"
	// webhookNtfyTagsPeriod and webhookNtfyTagsOvulation are ntfy emoji
	// shortcodes used as the notification tag/icon per reminder kind. They are
	// cosmetic only: an unknown shortcode degrades to plain tag text in the
	// ntfy client, never to a failed delivery.
	webhookNtfyTagsPeriod    = "drop_of_blood"
	webhookNtfyTagsOvulation = "sparkles"
	webhookNtfyTagsCycleDay  = "calendar"
	webhookNtfyTagsTest      = "white_check_mark"
)

// ErrWebhookDeliveryURLScheme is returned when a decrypted URL does not use
// http/https at delivery time. It never embeds the URL so the value cannot leak
// into a log or error chain.
var ErrWebhookDeliveryURLScheme = errors.New("webhook delivery url scheme not allowed")

// errWebhookRedirect is returned by the delivery client's CheckRedirect to
// refuse ALL redirects. It is intentionally generic and carries no location.
var errWebhookRedirect = errors.New("webhook delivery refuses redirects")

// errWebhookPrivateAddress is returned by the guarded dialer when a target
// resolves to (or is) a denied address: any private/loopback/link-local/
// unspecified one with WEBHOOK_BLOCK_PRIVATE_ADDRESSES on, cloud metadata with
// it off. It surfaces from
// http.Client.Do wrapped in *url.Error; Deliver classifies it via errors.Is so
// the log reason stays stable. It carries no host or IP so it cannot leak one.
var errWebhookPrivateAddress = errors.New("webhook delivery refuses private address")

// ipResolver is the hostname-resolution seam. net.DefaultResolver satisfies it
// in production; tests inject a fake so no case depends on live DNS.
type ipResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// WebhookPayload is the transport-free notification body. It carries only what a
// reminder needs — a title, a message, and the MANDATORY medical-safety
// disclaimer — and never any secret (no webhook URL, token, SECRET_KEY, or
// recovery code) and no health specifics beyond the reminder type, estimated
// date, and lead days already summarized into Title/Message.
type WebhookPayload struct {
	// Title is a short reminder headline, owner-localized from the catalogue
	// (i18n keys webhook.reminder.{period,ovulation}.title).
	Title string `json:"title"`
	// Message is the human-readable reminder line (type + estimated date),
	// owner-localized from the catalogue (i18n keys
	// webhook.reminder.{period,ovulation}.message).
	Message string `json:"message"`
	// Disclaimer is the medical-safety qualifier, MANDATORY in every payload. It
	// is the owner-localized "estimates, not medical advice or a method of
	// contraception" string (i18n key medical.disclaimer). All three localized
	// fields resolve at ONE language — the owner's users.interface_language — so a
	// payload is never half in the owner's language and half in the server's.
	Disclaimer string `json:"disclaimer"`
	// Type is the machine-readable reminder kind (DueReminderType*), so a webhook
	// consumer can route on it without parsing Message.
	Type string `json:"type"`
	// EventDate is the estimated event's calendar day in RFC3339-less YYYY-MM-DD
	// form (owner-local). Minimized health specific: the date only, no cycle math.
	EventDate string `json:"event_date"`
	// EventDateEnd is the last day of the estimated range, in the same form, when
	// the app shows this event as a range rather than one day (EventDate is then
	// the range's first day). Absent for a single-date reminder.
	EventDateEnd string `json:"event_date_end,omitempty"`
	// LeadDays echoes the lead window that surfaced this reminder.
	LeadDays int `json:"lead_days"`
	// CycleDay is the cycle day a "cycle-day" reminder fires on (WEB-383), so a
	// consumer can route on it. Absent on every other kind, the held notice
	// included. The owner's rule label is never a field: it reaches Message only
	// for a rule whose send_label opt-in is on.
	CycleDay int `json:"cycle_day,omitempty"`
}

// WebhookDeliverer is the narrow delivery seam the notify service depends on. It
// is an interface so tests can substitute a capturing/failing stub and the
// notify service never reaches for a real socket.
type WebhookDeliverer interface {
	// Deliver POSTs payload to decryptedURL — as the JSON envelope, or as ntfy's
	// plain-text form when the URL carries format=ntfy — and reports success. Success
	// is a 2xx response; every other outcome (non-2xx, timeout, refused redirect,
	// bad scheme, transport error) is an error. One that wraps
	// ErrWebhookDeliveryUnconfirmed leaves open whether the receiver took the
	// message; every other one says it did not. It must never log the URL beyond
	// its hostname, and never the body.
	Deliver(ctx context.Context, decryptedURL string, payload WebhookPayload) error
}

// deniedAddress decides which resolved or literal addresses the delivery path
// refuses: isPrivateIP with the WEBHOOK_BLOCK_PRIVATE_ADDRESSES gate on,
// isMetadataIP with it off. There is no mode without a guard — cloud metadata
// is denied whatever the gate says, because no reminder consumer lives there and
// an owner who can reach it can read the host's credentials.
type deniedAddress = func(ip net.IP) bool

// webhookDeliveryClient checks both IP literals (fast pre-check in Deliver) and
// hostnames (resolve-and-check in the guarded dialer, which validates every
// resolved record and pins the dialed IP to close DNS-rebinding) against denied.
type webhookDeliveryClient struct {
	httpClient *http.Client
	denied     deniedAddress
	policy     WebhookURLPolicy
}

// NewWebhookDeliverer builds the hardened outbound client. blockPrivateAddresses
// is the resolved WEBHOOK_BLOCK_PRIVATE_ADDRESSES gate (on by default under open
// registration, see cmd/ovumcy resolveWebhookBlockPrivate); with it off the
// client still refuses cloud metadata.
func NewWebhookDeliverer(blockPrivateAddresses bool, policy WebhookURLPolicy) WebhookDeliverer {
	return newWebhookDelivererWithResolver(blockPrivateAddresses, policy, net.DefaultResolver)
}

// newWebhookDelivererWithResolver is the seam-injecting constructor: it lets a
// test supply a fake ipResolver so the resolve-and-check dialer can be exercised
// without live DNS. Production goes through NewWebhookDeliverer with
// net.DefaultResolver.
func newWebhookDelivererWithResolver(blockPrivateAddresses bool, policy WebhookURLPolicy, resolver ipResolver) *webhookDeliveryClient {
	denied := webhookDeniedAddress(blockPrivateAddresses)
	return &webhookDeliveryClient{
		httpClient: newWebhookHTTPClient(denied, resolver),
		denied:     denied,
		policy:     policy,
	}
}

// webhookDeniedAddress is the one mapping from the WEBHOOK_BLOCK_PRIVATE_ADDRESSES
// gate to the address classifier. The deliverer and the settings ledger both
// read it, so the page cannot report a policy the dialer does not apply.
func webhookDeniedAddress(blockPrivateAddresses bool) deniedAddress {
	if blockPrivateAddresses {
		return isPrivateIP
	}
	return isMetadataIP
}

// WebhookHostRefusedByAddressPolicy reports whether delivery to host is refused
// before any request leaves, judged without DNS: an IP literal the classifier
// denies, or — with the gate on — the name localhost, which resolves to
// loopback from the hosts file. Any other hostname is not resolved here, so a name that resolves to a
// denied address reads false: resolving it for a page view would tell an owner
// on an open instance which internal names exist.
func WebhookHostRefusedByAddressPolicy(host string, blockPrivateAddresses bool) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return webhookDeniedAddress(blockPrivateAddresses)(ip)
	}
	return blockPrivateAddresses && host == "localhost"
}

// newWebhookHTTPClient constructs the hardened *http.Client used for every
// delivery: bounded timeouts, no keep-alives, zero redirects, and the
// resolve-and-check DialContext refusing denied addresses.
//
// Transport.Proxy is deliberately nil: HTTPS_PROXY / HTTP_PROXY are ignored. A
// proxied request dials the proxy, not the target, so the dial guard would vet
// the proxy's address and let the proxy reach whatever the owner named.
// Deliveries behind an egress-only proxy are unsupported (docs/notifications.md).
func newWebhookHTTPClient(denied deniedAddress, resolver ipResolver) *http.Client {
	// The dial (DNS + TCP connect) is a phase like the two below, not the whole
	// budget: at webhookDeliveryTimeout a single hung connect consumed all 10s and
	// left the handshake and the header wait nothing, which is exactly what the
	// per-phase comment further down claims cannot happen. The total stays bounded
	// by the client Timeout and the request context regardless.
	baseDialer := &net.Dialer{Timeout: webhookPhaseTimeout}
	return &http.Client{
		Timeout: webhookDeliveryTimeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext:       guardedDialContext(baseDialer.DialContext, resolver, denied),
			// The response body is capped at webhookResponseReadLimit, but headers
			// are read before any of that and default to Go's 10 MiB — three orders
			// of magnitude past anything a webhook acknowledgement needs, and read
			// from an owner-controlled endpoint. Bound them to match the envelope.
			MaxResponseHeaderBytes: webhookResponseHeaderLimit,
			// The client Timeout already covers handshake and headers as part of the
			// total budget. These bound each phase on its own, so one slow phase
			// cannot consume the whole budget and starve the rest — the dial phase
			// that runs before them is bounded by the same value on baseDialer above.
			TLSHandshakeTimeout:   webhookPhaseTimeout,
			ResponseHeaderTimeout: webhookPhaseTimeout,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errWebhookRedirect
		},
	}
}

// dialFunc is the low-level TCP dial seam: net.Dialer.DialContext in production,
// a stub in tests. Threading it through guardedDialContext keeps the dial-result
// branches testable without a real socket to a (necessarily non-loopback) host.
type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// guardedDialContext is the resolve-and-check DialContext of every delivery. It
// resolves the target host once (or uses the IP literal directly) and refuses the
// whole target with errWebhookPrivateAddress if ANY resolved A/AAAA record is
// denied. It then dials one of the validated IPs directly (never a second,
// independent resolution), so a rebinding resolver cannot return an allowed answer
// to the check and a denied one to the dial. The request keeps its original Host
// header and TLS SNI because DialContext only fixes the TCP endpoint, not the
// request URL.
func guardedDialContext(dial dialFunc, resolver ipResolver, denied deniedAddress) dialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}

		var ips []net.IP
		if literal := net.ParseIP(host); literal != nil {
			ips = []net.IP{literal}
		} else {
			resolved, err := resolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, addr := range resolved {
				ips = append(ips, addr.IP)
			}
		}
		if len(ips) == 0 {
			return nil, &net.DNSError{Err: "no addresses", Name: host, IsNotFound: true}
		}

		// Reject the whole target if any record is denied: a mixed allowed/denied
		// answer is exactly the rebinding shape we must refuse.
		for _, ip := range ips {
			if denied(ip) {
				return nil, errWebhookPrivateAddress
			}
		}

		// Dial a validated IP directly, trying each until one connects. The
		// attempts are sequential, so IPv4 goes first (a blackholed AAAA is the
		// common broken record) and the phase budget is split across the
		// records the way net.Dialer splits it: one dead record must not eat
		// the time the next one needed.
		sort.SliceStable(ips, func(i, j int) bool {
			return ips[i].To4() != nil && ips[j].To4() == nil
		})
		var lastErr error
		for i, ip := range ips {
			attemptCtx, cancel := context.WithTimeout(ctx, webhookDialAttemptTimeout(len(ips)-i))
			conn, err := dial(attemptCtx, network, net.JoinHostPort(ip.String(), port))
			cancel()
			if err == nil {
				// The context net/http dials with carries no deadline of its own.
				if err = conn.SetDeadline(time.Now().Add(webhookDeliveryTimeout)); err == nil {
					return conn, nil
				}
				_ = conn.Close()
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

// webhookDialAttemptMinimum is net.Dialer's floor for a split dial deadline:
// below it a slow but healthy connect is cut off for nothing.
const webhookDialAttemptMinimum = 2 * time.Second

// webhookDialAttemptTimeout is one attempt's share of webhookPhaseTimeout when
// remaining records are still to be tried, floored at webhookDialAttemptMinimum.
func webhookDialAttemptTimeout(remaining int) time.Duration {
	share := webhookPhaseTimeout / time.Duration(remaining)
	if share < webhookDialAttemptMinimum {
		return webhookDialAttemptMinimum
	}
	return share
}

func webhookLogHost(parsed *url.URL) string {
	return WebhookHostInALine(parsed.Hostname())
}

// WebhookHostInALine is a webhook host as a log line or an operator command
// prints it. An owner chose it, and a URL may carry a space or a Unicode line
// separator inside it, so a host that holds anything but visible ASCII, or a
// quote, is written quoted: it cannot add a field or a line of its own.
func WebhookHostInALine(host string) string {
	if strings.ContainsFunc(host, func(char rune) bool { return char <= ' ' || char > '~' || char == '"' }) {
		return strconv.QuoteToASCII(host)
	}
	return host
}

// Deliver POSTs the payload to decryptedURL under the hardened envelope, in
// one of two body formats chosen by the URL itself: the default generic JSON
// envelope, or — when the URL carries ?format=ntfy — an ntfy-native plain-text
// body with title and tag in X-Title/X-Tags headers (see webhookFormatNtfy).
// It returns nil only on a 2xx response. On any failure it logs a stable reason
// key plus the destination HOST and (when available) the status code — never the
// URL, query, userinfo, or response body — and returns an error that likewise
// carries no secret.
func (client *webhookDeliveryClient) Deliver(ctx context.Context, decryptedURL string, payload WebhookPayload) error {
	parsed, err := url.Parse(strings.TrimSpace(decryptedURL))
	if err != nil {
		// Do not wrap: url.Parse's error embeds the raw URL. Log host-less.
		log.Printf("webhook delivery skipped: reason=url_parse_failed")
		return ErrWebhookDeliveryURLScheme
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		log.Printf("webhook delivery skipped: reason=scheme_not_allowed host=%s", webhookLogHost(parsed))
		return ErrWebhookDeliveryURLScheme
	}

	// Re-run the authority shape check the save path already applies. Save-time
	// validation never revisits a row already in the database, so an endpoint
	// stored before that check existed would otherwise still reach the dialer. A
	// port-only authority ("http://:8080/") is the case that matters: url.Parse
	// gives it a non-empty Host, and Go then reads the empty hostname as the
	// unspecified address and connects to the local machine.
	if err := validateWebhookAuthority(parsed); err != nil {
		log.Printf("webhook delivery skipped: reason=authority_invalid host=%s", webhookLogHost(parsed))
		return ErrWebhookDeliveryURLScheme
	}

	// A stored address is re-judged here: save-time validation never revisits a
	// row, and the policy can tighten after it was written.
	if err := client.policy.Check(parsed); err != nil {
		reason := WebhookFailureSchemeNotAllowed
		if errors.Is(err, ErrWebhookURLPortNotAllowed) {
			reason = WebhookFailurePortNotAllowed
		}
		log.Printf("webhook delivery skipped: reason=%s host=%s", reason, webhookLogHost(parsed))
		return &webhookDeliveryError{reason: reason, message: "webhook delivery refused by the url policy", cause: err}
	}

	if ip := net.ParseIP(parsed.Hostname()); ip != nil && client.denied(ip) {
		log.Printf("webhook delivery skipped: reason=private_address_blocked host=%s", webhookLogHost(parsed))
		return &webhookDeliveryError{reason: WebhookFailureAddressRefused, message: "webhook delivery to private address refused"}
	}

	// Delivery format is selected by the URL itself. The default is the generic
	// JSON envelope any webhook consumer can parse. Appending ?format=ntfy to
	// a stored ntfy topic URL opts that one URL into ntfy's native plain-text
	// publish — title/tag headers plus a body ntfy renders as the notification
	// text — because ntfy shows a plain-body topic POST verbatim, so the JSON
	// envelope would reach the phone as a raw blob. The opt-in travels in the
	// already-encrypted URL, and every other query parameter (e.g. an ntfy
	// ?auth= token) passes through untouched: ntfy ignores the unknown
	// `format` key, and no other consumer is affected.
	ntfyFormat := strings.EqualFold(parsed.Query().Get(webhookFormatQueryParam), webhookFormatNtfy)

	var body []byte
	var contentType string
	if ntfyFormat {
		// Plain-text body: the human message, then the MANDATORY medical-safety
		// disclaimer. The disclaimer invariant is about delivery, not JSON
		// shape, so it rides in the body here exactly as it rides in a field
		// of the JSON envelope.
		body = []byte(payload.Message + "\n\n" + payload.Disclaimer)
		contentType = "text/plain"
	} else {
		var marshalErr error
		body, marshalErr = json.Marshal(payload)
		if marshalErr != nil {
			// codecov:ignore:start -- unreachable: WebhookPayload is all JSON-safe scalar
			// fields, so json.Marshal cannot fail here. Kept as a fail-safe so a
			// future unmarshalable field never delivers a malformed body.
			log.Printf("webhook delivery skipped: reason=payload_marshal_failed host=%s", webhookLogHost(parsed))
			return fmt.Errorf("marshal webhook payload: %w", marshalErr)
			// codecov:ignore:end
		}
		contentType = "application/json"
	}

	requestCtx, cancel := context.WithTimeout(ctx, webhookDeliveryTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		// codecov:ignore:start -- unreachable in practice: method is constant and the
		// URL already parsed above, so NewRequestWithContext does not fail here.
		log.Printf("webhook delivery skipped: reason=build_request_failed host=%s", webhookLogHost(parsed))
		return fmt.Errorf("build webhook request: %w", err)
		// codecov:ignore:end
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("User-Agent", webhookUserAgent)
	if ntfyFormat {
		// ntfy reads the notification title and tag list from these headers.
		// Both values come from the reminder copy/i18n catalogue or our own
		// tag constants; headerSafeValue skips a pair only if the value ever
		// carried control characters (which would fail the request write at
		// the transport layer), degrading to ntfy's topic-name title rather
		// than failing the delivery.
		if headerSafeValue(payload.Title) {
			// A localized title is often non-ASCII; header bytes past ASCII are
			// not portable across proxies, so they travel as an RFC 2047 encoded
			// word, which ntfy decodes. ASCII titles pass through unchanged.
			request.Header.Set("X-Title", mime.BEncoding.Encode("UTF-8", payload.Title))
		}
		tags := ntfyTagsForReminderType(payload.Type)
		if headerSafeValue(tags) {
			request.Header.Set("X-Tags", tags)
		}
	}

	// The transport may still be in the handshake when Do gives up, so the hook
	// can run beside the lines below.
	var handshakeFailed, requestWritten atomic.Bool
	request = request.WithContext(httptrace.WithClientTrace(requestCtx, &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) { handshakeFailed.Store(err != nil) },
		WroteRequest:     func(info httptrace.WroteRequestInfo) { requestWritten.Store(info.Err == nil) },
	}))

	response, err := client.httpClient.Do(request)
	if err != nil {
		// A refused redirect or a private-address block surfaces here wrapped in
		// *url.Error; classify it so the reason key is stable without logging the
		// (secret-bearing) location or the resolved IP.
		reason := "transport_error"
		failure := WebhookFailureUnreachable
		switch {
		case isRedirectRefusal(err):
			reason = "redirect_refused"
			failure = WebhookFailureRedirectRefused
		case errors.Is(err, errWebhookPrivateAddress):
			reason = "private_address_blocked"
			failure = WebhookFailureAddressRefused
		case handshakeFailed.Load():
			// For the operator's log only: the owner still reads "unreachable".
			reason = "tls_failed"
		case requestWritten.Load() && !isConnectionWriteError(err):
			log.Printf("webhook delivery unconfirmed: reason=no_answer host=%s", webhookLogHost(parsed))
			return &webhookDeliveryError{reason: WebhookFailureNotDelivered, message: fmt.Sprintf("webhook delivery to host %q was not confirmed", parsed.Hostname()), cause: ErrWebhookDeliveryUnconfirmed}
		}
		log.Printf("webhook delivery failed: reason=%s host=%s", reason, webhookLogHost(parsed))
		// Return a HOST-ONLY error: the transport error (*url.Error) embeds the full
		// request URL — which may carry an ntfy token in its userinfo/query — in its
		// message, so it must never be wrapped (%w) into a returned error a future
		// caller might log. Reason + host is all a caller needs.
		return &webhookDeliveryError{reason: failure, message: fmt.Sprintf("webhook delivery to host %q failed: %s", parsed.Hostname(), reason)}
	}
	defer func() {
		// Drain (bounded) and close so the connection can be reused/released; the
		// LimitReader guarantees we never read an unbounded hostile body. A 101
		// has no body: reading it would wait on the raw connection.
		if response.StatusCode != http.StatusSwitchingProtocols {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, webhookResponseReadLimit))
		}
		_ = response.Body.Close()
	}()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		log.Printf("webhook delivery failed: reason=non_2xx host=%s status=%d", webhookLogHost(parsed), response.StatusCode)
		return &webhookDeliveryError{reason: WebhookFailureRejected, message: fmt.Sprintf("webhook delivery to host %q returned status %d", parsed.Hostname(), response.StatusCode)}
	}
	return nil
}

// ntfyTagsForReminderType maps a reminder kind to an ntfy tag list. The tags
// are ntfy emoji shortcodes rendered as the notification icon — drop_of_blood (🩸) for
// a period reminder, sparkles (✨) for ovulation — and are cosmetic only: an
// unknown kind, or a client without the shortcode, degrades to plain tag text
// in the notification, never a failed delivery.
//
// Both cycle-day kinds take a neutral calendar icon: a pill would name a
// medication on a lock screen the label opt-in was meant to keep it off.
func ntfyTagsForReminderType(reminderType string) string {
	switch reminderType {
	case DueReminderTypeOvulation:
		return webhookNtfyTagsOvulation
	case DueReminderTypeCycleDay, DueReminderTypeCycleDayHeld:
		return webhookNtfyTagsCycleDay
	case DueReminderTypeTest:
		return webhookNtfyTagsTest
	}
	return webhookNtfyTagsPeriod
}

// headerSafeValue reports whether value can travel in an HTTP header as-is:
// no C0 controls and no DEL, which would make the request write fail at the
// transport layer. Non-ASCII text is allowed here; the caller encodes it.
func headerSafeValue(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// isRedirectRefusal reports whether err is our zero-redirect refusal, which the
// stdlib returns wrapped in *url.Error from client.Do.
func isRedirectRefusal(err error) bool {
	return errors.Is(err, errWebhookRedirect)
}

// isConnectionWriteError reports whether the connection refused the request's
// bytes. net/http calls WroteRequest once its buffer is filled, before those
// bytes reach the connection.
func isConnectionWriteError(err error) bool {
	var operation *net.OpError
	return errors.As(err, &operation) && operation.Op == "write"
}

// metadataV4Net is IPv4 link-local (169.254.0.0/16): AWS, GCP, Azure, OpenStack
// and DigitalOcean serve instance metadata at 169.254.169.254, and nothing a
// reminder consumer runs on is addressed from this block.
var metadataV4Net = mustParseWebhookCIDR("169.254.0.0/16")

// metadataV4IPs are the metadata endpoints outside link-local: Azure WireServer
// (168.63.129.16, a public address, so the private gate alone never covers it),
// Oracle Cloud (192.0.0.192) and Alibaba Cloud (100.100.100.200).
var metadataV4IPs = []net.IP{
	net.ParseIP("168.63.129.16"),
	net.ParseIP("192.0.0.192"),
	net.ParseIP("100.100.100.200"),
}

func isMetadataIPv4(ip net.IP) bool {
	if metadataV4Net.Contains(ip) {
		return true
	}
	for _, endpoint := range metadataV4IPs {
		if endpoint.Equal(ip) {
			return true
		}
	}
	return false
}

// metadataV6IPs are the IPv6 instance-metadata endpoints: AWS IMDS (Nitro), the
// AWS EKS Pod Identity agent, and the GCE metadata server.
var metadataV6IPs = []net.IP{net.ParseIP("fd00:ec2::254"), net.ParseIP("fd00:ec2::23"), net.ParseIP("fd20:ce::254")}

// isMetadataIP is the classifier used when the private-address gate is off: it
// denies cloud metadata only, so LAN targets keep working on a household
// instance. An IPv6 transition form wrapping a metadata IPv4 (NAT64, 6to4,
// Teredo, IPv4-compatible, IPv4-translated, ISATAP) is denied like the address it
// routes to: it reads the same embeddedIPv4s decode as the private classifier. The local-use NAT64
// block is denied whole: its six RFC 6052 layouts each place the v4 differently,
// and a translator there can route to metadata through any of them.
func isMetadataIP(ip net.IP) bool {
	if isMetadataIPv4(ip) || nat64LocalUseNet.Contains(ip) {
		return true
	}
	for _, endpoint := range metadataV6IPs {
		if endpoint.Equal(ip) {
			return true
		}
	}
	for _, embedded := range embeddedIPv4s(ip) {
		if isMetadataIPv4(embedded) {
			return true
		}
	}
	return false
}

// cgnatNet is RFC 6598 carrier-grade-NAT space (100.64.0.0/10). Go's
// net.IP.IsPrivate() deliberately excludes it, but internal / carrier
// infrastructure legitimately lives there, so the gate classifies it as private.
var cgnatNet = mustParseWebhookCIDR("100.64.0.0/10")

// siteLocalNet is the deprecated IPv6 site-local prefix (fec0::/10, deprecated by
// RFC 3879). Go's net.IP.IsPrivate() covers only the ULA range fc00::/7, so a
// site-local literal would otherwise classify as public even though a stack that
// still honours it routes the address inside the site.
var siteLocalNet = mustParseWebhookCIDR("fec0::/10")

// thisNetworkNet is RFC 1122's "this network" block (0.0.0.0/8). IsUnspecified()
// matches 0.0.0.0 exactly, yet the whole /8 is non-routable and a connect() to any
// of it lands on the local host on common stacks — so the block, not just its first
// address, is internal.
var thisNetworkNet = mustParseWebhookCIDR("0.0.0.0/8")

// nat64LocalUseNet is the RFC 8215 local-use NAT64 block (64:ff9b:1::/48). Unlike
// the well-known prefix it carries no fixed embedded-IPv4 offset — RFC 6052 allows
// six prefix lengths inside it, each placing the v4 differently — but "local use"
// is the whole point of the block: a translation under it terminates inside the
// operator's own network whatever it wraps. Classified private wholesale, which is
// both simpler and stricter than decoding six layouts.
var nat64LocalUseNet = mustParseWebhookCIDR("64:ff9b:1::/48")

// specialPurposeNets are the IANA special-purpose prefixes that are NOT globally
// reachable and that none of the named rules above already covers. The gate used
// to know only the ranges someone had reported, so the ones nobody had named were
// delivered to as if they were the public internet — RFC 2544 benchmarking space
// and the reserved 240.0.0.0/4 route on real networks, and 192.0.0.0/24 carries
// live protocol machinery. Each is terminal: the whole prefix is refused, no
// unwrapping, because no owner endpoint can legitimately live inside one.
//
//   - 192.0.0.0/24 IETF protocol assignments (RFC 6890), which contains DS-Lite
//     192.0.0.0/29, the RFC 7600 dummy address and the NAT64/DNS64 discovery
//     pair. The two globally reachable anycast addresses inside it (192.0.0.9
//     PCP, 192.0.0.10 TURN) are refused with the rest rather than carved out: an
//     egress gate errs toward refusal, and no webhook endpoint lives on an
//     address reserved for a UDP protocol's anycast rendezvous.
//   - 192.88.99.0/24, the 6to4 relay anycast prefix deprecated by RFC 7526 — the
//     IPv4 side of the 2002::/16 form the classifier already decodes.
//   - 198.18.0.0/15 benchmarking (RFC 2544): lab and vendor networks answer here.
//   - 192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24 documentation (RFC 5737) and
//     2001:db8::/32, 3fff::/20 (RFC 3849, RFC 9637). Reserved so they never
//     appear on the public internet, which is precisely why a host that answers
//     one is inside somebody's network.
//   - 240.0.0.0/4 reserved (RFC 1112), which also contains the limited broadcast
//     address 255.255.255.255.
//   - 100::/64 discard-only (RFC 6666), 2001:2::/48 benchmarking (RFC 5180),
//     2001:20::/28 ORCHIDv2 (RFC 7343), 2001:30::/28 drone remote ID (RFC 9374),
//     and 5f00::/16 SRv6 SIDs (RFC 9602) — the last is by construction internal
//     to one routing domain.
//
// Deliberately NOT here: the special-purpose prefixes the registry marks
// globally reachable, which must keep resolving as public — AS112
// (192.31.196.0/24, 192.175.48.0/24, 2001:4:112::/48), AMT (192.52.193.0/24,
// 2001:3::/32) and the 2001:1::1-3 anycast trio. The registry walk in
// TestIsPrivateIPWalksTheSpecialPurposeRegistries pins both sides, so a later
// widening that swallows one of those fails there.
var specialPurposeNets = []*net.IPNet{
	mustParseWebhookCIDR("192.0.0.0/24"),
	mustParseWebhookCIDR("192.0.2.0/24"),
	mustParseWebhookCIDR("192.88.99.0/24"),
	mustParseWebhookCIDR("198.18.0.0/15"),
	mustParseWebhookCIDR("198.51.100.0/24"),
	mustParseWebhookCIDR("203.0.113.0/24"),
	mustParseWebhookCIDR("240.0.0.0/4"),
	mustParseWebhookCIDR("100::/64"),
	mustParseWebhookCIDR("2001:2::/48"),
	mustParseWebhookCIDR("2001:20::/28"),
	mustParseWebhookCIDR("2001:30::/28"),
	mustParseWebhookCIDR("2001:db8::/32"),
	mustParseWebhookCIDR("3fff::/20"),
	mustParseWebhookCIDR("5f00::/16"),
}

// The IPv6 transition prefixes whose addresses EMBED an IPv4 destination. On a
// network that routes the form, the packet reaches the embedded IPv4 — so the
// embedded address, not the IPv6 wrapper, decides internal reachability, exactly as
// it already did for NAT64. Handling one form and not the rest is what made the
// omission a defect (GHSA-hg2x-v5cc-m384): 2002:7f00:1:: is 127.0.0.1 spelled
// differently. Each is decoded rather than blocked wholesale, so the NAT64 rule
// generalizes unchanged — a wrapper around a PRIVATE v4 is blocked, a wrapper
// around a PUBLIC v4 stays allowed.
var (
	// nat64WellKnownNet is the RFC 6052 NAT64 well-known prefix; v4 in bytes 12-15.
	nat64WellKnownNet = mustParseWebhookCIDR("64:ff9b::/96")
	// sixToFourNet is RFC 3056 6to4; v4 in bytes 2-5. Deprecated by RFC 7526 and so
	// unrouted by a stock stack, but 6to4 relays persist on dual-stack gateways.
	sixToFourNet = mustParseWebhookCIDR("2002::/16")
	// teredoNet is RFC 4380 Teredo; it embeds TWO v4 addresses — the server in bytes
	// 4-7 and the client in bytes 12-15, the latter stored bitwise-inverted.
	teredoNet = mustParseWebhookCIDR("2001::/32")
	// ipv4CompatibleNet is RFC 4291's deprecated IPv4-compatible form; v4 in bytes
	// 12-15. It also contains :: and ::1, which is why the terminal classifications
	// in isPrivateIP must run BEFORE any unwrapping: decoding ::1 first would yield
	// 0.0.0.1 and turn IPv6 loopback into a public address.
	ipv4CompatibleNet = mustParseWebhookCIDR("::/96")
	// ipv4TranslatedNet is the RFC 2765 SIIT IPv4-translated form (::ffff:0:0:0/96);
	// v4 in bytes 12-15. Distinct from IPv4-MAPPED (::ffff:0:0/96), which Go's
	// net.IP.To4() already unwraps and the terminal checks therefore cover.
	ipv4TranslatedNet = mustParseWebhookCIDR("::ffff:0:0:0/96")
)

// mustParseWebhookCIDR parses a CIDR literal once, at package-init time. Its only
// callers pass compile-time constants, so a parse failure is a build-time
// programming error that can never arise at runtime; panicking is the correct
// fail-fast (and cannot leave a nil *net.IPNet whose Contains would panic later).
func mustParseWebhookCIDR(cidr string) *net.IPNet {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		panic("services: invalid webhook CIDR literal " + cidr + ": " + err.Error()) // codecov:ignore -- unreachable: constant, valid CIDR literals always parse; fail-fast on a future typo
	}
	return network
}

// embeddedIPv4s returns every IPv4 destination an IPv6 transition form wraps, or
// nil when ip is not such a form. Teredo carries two — the relay server and the
// tunnel client — and either reaching inside the network is enough to refuse the
// target, so the result is a slice rather than a single address.
//
// Network-specific NAT64 prefixes (RFC 6052 section 2.2, operator-chosen /32 to /96)
// are NOT decoded: nothing in the address says which prefix length applies, so any
// guess would be a heuristic. That is a stated limit, not a gap to close here.
//
// A 4-byte or IPv4-mapped ip returns nil: Go's net.IP.To4() already unwraps that
// case, so the caller's terminal classifications have seen it as a v4 already.
// Contains is true only for a 16-byte v6 ip, so every byte index below is in range.
func embeddedIPv4s(ip net.IP) []net.IP {
	v6 := ip.To16()
	if v6 == nil || ip.To4() != nil {
		return nil
	}
	var embedded []net.IP
	switch {
	case nat64WellKnownNet.Contains(ip), ipv4CompatibleNet.Contains(ip), ipv4TranslatedNet.Contains(ip):
		embedded = append(embedded, net.IPv4(v6[12], v6[13], v6[14], v6[15]))
	case sixToFourNet.Contains(ip):
		embedded = append(embedded, net.IPv4(v6[2], v6[3], v6[4], v6[5]))
	case teredoNet.Contains(ip):
		embedded = append(embedded,
			net.IPv4(v6[4], v6[5], v6[6], v6[7]),
			net.IPv4(^v6[12], ^v6[13], ^v6[14], ^v6[15]),
		)
	}
	// ISATAP (RFC 5214) rides ANY /64 prefix, so it is recognised by its interface
	// identifier alone: 0000:5efe:a.b.c.d, or 0200:5efe:a.b.c.d when the wrapped v4
	// is globally unique (the universal/local bit). The check is independent of the
	// prefix cases above, so an ISATAP identifier under 2002:: or 2001:: still
	// yields its wrapped v4 as well.
	if v6[8]&^0x02 == 0 && v6[9] == 0 && v6[10] == 0x5e && v6[11] == 0xfe {
		embedded = append(embedded, net.IPv4(v6[12], v6[13], v6[14], v6[15]))
	}
	return embedded
}

// isPrivateIP is the core address classifier shared by the literal pre-check and
// the guarded dialer. Private means: loopback, RFC1918/ULA private, link-local
// unicast, multicast (all of it, not only the link-local scope: an interface- or
// site-local group is inside the operator's network by definition), the
// unspecified address, RFC 6598 CGNAT space (100.64.0.0/10, which
// net.IP.IsPrivate() omits), RFC 1122 "this network" (0.0.0.0/8), deprecated IPv6
// site-local (fec0::/10), the RFC 8215 local-use NAT64 block, every remaining IANA
// special-purpose prefix that is not globally reachable (specialPurposeNets), and
// any IPv6 transition form (embeddedIPv4s) wrapping an IPv4 that is itself
// private.
//
// The terminal classifications run FIRST and unwrapping only afterwards, because
// :: and ::1 sit inside the IPv4-compatible prefix ::/96: an unwrap-first
// classifier decodes IPv6 loopback to 0.0.0.1, which is how the remedy first
// proposed for this class turned two deprecated bypasses into a live loopback one.
//
// Measured, so the comment does not overstate the test: inverting the two halves
// today does NOT move ::1, because 0.0.0.1 lands in the 0.0.0.0/8 rule two lines
// up and is refused there instead. The ordering is therefore defence in depth
// rather than the thing currently holding ::1 — it is what keeps ::1 refused if
// that /8 rule is ever narrowed. Keep both; neither alone is the guarantee.
func isPrivateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsMulticast() ||
		ip.IsUnspecified() || cgnatNet.Contains(ip) ||
		thisNetworkNet.Contains(ip) || siteLocalNet.Contains(ip) ||
		nat64LocalUseNet.Contains(ip) || isSpecialPurposeAddress(ip) ||
		isMetadataIP(ip) {
		return true
	}
	// A wrapper around a PRIVATE v4 (64:ff9b::a00:1 or 2002:a00:1:: → 10.0.0.1) is
	// blocked; a wrapper around a PUBLIC v4 (64:ff9b::808:808 → 8.8.8.8) stays
	// allowed, because that is where it actually routes. Every embedded address is a
	// v4, which embeds nothing further, so this recurses exactly once.
	for _, embedded := range embeddedIPv4s(ip) {
		if isPrivateIP(embedded) {
			return true
		}
	}
	return false
}

// isSpecialPurposeAddress reports whether ip sits in one of the non-globally-
// reachable IANA special-purpose prefixes (specialPurposeNets). Kept as a loop
// over a table rather than another chain of named vars: the registry is a list
// that grows, and a new entry should be one line beside its neighbours.
func isSpecialPurposeAddress(ip net.IP) bool {
	for _, network := range specialPurposeNets {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}
