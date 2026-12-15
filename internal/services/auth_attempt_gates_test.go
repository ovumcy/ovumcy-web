package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func gateTestAt(second int) time.Time {
	return loginServiceTestNow.Add(time.Duration(second) * time.Second)
}

// failFrom books one wrong password for owner@example.com from client and
// fails the test unless the answer is want.
func failFrom(t *testing.T, service *LoginService, client string, at time.Time, want error) {
	t.Helper()
	if _, err := service.Authenticate(context.Background(), []byte("secret"), client, "owner@example.com", "wrong", loginServiceTestTTL, at); !errors.Is(err, want) {
		t.Fatalf("wrong password from %s: got %v, want %v", client, err, want)
	}
}

// WEB-617 (a): rotating /64s inside one /56 does not buy a fresh budget per
// /64 once the account bucket is spent; the /56 gate refuses at twice the limit.
func TestLoginServiceRotatingSlashSixtyFoursInsideASlashFiftySixIsRefused(t *testing.T) {
	const limit = 2
	auth := &countingLoginAuth{err: ErrAuthInvalidCreds}
	service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
	service.ConfigureAttemptLimits(limit, time.Hour)

	booked := 0
	for network := 0; booked < gateFactor56*limit; network++ {
		for host := 1; host <= limit && booked < gateFactor56*limit; host++ {
			want := ErrAuthInvalidCreds
			if booked >= limit {
				want = ErrAuthLoginRateLimited // the account bucket is spent
			}
			failFrom(t, service, fmt.Sprintf("2001:db8:7:%x::%x", network, host), gateTestAt(booked), want)
			booked++
		}
	}
	before := auth.compares.Load()
	auth.err = nil
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "2001:db8:7:ff::1", "owner@example.com", "StrongPass1", loginServiceTestTTL, gateTestAt(booked)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("a fresh /64 in a spent /56: got %v, want ErrAuthLoginRateLimited", err)
	}
	if got := auth.compares.Load() - before; got != 0 {
		t.Fatalf("the /56 gate ran %d compares, want it to refuse before any", got)
	}
}

// The /48 gate bounds the /56s inside it the same way, at four times the limit.
func TestLoginServiceRotatingSlashFiftySixesInsideASlashFortyEightIsRefused(t *testing.T) {
	const limit = 2
	auth := &countingLoginAuth{err: ErrAuthInvalidCreds}
	service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
	service.ConfigureAttemptLimits(limit, time.Hour)

	for booked := range gateFactor48 * limit {
		want := ErrAuthInvalidCreds
		if booked >= limit {
			want = ErrAuthLoginRateLimited
		}
		// A new /56 every attempt: neither the /64 nor the /56 gate fills.
		failFrom(t, service, fmt.Sprintf("2001:db8:7:%x00::1", booked), gateTestAt(booked), want)
	}
	before := auth.compares.Load()
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "2001:db8:7:ff00::1", "owner@example.com", "wrong", loginServiceTestTTL, gateTestAt(99)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("a fresh /56 in a spent /48: got %v, want ErrAuthLoginRateLimited", err)
	}
	if got := auth.compares.Load() - before; got != 0 {
		t.Fatalf("the /48 gate ran %d compares, want it to refuse before any", got)
	}
	auth.err = nil
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "2001:db8:8::1", "owner@example.com", "StrongPass1", loginServiceTestTTL, gateTestAt(100)); err != nil {
		t.Fatalf("correct password from another /48: unexpected error %v", err)
	}
}

// The account ceiling refuses before the compare, the correct password
// included, once accountCeilingFactor * limit failures from any number of
// clients have reached one account inside the window.
func TestLoginServiceAccountCeilingRefusesBeforeTheCompare(t *testing.T) {
	const limit = 2
	auth := &countingLoginAuth{err: ErrAuthInvalidCreds}
	service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
	service.ConfigureAttemptLimits(limit, time.Hour)

	ceiling := accountCeilingFactor * limit
	for booked := range ceiling {
		want := ErrAuthInvalidCreds
		if booked >= limit {
			want = ErrAuthLoginRateLimited
		}
		failFrom(t, service, fmt.Sprintf("10.1.%d.1", booked), gateTestAt(booked), want)
	}
	if got := auth.compares.Load(); got != int64(ceiling) {
		t.Fatalf("ran %d compares below the ceiling, want %d (one per admitted attempt)", got, ceiling)
	}
	auth.err = nil
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.2.0.1", "owner@example.com", "StrongPass1", loginServiceTestTTL, gateTestAt(ceiling)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("correct password at the ceiling: got %v, want ErrAuthLoginRateLimited", err)
	}
	if got := auth.compares.Load(); got != int64(ceiling) {
		t.Fatalf("the ceiling let %d compares run, want none", got-int64(ceiling))
	}
	// Another account is untouched by this one's ceiling.
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.2.0.1", "other@example.com", "StrongPass1", loginServiceTestTTL, gateTestAt(ceiling+1)); err != nil {
		t.Fatalf("another account: unexpected error %v", err)
	}
}

// The size-cap trim cannot reset a network gate short of its limit: a flood of
// fresh keys in the same scope evicts unpinned entries, never a gate that has
// booked an attempt.
func TestAttemptLimiterSizeCapCannotEvictANetworkGate(t *testing.T) {
	const limit = 8
	limiter := NewAttemptLimiter()
	policy := NewAuthAttemptPolicy("login", limiter, limit, time.Hour)
	secret := []byte("secret")
	now := loginServiceTestNow

	for attempt := range limit - 1 {
		reservation, admitted, _ := policy.ReserveClientGated(secret, fmt.Sprintf("2001:db8:9:1::%x", attempt+1), "owner@example.com", now)
		if !admitted || reservation == nil {
			t.Fatalf("attempt %d refused", attempt)
		}
	}
	for flood := range 3 * evictAboveSize {
		if _, admitted, _ := policy.ReserveClientGated(secret, fmt.Sprintf("198.51.%d.%d", flood/250, flood%250), fmt.Sprintf("flood%d@example.com", flood), now.Add(time.Second)); !admitted {
			t.Fatalf("flood attempt %d refused", flood)
		}
	}
	if _, ok := limiter.attempts["login:client64:2001:db8:9:1::/64"]; !ok {
		t.Fatal("the size-cap trim evicted the /64 gate below its limit")
	}
	if _, admitted, _ := policy.ReserveClientGated(secret, "2001:db8:9:1::ff", "owner@example.com", now.Add(2*time.Second)); !admitted {
		t.Fatal("the /64's last attempt refused early")
	}
	if _, admitted, _ := policy.ReserveClientGated(secret, "2001:db8:9:1::fe", "owner@example.com", now.Add(3*time.Second)); admitted {
		t.Fatal("the /64 gate admitted past its limit after a flood")
	}
}

func TestAttemptEntryPinnedFromItsBudget(t *testing.T) {
	now := loginServiceTestNow
	entry := func(pinFrom int, live int) attemptEntry {
		times := make([]time.Time, live)
		for index := range times {
			times[index] = now
		}
		return attemptEntry{times: times, budget: AttemptBudget{Scope: "s", Limit: 4, Window: time.Hour, PinFrom: pinFrom}}
	}
	cases := []struct {
		pinFrom, live int
		want          bool
	}{
		{0, 3, false}, {0, 4, true}, {1, 1, true}, {2, 1, false}, {4, 3, false}, {9, 3, false},
	}
	for _, tc := range cases {
		if got := entry(tc.pinFrom, tc.live).pinned(now); got != tc.want {
			t.Errorf("PinFrom=%d live=%d: pinned=%v, want %v", tc.pinFrom, tc.live, got, tc.want)
		}
	}
}

func TestAttemptLimiterReserveGatedRefusesWithoutAGate(t *testing.T) {
	limiter := NewAttemptLimiter()
	if _, admitted, _ := limiter.ReserveGated(nil, []string{"x:identity:a"}, loginServiceTestNow, AttemptBudget{Scope: "x", Limit: 1, Window: time.Hour}); admitted {
		t.Fatal("a request with no gate was admitted")
	}
}

func TestAttemptLimiterReserveGatedBooksADuplicateGateOnce(t *testing.T) {
	limiter := NewAttemptLimiter()
	budget := AttemptBudget{Scope: "x", Limit: 2, Window: time.Hour}
	gate := GatedKey{Key: "x:client:a", Budget: budget}
	reservation, admitted, _ := limiter.ReserveGated([]GatedKey{gate, gate}, nil, loginServiceTestNow, budget)
	if !admitted || len(reservation.holds) != 1 {
		t.Fatalf("admitted=%v holds=%v, want one hold for a repeated gate", admitted, reservation.holds)
	}
}
