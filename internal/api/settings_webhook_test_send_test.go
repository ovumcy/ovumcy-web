package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

type capturingTestDeliverer struct {
	mu    sync.Mutex
	err   error
	urls  []string
	types []string
}

func (deliverer *capturingTestDeliverer) Deliver(_ context.Context, url string, payload services.WebhookPayload) error {
	deliverer.mu.Lock()
	defer deliverer.mu.Unlock()
	deliverer.urls = append(deliverer.urls, url)
	deliverer.types = append(deliverer.types, payload.Type)
	return deliverer.err
}

func (deliverer *capturingTestDeliverer) sends() int {
	deliverer.mu.Lock()
	defer deliverer.mu.Unlock()
	return len(deliverer.urls)
}

// newSettingsWriteFixture is the account-binding fixture with reminder
// delivery on and a capturing deliverer, so the webhook test send is offered,
// rendered and observable.
func newSettingsWriteFixture(t *testing.T, prefix string) dayFormAccountFixture {
	t.Helper()
	deliverer := &capturingTestDeliverer{}
	fixture := newDayFormAccountFixtureWithOptions(t, prefix, onboardingTestAppOptions{
		outboundDeliveryEnabled: true,
		webhookTestDeliverer:    deliverer,
	})
	fixture.webhookTest = deliverer
	return fixture
}

// failingTestDeliveryError is an error the deliverer's classifier does not
// know, carrying the kind of detail a remote answer could: it must never reach
// a response.
type failingTestDeliveryError struct{}

func (failingTestDeliveryError) Error() string {
	return "status 503 body=upstream-secret-detail dial 10.0.0.7:443 took 812ms"
}

const webhookTestStoredEndpoint = "https://ntfy.example.test/stored-topic"

func newWebhookTestOwner(t *testing.T, email string, deliverer *capturingTestDeliverer, outbound bool) settingsSecurityTestContext {
	t.Helper()
	owner := newSettingsSecurityTestContextWithOptions(t, email, onboardingTestAppOptions{
		enableCSRF:                   true,
		outboundDeliveryEnabled:      outbound,
		webhookBlockPrivateAddresses: true,
		webhookTestDeliverer:         deliverer,
		auditLogEnabled:              true,
	})
	seedEgressRow(t, owner.database, owner.user.ID, egressRenderRow{
		webhookURLPlaintext: webhookTestStoredEndpoint,
		webhookEnabled:      true,
		notifyPeriod:        true,
	})
	return owner
}

func requireNoPersistedWebhookOutcome(t *testing.T, owner settingsSecurityTestContext) {
	t.Helper()
	var stored models.User
	if err := owner.database.First(&stored, owner.user.ID).Error; err != nil {
		t.Fatalf("reload owner: %v", err)
	}
	if stored.WebhookLastDeliveredAt != nil || stored.WebhookLastFailedAt != nil || stored.WebhookLastFailureReason != nil {
		t.Fatalf("a test message persisted a delivery outcome: delivered=%v failed=%v reason=%v",
			stored.WebhookLastDeliveredAt, stored.WebhookLastFailedAt, stored.WebhookLastFailureReason)
	}
}

func TestWebhookTestMessageGoesToTheStoredEndpointWhateverTheRequestCarries(t *testing.T) {
	deliverer := &capturingTestDeliverer{}
	owner := newWebhookTestOwner(t, "webhook-test-stored@example.com", deliverer, true)

	form := url.Values{"webhook_url": {"http://169.254.169.254/latest"}, "url": {"http://10.0.0.1/"}, "destination": {"http://localhost/"}}
	response := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", form, map[string]string{"HX-Request": "true"})
	assertStatusCode(t, response, http.StatusOK)
	body := mustReadBodyString(t, response.Body)

	if len(deliverer.urls) != 1 || deliverer.urls[0] != webhookTestStoredEndpoint {
		t.Fatalf("deliveries=%v, want exactly the stored endpoint", deliverer.urls)
	}
	if deliverer.types[0] != services.DueReminderTypeTest {
		t.Fatalf("payload type=%q, want %q", deliverer.types[0], services.DueReminderTypeTest)
	}
	if !strings.Contains(body, `data-flash-key="settings.success.webhook_test_delivered"`) {
		t.Fatalf("the card does not announce the delivered test: %s", body)
	}
	requireNoPersistedWebhookOutcome(t, owner)
}

func TestWebhookTestMessageShowsOnlyOurReason(t *testing.T) {
	deliverer := &capturingTestDeliverer{err: failingTestDeliveryError{}}
	owner := newWebhookTestOwner(t, "webhook-test-reason@example.com", deliverer, true)

	response := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", url.Values{}, map[string]string{"HX-Request": "true"})
	assertStatusCode(t, response, http.StatusOK)
	body := mustReadBodyString(t, response.Body)
	document := mustParseHTMLDocument(t, body)
	flash := htmlFlashByKey(document, "settings.error.webhook_test_not_delivered")
	if flash == nil || htmlElementWithAttr(flash, "data-egress-webhook-test-reason") == nil {
		t.Fatalf("the card does not show the not-delivered outcome with its reason: %s", body)
	}
	shown := htmlNodeText(flash)
	for _, leak := range []string{"503", "upstream-secret-detail", "10.0.0.7", "812ms"} {
		if strings.Contains(shown, leak) {
			t.Fatalf("the outcome %q carries %q from the remote side", shown, leak)
		}
	}
	// Whole-body markers must be impossible in random base64/hex tokens and
	// nonces: a bare "503" or "812ms" can occur there by chance.
	for _, leak := range []string{"upstream-secret-detail", "10.0.0.7:443", "status 503", "took 812ms"} {
		if strings.Contains(body, leak) {
			t.Fatalf("the answer carries %q from the remote side", leak)
		}
	}

	jsonResponse := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", url.Values{}, map[string]string{"Accept": "application/json"})
	assertStatusCode(t, jsonResponse, http.StatusOK)
	raw := mustReadBodyString(t, jsonResponse.Body)
	var answer map[string]any
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	want := map[string]any{"ok": true, "delivered": false, "reason": string(services.WebhookFailureNotDelivered)}
	if fmt.Sprint(answer) != fmt.Sprint(want) {
		t.Fatalf("answer=%v, want %v", answer, want)
	}
	requireNoPersistedWebhookOutcome(t, owner)
}

// The answer is 200 either way, so the audit line is where an operator sees
// that a test message did not arrive.
func TestWebhookTestMessageIsAuditedByItsDelivery(t *testing.T) {
	for _, testCase := range []struct {
		name, email, outcome string
		deliveryErr          error
	}{
		{"delivered", "webhook-test-audit-ok@example.com", "success", nil},
		{"not delivered", "webhook-test-audit-failed@example.com", "failure", failingTestDeliveryError{}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			owner := newWebhookTestOwner(t, testCase.email, &capturingTestDeliverer{err: testCase.deliveryErr}, true)

			originalWriter := log.Writer()
			defer log.SetOutput(originalWriter)
			var output bytes.Buffer
			log.SetOutput(&output)

			response := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", url.Values{}, map[string]string{"Accept": "application/json"})
			assertStatusCode(t, response, http.StatusOK)

			line := securityEventLine(t, output.String(), "settings.webhook_test", testCase.outcome)
			reason := fmt.Sprintf("reason=%q", services.WebhookFailureNotDelivered)
			if got, want := strings.Contains(line, reason), testCase.deliveryErr != nil; got != want {
				t.Fatalf("line carries %s = %v, want %v: %q", reason, got, want, line)
			}
			for _, leak := range []string{"upstream-secret-detail", "10.0.0.7", "ntfy.example.test"} {
				if strings.Contains(line, leak) {
					t.Fatalf("the audit line carries %q: %q", leak, line)
				}
			}
			if strings.Count(output.String(), `action="settings.webhook_test"`) != 1 {
				t.Fatalf("want one audit line for the send, got %q", output.String())
			}
		})
	}
}

func TestWebhookTestMessageIsRefusedWhereTheInstanceSendsNothing(t *testing.T) {
	deliverer := &capturingTestDeliverer{}
	owner := newWebhookTestOwner(t, "webhook-test-outbound-off@example.com", deliverer, false)

	if page := fetchPageBody(t, owner.app, "/settings", owner.authCookie); strings.Contains(page, "data-settings-webhook-test") {
		t.Fatal("the test button is offered on an instance that sends no reminders")
	}
	response := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", url.Values{}, map[string]string{"Accept": "application/json"})
	assertStatusCode(t, response, http.StatusConflict)
	if len(deliverer.urls) != 0 {
		t.Fatalf("deliveries=%v, want none", deliverer.urls)
	}
}

func TestWebhookTestMessageIsOfferedForAStoredEndpoint(t *testing.T) {
	owner := newWebhookTestOwner(t, "webhook-test-offered@example.com", &capturingTestDeliverer{}, true)
	if page := fetchPageBody(t, owner.app, "/settings", owner.authCookie); !strings.Contains(page, "data-settings-webhook-test") {
		t.Fatal("the test button is missing for a stored, readable endpoint")
	}
}

func TestWebhookTestMessageIsRateLimitedPerOwner(t *testing.T) {
	deliverer := &capturingTestDeliverer{}
	owner := newWebhookTestOwner(t, "webhook-test-limit@example.com", deliverer, true)
	headers := map[string]string{"Accept": "application/json"}

	for range services.DefaultWebhookTestLimit {
		response := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", url.Values{}, headers)
		assertStatusCode(t, response, http.StatusOK)
	}
	response := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", url.Values{}, headers)
	assertStatusCode(t, response, http.StatusTooManyRequests)
	if len(deliverer.urls) != services.DefaultWebhookTestLimit {
		t.Fatalf("deliveries=%d, want %d", len(deliverer.urls), services.DefaultWebhookTestLimit)
	}
}
