package services

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"
)

func captureBudgetRefusalLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	original := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(original) })
	return &out
}

// assertSingleBudgetRefusal fails unless the capture holds exactly one
// budget-refusal line for scope/gate and nothing of the key behind it.
func assertSingleBudgetRefusal(t *testing.T, out *bytes.Buffer, scope string, gate string, forbidden ...string) {
	t.Helper()
	text := out.String()
	want := "auth budget refused: scope=" + scope + " gate=" + gate + "\n"
	if got := strings.Count(text, "auth budget refused:"); got != 1 {
		t.Fatalf("refusal lines = %d, want 1: %q", got, text)
	}
	if !strings.HasSuffix(text, want) {
		t.Fatalf("refusal line = %q, want it to end with %q", text, want)
	}
	for _, value := range forbidden {
		if strings.Contains(text, value) {
			t.Fatalf("refusal line carries %q: %q", value, text)
		}
	}
}

func TestBudgetRefusalLinesNameScopeAndGateOnly(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	secret := []byte("0123456789abcdef0123456789abcdef")

	t.Run("reserve names the client gate of a plain budget", func(t *testing.T) {
		out := captureBudgetRefusalLog(t)
		policy := NewAuthAttemptPolicy("totp", NewAttemptLimiter(), 1, time.Hour)
		if _, ok := policy.Reserve(secret, "203.0.113.9", "42", now); !ok {
			t.Fatal("first attempt refused")
		}
		if _, ok := policy.Reserve(secret, "203.0.113.9", "42", now); ok {
			t.Fatal("second attempt admitted")
		}
		assertSingleBudgetRefusal(t, out, "totp", "client", "203.0.113.9")
	})

	t.Run("reserve names the identity gate when only the account is spent", func(t *testing.T) {
		out := captureBudgetRefusalLog(t)
		policy := NewAuthAttemptPolicy("recovery", NewAttemptLimiter(), 1, time.Hour)
		if _, ok := policy.Reserve(secret, "203.0.113.9", "owner@example.com", now); !ok {
			t.Fatal("first attempt refused")
		}
		if _, ok := policy.Reserve(secret, "203.0.113.77", "owner@example.com", now); ok {
			t.Fatal("second client admitted past a spent identity")
		}
		assertSingleBudgetRefusal(t, out, "recovery", "identity", "203.0.113.77", "owner@example.com")
	})

	t.Run("gated sign-in names the account ceiling", func(t *testing.T) {
		out := captureBudgetRefusalLog(t)
		policy := NewAuthAttemptPolicy("login", NewAttemptLimiter(), 1, time.Hour)
		for index := range accountCeilingFactor {
			client := "198.51.100." + string(rune('1'+index))
			if _, admitted, _ := policy.ReserveClientGated(secret, client, "owner@example.com", now); !admitted {
				t.Fatalf("attempt %d refused before the ceiling", index)
			}
		}
		// Attempts past the account's own budget are admitted on the gates and
		// leave the identity line; none of them may name a gate that refused.
		if strings.Contains(out.String(), "gate=ceiling") || strings.Contains(out.String(), "gate=client") {
			t.Fatalf("an admitted attempt logged a gate refusal: %q", out.String())
		}
		out.Reset()
		if _, admitted, _ := policy.ReserveClientGated(secret, "198.51.100.200", "owner@example.com", now); admitted {
			t.Fatal("attempt past the account ceiling admitted")
		}
		assertSingleBudgetRefusal(t, out, "login", "ceiling", "198.51.100.200", "owner@example.com")
	})

	t.Run("gated sign-in names the IPv6 prefix gate", func(t *testing.T) {
		out := captureBudgetRefusalLog(t)
		policy := NewAuthAttemptPolicy("login", NewAttemptLimiter(), 1, time.Hour)
		if _, admitted, _ := policy.ReserveClientGated(secret, "2001:db8:7:1::1", "a@example.com", now); !admitted {
			t.Fatal("first attempt refused")
		}
		if _, admitted, _ := policy.ReserveClientGated(secret, "2001:db8:7:1::2", "b@example.com", now); admitted {
			t.Fatal("second address of a spent /64 admitted")
		}
		assertSingleBudgetRefusal(t, out, "login", "client64", "2001:db8", "example.com")
	})
}

func TestLimiterKeyGateDegradesToOtherForAnUnshapedKey(t *testing.T) {
	cases := map[string]string{
		"login:client:1.2.3.4": "client",
		"login:ceiling:abc":    "ceiling",
		"unknown":              "other",
		"login:":               "other",
		"totp:client:x":        "other", // another scope's prefix is not this scope's key
	}
	for key, want := range cases {
		scope := "login"
		if got := limiterKeyGate(scope, key); got != want {
			t.Errorf("limiterKeyGate(%q, %q) = %q, want %q", scope, key, got, want)
		}
	}
}

// A spent account bucket admits a request on the gates alone, so no gate
// refuses; a guess against one mailbox from rotating clients under the
// ceiling must still leave the identity line, through both transports.
func TestSpentAccountBudgetLogsTheIdentityGateOnSignInAndRecovery(t *testing.T) {
	t.Run("sign-in", func(t *testing.T) {
		out := captureBudgetRefusalLog(t)
		auth := &stubLoginAuthService{err: ErrAuthInvalidCreds}
		service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
		service.ConfigureAttemptLimits(2, time.Hour)
		for index, client := range []string{"10.0.0.1", "10.0.0.2"} {
			if _, err := service.Authenticate(context.Background(), []byte("secret"), client, "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(time.Duration(index)*time.Minute)); !errors.Is(err, ErrAuthInvalidCreds) {
				t.Fatalf("attempt %d: %v", index, err)
			}
		}
		if out.Len() != 0 {
			t.Fatalf("attempts under the budget logged: %q", out.String())
		}
		if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.0.0.3", "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(2*time.Minute)); !errors.Is(err, ErrAuthLoginRateLimited) {
			t.Fatalf("expected ErrAuthLoginRateLimited, got %v", err)
		}
		assertSingleBudgetRefusal(t, out, "login", "identity", "10.0.0.3", "owner@example.com")
	})

	t.Run("recovery start", func(t *testing.T) {
		out := captureBudgetRefusalLog(t)
		service := NewPasswordResetService(NewAuthService(&stubAuthUserRepo{}), NewAttemptLimiter())
		service.ConfigureRecoveryAttemptLimits(2, time.Hour)
		now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)
		for index, client := range []string{"10.0.0.1", "10.0.0.2"} {
			if _, err := service.StartRecovery(context.Background(), []byte("test-secret"), client, "owner@example.com", "OVUM-ABCD-2345-EFGH", "StrongPass1", now.Add(time.Duration(index)*time.Minute), 30*time.Minute); err == nil {
				t.Fatalf("attempt %d: expected a refusal", index)
			}
		}
		if out.Len() != 0 {
			t.Fatalf("attempts under the budget logged: %q", out.String())
		}
		if _, err := service.StartRecovery(context.Background(), []byte("test-secret"), "10.0.0.3", "owner@example.com", "OVUM-ABCD-2345-EFGH", "StrongPass1", now.Add(2*time.Minute), 30*time.Minute); !errors.Is(err, ErrPasswordRecoveryRateLimited) {
			t.Fatalf("expected ErrPasswordRecoveryRateLimited, got %v", err)
		}
		assertSingleBudgetRefusal(t, out, "recovery", "identity", "10.0.0.3", "owner@example.com")
	})
}

// lockProbeWriter reports, for every log write, whether the limiter's mutex
// was free at that moment: a write made inside the critical section finds it
// held.
type lockProbeWriter struct {
	limiter *AttemptLimiter
	writes  int
	held    int
}

func (probe *lockProbeWriter) Write(data []byte) (int, error) {
	probe.writes++
	if probe.limiter.mu.TryLock() {
		probe.limiter.mu.Unlock()
	} else {
		probe.held++
	}
	return len(data), nil
}

func TestBudgetRefusalIsLoggedOutsideTheLimiterMutex(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	secret := []byte("0123456789abcdef0123456789abcdef")
	budget := AttemptBudget{Scope: "login", Limit: 1, Window: time.Hour}

	cases := map[string]func(limiter *AttemptLimiter){
		"reserve": func(limiter *AttemptLimiter) {
			limiter.Reserve([]string{"login:client:a"}, now, budget)
			limiter.Reserve([]string{"login:client:a"}, now, budget)
		},
		"gated gate": func(limiter *AttemptLimiter) {
			gates := []GatedKey{{Key: "login:client:a", Budget: budget}}
			limiter.ReserveGated(gates, nil, now, budget)
			limiter.ReserveGated(gates, nil, now, budget)
		},
		"gated identity": func(limiter *AttemptLimiter) {
			policy := NewAuthAttemptPolicy("login", limiter, 1, time.Hour)
			policy.ReserveClientGated(secret, "203.0.113.1", "owner@example.com", now)
			policy.ReserveClientGated(secret, "203.0.113.2", "owner@example.com", now)
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			limiter := NewAttemptLimiter()
			probe := &lockProbeWriter{limiter: limiter}
			original := log.Writer()
			log.SetOutput(probe)
			t.Cleanup(func() { log.SetOutput(original) })
			run(limiter)
			if probe.writes != 1 {
				t.Fatalf("log writes = %d, want 1", probe.writes)
			}
			if probe.held != 0 {
				t.Fatal("a refusal was logged while the limiter mutex was held")
			}
		})
	}
}
