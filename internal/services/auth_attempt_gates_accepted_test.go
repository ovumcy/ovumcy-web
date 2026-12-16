package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// TestLoginServiceSharedIPv6PrefixGateRefusesAnotherAccountsCorrectPassword pins
// an ACCEPTED consequence of the /56 and /48 client gates (documented under the
// login rate-limiting disclosures): the gates are keyed on the network prefix
// alone, so once failures from any accounts have spent a prefix's budget, a
// different account's correct password from the same prefix is refused for the
// rest of the window, before any compare. The identity bucket of the account
// that signs in is untouched, so only the shared prefix explains the refusal.
// Narrowing the gates is an auth-policy decision, not a fix made here.
func TestLoginServiceSharedIPv6PrefixGateRefusesAnotherAccountsCorrectPassword(t *testing.T) {
	const limit = 2
	cases := []struct {
		name string
		// failures is the number of wrong passwords, each against a different
		// account from its own /64, that fills the gate under test.
		failures int
		// network spells the n-th failing client; probe is a fresh client inside
		// the same prefix, outside every /64 (and, for /48, every /56) used.
		network func(n int) string
		probe   string
	}{
		{"/56 gate", gateFactor56 * limit, func(n int) string { return fmt.Sprintf("2001:db8:7:%x::1", n) }, "2001:db8:7:ff::1"},
		{"/48 gate", gateFactor48 * limit, func(n int) string { return fmt.Sprintf("2001:db8:7:%x00::1", n) }, "2001:db8:7:ff00::1"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			auth := &countingLoginAuth{err: ErrAuthInvalidCreds}
			service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
			service.ConfigureAttemptLimits(limit, time.Hour)

			for n := range testCase.failures {
				email := fmt.Sprintf("spray-%d@example.com", n)
				if _, err := service.Authenticate(context.Background(), []byte("secret"), testCase.network(n), email, "wrong", loginServiceTestTTL, gateTestAt(n)); !errors.Is(err, ErrAuthInvalidCreds) {
					t.Fatalf("failure %d: got %v, want ErrAuthInvalidCreds", n, err)
				}
			}

			before := auth.compares.Load()
			auth.err = nil
			_, err := service.Authenticate(context.Background(), []byte("secret"), testCase.probe, "innocent@example.com", "StrongPass1", loginServiceTestTTL, gateTestAt(testCase.failures))
			if !errors.Is(err, ErrAuthLoginRateLimited) {
				t.Fatalf("a correct password from the spent prefix: got %v, want ErrAuthLoginRateLimited", err)
			}
			if got := auth.compares.Load() - before; got != 0 {
				t.Fatalf("the prefix gate ran %d compares, want it to refuse before any", got)
			}

			// Outside the prefix the same account signs in: the refusal is the
			// gate's, not the account's.
			if _, err := service.Authenticate(context.Background(), []byte("secret"), "2001:db8:99::1", "innocent@example.com", "StrongPass1", loginServiceTestTTL, gateTestAt(testCase.failures+1)); err != nil {
				t.Fatalf("the same account from another prefix must sign in, got %v", err)
			}
		})
	}
}
