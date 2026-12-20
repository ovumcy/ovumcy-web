package services

import (
	"bytes"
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
		if out.Len() != 0 {
			t.Fatalf("an admitted attempt logged a refusal: %q", out.String())
		}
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
