package services

import "errors"

// WebhookFailureReason is the coarse, owner-facing reason a webhook delivery
// failed (WEB-612). It is a closed vocabulary: the value is persisted in
// users.webhook_last_failure_reason and rendered through a literal i18n key per
// value, never the remote status code, the response body, a timing or a
// connect-error class.
type WebhookFailureReason string

const (
	// WebhookFailureNotDelivered is the generic reason. It is what every
	// network-side reason becomes while WEBHOOK_BLOCK_PRIVATE_ADDRESSES is on,
	// and what an unknown or unclassified error becomes everywhere.
	WebhookFailureNotDelivered WebhookFailureReason = "not_delivered"
	// WebhookFailureInvalidURL: the stored endpoint failed the scheme or
	// authority check the deliverer re-runs before dialing. It is a property of
	// the owner's own URL and says nothing about the network.
	WebhookFailureInvalidURL WebhookFailureReason = "invalid_url"
	// The URL policy refused the stored endpoint before any dial. Like
	// invalid_url, these describe the owner's own URL.
	WebhookFailureSchemeNotAllowed WebhookFailureReason = "scheme_not_allowed"
	WebhookFailurePortNotAllowed   WebhookFailureReason = "port_not_allowed"
	// The network-side reasons, shown as such only where private addresses are
	// allowed (the operator trusts every account on the instance).
	WebhookFailureAddressRefused  WebhookFailureReason = "address_refused"
	WebhookFailureUnreachable     WebhookFailureReason = "unreachable"
	WebhookFailureRedirectRefused WebhookFailureReason = "redirect_refused"
	WebhookFailureRejected        WebhookFailureReason = "rejected"
)

// WebhookFailureReasons enumerates the vocabulary, for the view's key switch
// and its totality test.
func WebhookFailureReasons() []WebhookFailureReason {
	return []WebhookFailureReason{
		WebhookFailureNotDelivered,
		WebhookFailureInvalidURL,
		WebhookFailureSchemeNotAllowed,
		WebhookFailurePortNotAllowed,
		WebhookFailureAddressRefused,
		WebhookFailureUnreachable,
		WebhookFailureRedirectRefused,
		WebhookFailureRejected,
	}
}

// ErrWebhookDeliveryUnconfirmed marks a delivery whose request went out whole and
// whose answer never came: the receiver may have taken the message or not. The
// owner reads the generic reason, like every network-side one.
var ErrWebhookDeliveryUnconfirmed = errors.New("webhook delivery not confirmed")

// webhookDeliveryError is what Deliver returns on failure: the host-only message
// it always returned, plus the raw reason for classification.
type webhookDeliveryError struct {
	reason  WebhookFailureReason
	message string
	cause   error
}

func (err *webhookDeliveryError) Error() string { return err.message }

func (err *webhookDeliveryError) Unwrap() error { return err.cause }

// PublicWebhookFailureReason maps a reason to what an owner on this instance may
// see. Every network-side reason merges into WebhookFailureNotDelivered, with
// private addresses blocked or not: with the gate off (the default on a
// closed-registration instance) "refused" against "unreachable" against
// "rejected" would let an owner probe the server's LAN through the test send.
// Anything outside the vocabulary — a hand-edited row, a value a later release
// added — also becomes the generic reason. It is applied before the reason is
// written AND when it is rendered, so a reason stored by an earlier release
// never surfaces. The gate argument is kept so callers need not change; it no
// longer selects anything.
func PublicWebhookFailureReason(reason WebhookFailureReason, _ bool) WebhookFailureReason {
	switch reason {
	case WebhookFailureInvalidURL, WebhookFailureSchemeNotAllowed, WebhookFailurePortNotAllowed:
		return reason
	}
	return WebhookFailureNotDelivered
}

// WebhookFailureReasonFor classifies an error returned by a WebhookDeliverer and
// applies PublicWebhookFailureReason. It is the one mapping both the notify pass
// and an owner-triggered test send use.
func WebhookFailureReasonFor(err error, blockPrivateAddresses bool) WebhookFailureReason {
	return PublicWebhookFailureReason(classifyWebhookDeliveryError(err), blockPrivateAddresses)
}

func classifyWebhookDeliveryError(err error) WebhookFailureReason {
	if errors.Is(err, ErrWebhookDeliveryURLScheme) {
		return WebhookFailureInvalidURL
	}
	var deliveryErr *webhookDeliveryError
	if errors.As(err, &deliveryErr) {
		return deliveryErr.reason
	}
	return WebhookFailureNotDelivered
}
