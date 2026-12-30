package services

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// The last address to try gets the whole phase budget: nothing is left to save
// time for.
func TestMR4TheLastAddressGetsTheWholePhaseBudget(t *testing.T) {
	var budgets []time.Duration
	dial := func(ctx context.Context, _ string, _ string) (net.Conn, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("a dial attempt carries no deadline")
		}
		budgets = append(budgets, time.Until(deadline))
		return nil, errors.New("connect: no route to host")
	}
	guarded := guardedDialContext(dial, resolverFor("ntfy.example.io", "2001:4860:4860::8888", "8.8.8.8"), isMetadataIP)
	if _, err := guarded(context.Background(), "tcp", "ntfy.example.io:443"); err == nil {
		t.Fatal("test setup: the dial succeeded")
	}
	if len(budgets) != 2 || budgets[1] <= webhookPhaseTimeout/2 {
		t.Fatalf("budgets = %v, want the second of two attempts to get about %v", budgets, webhookPhaseTimeout)
	}
}

// Visible ASCII is printed as it is, up to and including its last character.
func TestMR4AHostOfVisibleCharactersIsNotQuoted(t *testing.T) {
	for host, want := range map[string]string{
		"hooks~1.example!": "hooks~1.example!",
		"hooks\x7f":        `"hooks\x7f"`,
		"two words":        `"two words"`,
	} {
		if got := WebhookHostInALine(host); got != want {
			t.Errorf("WebhookHostInALine(%q) = %s, want %s", host, got, want)
		}
	}
}
