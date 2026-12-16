package services

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Owner-triggered test message (WEB-613, GH #1491). It reaches exactly one
// destination: the endpoint already stored for the session's owner, decrypted
// with that owner's aad and handed to the same guarded WebhookDeliverer the
// notify pass uses. Nothing in the request names a destination, so the button
// cannot be pointed anywhere the owner could not already point reminders.
//
// The answer is coarse by construction: delivered, or not delivered with the
// reason PublicWebhookFailureReason allows on this instance. The remote status,
// body and connect-error class never leave Deliver; the response TIME does. The
// send answers synchronously and unpadded, so its latency tells a closed, a
// filtered and an open port apart. Every address-policy refusal precedes the
// dial, so the signal covers only destinations the policy allows; with the
// private-address gate off that includes private addresses, and a refused
// redirect is decided after a dial as well. That is a declared limit. The answer
// is deliberately neither deferred nor padded: either changes the owner-visible
// contract of the test button.
//
// The outcome is not persisted. webhook_last_delivered_at and the failure
// columns describe the reminder pass, pinned to the configuration epoch a claim
// read; a test is not a reminder and holds no claim.

// DueReminderTypeTest is the payload type of a test message. It is not a
// reminder kind: nothing claims, watermarks or persists it.
const DueReminderTypeTest = "test"

const (
	webhookTestTitleKey   = "webhook.test.title"
	webhookTestMessageKey = "webhook.test.message"

	// DefaultWebhookTestLimit sends per DefaultWebhookTestWindow, per owner.
	DefaultWebhookTestLimit  = 5
	DefaultWebhookTestWindow = time.Hour
)

var (
	// ErrWebhookTestUnavailable: this instance does not deliver reminders
	// (REMINDER_SCHEDULER_ENABLED off), or no readable endpoint is stored.
	// Nothing was sent.
	ErrWebhookTestUnavailable = errors.New("webhook test message unavailable")
	// ErrWebhookTestRateLimited: the owner's test budget is spent. Nothing was
	// sent.
	ErrWebhookTestRateLimited = errors.New("webhook test message rate limited")
)

// WebhookTestOutcome is everything a caller may show about a test send.
type WebhookTestOutcome struct {
	Delivered bool
	// Reason is set only when Delivered is false, already passed through
	// PublicWebhookFailureReason.
	Reason WebhookFailureReason
}

// WebhookTestSource is the read the test needs: the owner's own row.
type WebhookTestSource interface {
	LoadSettingsByID(ctx context.Context, userID uint) (models.User, error)
}

// WebhookTestService sends one fixed, neutral message to an owner's stored
// endpoint.
type WebhookTestService struct {
	users                 WebhookTestSource
	decryptor             WebhookURLDecryptor
	deliverer             WebhookDeliverer
	localized             NotifyCopyProvider
	outboundEnabled       bool
	blockPrivateAddresses bool
	budget                *webhookTestBudget
}

// NewWebhookTestService wires the test send. outboundEnabled is the same
// REMINDER_SCHEDULER_ENABLED fact the egress ledger receives: an instance that
// sends no reminders makes no request on an owner's click either.
// blockPrivateAddresses must be the value the deliverer was built from.
func NewWebhookTestService(users WebhookTestSource, decryptor WebhookURLDecryptor, deliverer WebhookDeliverer, localized NotifyCopyProvider, outboundEnabled bool, blockPrivateAddresses bool) *WebhookTestService {
	return &WebhookTestService{
		users:                 users,
		decryptor:             decryptor,
		deliverer:             deliverer,
		localized:             localized,
		outboundEnabled:       outboundEnabled,
		blockPrivateAddresses: blockPrivateAddresses,
		budget:                newWebhookTestBudget(DefaultWebhookTestLimit, DefaultWebhookTestWindow),
	}
}

// Available reports whether this instance offers the test at all.
func (service *WebhookTestService) Available() bool {
	return service != nil && service.outboundEnabled
}

// Send delivers the test message to userID's stored endpoint. userID must be
// the authenticated session's owner; zero is refused.
func (service *WebhookTestService) Send(ctx context.Context, userID uint, now time.Time) (WebhookTestOutcome, error) {
	if !service.Available() || userID == 0 {
		return WebhookTestOutcome{}, ErrWebhookTestUnavailable
	}
	user, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return WebhookTestOutcome{}, err
	}
	// The ciphertext is sealed under userID's aad, so a row read for any other
	// owner does not open here.
	destination, err := service.decryptor.DecryptWebhookURL(userID, user.WebhookURL)
	if err != nil || destination == "" {
		return WebhookTestOutcome{}, ErrWebhookTestUnavailable
	}
	disclaimer := resolveDisclaimer(service.localized, user.InterfaceLanguage)
	if disclaimer == "" {
		// Every payload carries the disclaimer; without it nothing is sent.
		return WebhookTestOutcome{}, ErrWebhookTestUnavailable
	}
	if !service.budget.take(userID, now) {
		return WebhookTestOutcome{}, ErrWebhookTestRateLimited
	}
	defer service.budget.finish(userID)

	payload := WebhookPayload{
		Title:      service.localized.Message(user.InterfaceLanguage, webhookTestTitleKey),
		Message:    service.localized.Message(user.InterfaceLanguage, webhookTestMessageKey),
		Disclaimer: disclaimer,
		Type:       DueReminderTypeTest,
	}
	if err := service.deliverer.Deliver(ctx, destination, payload); err != nil {
		return WebhookTestOutcome{Reason: WebhookFailureReasonFor(err, service.blockPrivateAddresses)}, nil
	}
	return WebhookTestOutcome{Delivered: true}, nil
}

// webhookTestBudget is a per-owner sliding window. Every admitted send counts,
// delivered or not: the budget bounds requests leaving the server, not
// failures. One send per owner may be in flight, so a burst cannot hold
// several workers for the deliverer's whole timeout. Memory is one short slice
// per owner who pressed the button inside the window.
type webhookTestBudget struct {
	mu       sync.Mutex
	limit    int
	window   time.Duration
	sends    map[uint][]time.Time
	inFlight map[uint]bool
}

func newWebhookTestBudget(limit int, window time.Duration) *webhookTestBudget {
	return &webhookTestBudget{limit: limit, window: window, sends: map[uint][]time.Time{}, inFlight: map[uint]bool{}}
}

func (budget *webhookTestBudget) finish(userID uint) {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	delete(budget.inFlight, userID)
}

func (budget *webhookTestBudget) take(userID uint, now time.Time) bool {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.inFlight[userID] {
		return false
	}
	cutoff := now.Add(-budget.window)
	for id, stamps := range budget.sends {
		kept := stamps[:0]
		for _, stamp := range stamps {
			if stamp.After(cutoff) {
				kept = append(kept, stamp)
			}
		}
		if len(kept) == 0 {
			delete(budget.sends, id)
			continue
		}
		budget.sends[id] = kept
	}
	if len(budget.sends[userID]) >= budget.limit {
		return false
	}
	budget.sends[userID] = append(budget.sends[userID], now)
	budget.inFlight[userID] = true
	return true
}
