package services

import (
	"context"
	"net"
	"strings"
	"testing"
)

// TestWebhookHostRefusedByAddressPolicyAgreesWithTheDeliverer pins the settings
// verdict to the deliverer's own refusal: for every literal host, the page says
// "refused" exactly when Deliver refuses it before dialling (WEB-610).
// It is not parallel: captureLogOutput swaps the process-wide logger.
func TestWebhookHostRefusedByAddressPolicyAgreesWithTheDeliverer(t *testing.T) {
	cases := []struct {
		host            string
		gateOn, gateOff bool
	}{
		{"127.0.0.1", true, false},
		{"192.168.1.20", true, false},
		{"10.0.0.5", true, false},
		{"::1", true, false},
		{"fd00::1", true, false},
		{"169.254.169.254", true, true},
		{"2001:1::1", false, false},
		{"localhost", true, false},
		{"LOCALHOST.", true, false},
		{"ntfy.example.io", false, false},
		{"gotify.lan", false, false},
		{"", false, false},
	}
	for _, testCase := range cases {
		if got := WebhookHostRefusedByAddressPolicy(testCase.host, true); got != testCase.gateOn {
			t.Errorf("gate on, host %q: refused=%t, want %t", testCase.host, got, testCase.gateOn)
		}
		if got := WebhookHostRefusedByAddressPolicy(testCase.host, false); got != testCase.gateOff {
			t.Errorf("gate off, host %q: refused=%t, want %t", testCase.host, got, testCase.gateOff)
		}
	}

	// Every literal the page calls refused is one Deliver refuses before dialling.
	for _, testCase := range cases {
		if net.ParseIP(testCase.host) == nil || !testCase.gateOn {
			continue
		}
		target := "http://" + net.JoinHostPort(testCase.host, "9") + "/hook"
		output := captureLogOutput(t, func() {
			_ = newWebhookDelivererWithResolver(true, permissiveWebhookPolicy(), fakeResolver{}).Deliver(context.Background(), target, samplePayload())
		})
		if !strings.Contains(output, "webhook delivery skipped: reason=private_address_blocked") {
			t.Errorf("host %q: page says refused, deliverer logged %q", testCase.host, output)
		}
	}
}

// TestEgressLedgerReportsAnEndpointTheGuardRefuses is the visible half of WEB-610:
// an armed row whose host the guard refuses no longer reads "armed".
func TestEgressLedgerReportsAnEndpointTheGuardRefuses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		host       string
		block      bool
		outbound   bool
		enabled    bool
		wantState  EgressWebhookState
		wantPolicy bool
	}{
		{"loopback literal, gate on", "127.0.0.1", true, true, true, EgressWebhookRefusedAddress, false},
		{"lan literal, gate on, scheduler off", "192.168.1.20", true, false, true, EgressWebhookRefusedAddress, false},
		{"lan literal, delivery off", "192.168.1.20", true, true, false, EgressWebhookStoredOff, false},
		{"lan hostname, delivery off", "gotify.lan", true, true, false, EgressWebhookStoredOff, false},
		{"public literal, gate on", "2001:1::1", true, true, true, EgressWebhookArmed, false},
		{"lan literal, gate off", "192.168.1.20", false, true, true, EgressWebhookArmed, false},
		{"lan hostname, gate on", "gotify.lan", true, true, true, EgressWebhookArmed, true},
		{"public hostname, gate on, scheduler off", "ntfy.example.io", true, false, true, EgressWebhookOutboundDisabled, true},
		{"public hostname, gate off", "ntfy.example.io", false, true, true, EgressWebhookArmed, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			service := NewEgressLedgerService(
				&stubEgressWebhookDisplay{display: WebhookURLDisplay{Readability: WebhookURLReadable, Host: testCase.host}},
				&stubEgressFeedStatus{status: CalendarFeedStatus{Known: true}},
				testCase.outbound,
			).WithAddressPolicy(testCase.block)
			ledger := service.BuildEgressLedger(context.Background(), EgressLedgerInput{
				UserID: 7, WebhookEnabled: testCase.enabled, NotifyPeriod: true,
			})
			if ledger.Webhook.State != testCase.wantState {
				t.Fatalf("state %q, want %q", ledger.Webhook.State, testCase.wantState)
			}
			if ledger.Webhook.PrivateAddressesRefused != testCase.wantPolicy {
				t.Fatalf("policy note %t, want %t", ledger.Webhook.PrivateAddressesRefused, testCase.wantPolicy)
			}
			if testCase.wantState == EgressWebhookRefusedAddress && ledger.Section != EgressSectionNeedsAttention {
				t.Fatalf("a refused endpoint must raise the heading, got %q", ledger.Section)
			}
		})
	}
}
