package services

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// ErrWebhookURLSchemeNotAllowed and ErrWebhookURLPortNotAllowed are the two
// refusals of WebhookURLPolicy. Neither carries the address.
var (
	ErrWebhookURLSchemeNotAllowed = errors.New("webhook url scheme not allowed: this server sends only to https unless WEBHOOK_ALLOW_HTTP=true")
	ErrWebhookURLPortNotAllowed   = errors.New("webhook url port not allowed: list the port in WEBHOOK_ALLOWED_PORTS (unset: 443 and 8443)")
)

const (
	webhookHTTPPort       = 80
	webhookHTTPSPort      = 443
	webhookAltHTTPSPort   = 8443
	webhookAllowedAnyPort = "any"
)

// WebhookURLPolicy says which scheme and port a webhook destination may use.
// The zero value is the strict default (https on 443 or 8443), so a wiring that
// forgets it fails closed.
type WebhookURLPolicy struct {
	// AllowHTTP also allows http, and adds port 80 to the default port set.
	AllowHTTP bool
	AnyPort   bool
	// Ports, when not empty, replaces the default port set.
	Ports []int
}

// Check refuses a destination the policy does not allow. An address with no
// port is judged on its scheme's own port.
func (policy WebhookURLPolicy) Check(destination *url.URL) error {
	scheme := strings.ToLower(destination.Scheme)
	if scheme != "https" && (scheme != "http" || !policy.AllowHTTP) {
		return ErrWebhookURLSchemeNotAllowed
	}
	if policy.AnyPort {
		return nil
	}
	port := webhookHTTPSPort
	if scheme == "http" {
		port = webhookHTTPPort
	}
	if written := destination.Port(); written != "" {
		number, err := strconv.Atoi(written)
		if err != nil {
			return ErrWebhookURLPortNotAllowed
		}
		port = number
	}
	if !slices.Contains(policy.allowedPorts(), port) {
		return ErrWebhookURLPortNotAllowed
	}
	return nil
}

func (policy WebhookURLPolicy) allowedPorts() []int {
	if len(policy.Ports) > 0 {
		return policy.Ports
	}
	if policy.AllowHTTP {
		return []int{webhookHTTPSPort, webhookAltHTTPSPort, webhookHTTPPort}
	}
	return []int{webhookHTTPSPort, webhookAltHTTPSPort}
}

// WidensPorts reports whether the policy lists a port other than 443 or 8443.
func (policy WebhookURLPolicy) WidensPorts() bool {
	return slices.ContainsFunc(policy.Ports, func(port int) bool {
		return port != webhookHTTPSPort && port != webhookAltHTTPSPort
	})
}

// ParseWebhookAllowedPorts reads a WEBHOOK_ALLOWED_PORTS value into policy.
// Empty leaves the default set.
func ParseWebhookAllowedPorts(policy WebhookURLPolicy, value string) (WebhookURLPolicy, error) {
	trimmed := strings.TrimSpace(value)
	switch trimmed {
	case "":
		return policy, nil
	case webhookAllowedAnyPort:
		policy.AnyPort = true
		return policy, nil
	}
	for element := range strings.SplitSeq(trimmed, ",") {
		port, err := strconv.ParseUint(strings.TrimSpace(element), 10, 16)
		if err != nil || port == 0 {
			return WebhookURLPolicy{}, fmt.Errorf("expected %q or a comma-separated list of ports 1-65535", webhookAllowedAnyPort)
		}
		policy.Ports = append(policy.Ports, int(port))
	}
	return policy, nil
}

// WebhookURLRefusal is why the policy refuses a stored address.
type WebhookURLRefusal string

const (
	WebhookURLNotRefused    WebhookURLRefusal = ""
	WebhookURLRefusedScheme WebhookURLRefusal = "scheme"
	WebhookURLRefusedPort   WebhookURLRefusal = "port"
)

// refusal judges an already stored address. An address url.Parse rejects is not
// the policy's to report: the ledger calls it unusable.
func (policy WebhookURLPolicy) refusal(rawURL string) WebhookURLRefusal {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return WebhookURLNotRefused
	}
	switch err := policy.Check(parsed); {
	case errors.Is(err, ErrWebhookURLSchemeNotAllowed):
		return WebhookURLRefusedScheme
	case errors.Is(err, ErrWebhookURLPortNotAllowed):
		return WebhookURLRefusedPort
	}
	return WebhookURLNotRefused
}

// checkSave is the save-time judgement of a shape-valid address. A refused
// address already stored never traps its owner: it may be kept while delivery
// goes off or stays as it was. Only a new address, or switching delivery on for
// the stored one, is refused.
func (policy WebhookURLPolicy) checkSave(destination string, enabled bool, stored string, storedEnabled bool) error {
	parsed, err := url.Parse(destination)
	if err != nil {
		return ErrWebhookURLInvalid
	}
	if err := policy.Check(parsed); err != nil && (destination != stored || (enabled && !storedEnabled)) {
		return err
	}
	return nil
}
