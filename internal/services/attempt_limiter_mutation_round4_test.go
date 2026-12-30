package services

import (
	"fmt"
	"testing"
	"time"
)

// A budget of one attempt locks out after one failure, so its entry is pinned
// like any other lockout: evicting it would let the next attempt through.
func TestMR4ABudgetOfOneAttemptIsALockoutAfterOneFailure(t *testing.T) {
	now := time.Now()
	entry := attemptEntry{times: []time.Time{now}, budget: AttemptBudget{Scope: "login", Limit: 1, Window: time.Minute}}
	if !entry.blocked(now) || !entry.pinned(now) {
		t.Fatalf("blocked = %t, pinned = %t; want both", entry.blocked(now), entry.pinned(now))
	}
}

// Gated reservations alone pace the sweep: password sign-in books nothing else.
func TestMR4GatedReservationsPaceTheSweep(t *testing.T) {
	limiter := NewAttemptLimiter()
	now := time.Now()
	budget := AttemptBudget{Scope: "login", Limit: 8, Window: 15 * time.Minute}
	limiter.AddFailureAll([]string{"login:client:stale"}, now.Add(-time.Hour), budget)
	limiter.addCallsN = evictEveryN - 1

	if _, admitted, _ := limiter.ReserveGated([]GatedKey{{Key: "login:client:fresh", Budget: budget}}, nil, now, budget); !admitted {
		t.Fatal("test setup: the reservation was refused")
	}
	if _, kept := limiter.attempts["login:client:stale"]; kept || limiter.addCallsN != 0 {
		t.Fatalf("lapsed entry kept = %t, call counter = %d; want the %dth reservation to sweep", kept, limiter.addCallsN, evictEveryN)
	}
}

// One reservation books several keys, so the call counter alone does not keep a
// scope under its cap: below the trim size too, the next sweep must come before
// the scope passes it.
func TestMR4ASmallScopeIsSweptBeforeItPassesItsCap(t *testing.T) {
	limiter := NewAttemptLimiter()
	now := time.Now()
	login := AttemptBudget{Scope: "login", Limit: 8, Window: 15 * time.Minute}
	for index := range 100 {
		limiter.AddFailureAll([]string{fmt.Sprintf("login:%03d", index)}, now, login)
	}
	limiter.addCallsN = evictEveryN - 1
	limiter.AddFailureAll([]string{"login:last"}, now, login)

	if len(limiter.attempts) != 101 || limiter.sweepAbove != evictAboveSize {
		t.Fatalf("%d keys, next sweep at %d; want 101 and the cap of %d", len(limiter.attempts), limiter.sweepAbove, evictAboveSize)
	}
}
