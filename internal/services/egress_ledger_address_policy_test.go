package services

import (
	"context"
	"net"
	"testing"
)

// TestWebhookHostRefusedByAddressPolicyAgreesWithTheDeliverer pins the settings
// verdict to the deliverer's own refusal: for every literal host, the page says
// "refused" exactly when Deliver refuses it before dialling (WEB-610).
func TestWebhookHostRefusedByAddressPolicyAgreesWithTheDeliverer(t *testing.T) {
	t.Parallel()

	hosts := []string{"127.0.0.1", "192.168.1.20", "10.0.0.5", "::1", "fd00::1", "169.254.169.254", "2001:1::1", "localhost", "LOCALHOST.", "ntfy.example.io", "gotify.lan"}
	for _, block := range []bool{true, false} {
		denied := webhookDeniedAddress(block)
		for _, host := range hosts {
			got := WebhookHostRefusedByAddressPolicy(host, block)
			want := false
			if ip := net.ParseIP(host); ip != nil {
				want = denied(ip)
			} else if block && (host == "localhost" || host == "LOCALHOST.") {
				want = true
			}
			if got != want {
				t.Errorf("block=%t host=%q: refused=%t, want %t", block, host, got, want)
			}
		}
	}
	if !WebhookHostRefusedByAddressPolicy("169.254.169.254", false) {
		t.Fatal("cloud metadata must read refused with the private gate off")
	}
	if WebhookHostRefusedByAddressPolicy("gotify.lan", true) {
		t.Fatal("a hostname must not be judged without resolving it")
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
		{"lan literal, delivery off", "192.168.1.20", true, true, false, EgressWebhookRefusedAddress, false},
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
