package historygate

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func acquire(t *testing.T, gate *Gate, owner uint) func() {
	t.Helper()
	release, err := gate.Acquire(t.Context(), owner)
	if err != nil {
		t.Fatalf("Acquire(%d): %v", owner, err)
	}
	return release
}

// acquireExpired reports whether owner's turn stays taken for a second.
func acquireExpired(t *testing.T, gate *Gate, owner uint) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	release, err := gate.Acquire(ctx, owner)
	if err == nil {
		release()
		return false
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Acquire(%d): %v", owner, err)
	}
	return true
}

func TestGateGivesOneTurnPerOwnerAndAFixedNumberInAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := New(2)
		first := acquire(t, gate, 1)
		if !acquireExpired(t, gate, 1) {
			t.Fatal("one owner got two turns")
		}
		second := acquire(t, gate, 2)
		if !acquireExpired(t, gate, 3) {
			t.Fatal("a third turn was given out of two")
		}
		first()
		first() // a second release gives nothing back
		third := acquire(t, gate, 3)
		if !acquireExpired(t, gate, 4) {
			t.Fatal("a repeated release made room for one turn too many")
		}
		second()
		third()
		if len(gate.owners) != 0 {
			t.Fatalf("%d owners are still remembered with no turn out", len(gate.owners))
		}
	})
}

// Every caller gets its turn, and the bounds hold while they compete.
func TestGateBoundsCompetingCallers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const total, owners, callers = 3, 5, 40
		gate := New(total)
		var inAll atomic.Int32
		perOwner := make([]atomic.Int32, owners)
		var wait sync.WaitGroup
		for caller := range callers {
			wait.Go(func() {
				owner := caller % owners
				release := acquire(t, gate, uint(owner))
				defer release()
				if inAll.Add(1) > total || perOwner[owner].Add(1) > 1 {
					t.Error("more turns out than the gate allows")
				}
				time.Sleep(time.Millisecond)
				perOwner[owner].Add(-1)
				inAll.Add(-1)
			})
		}
		wait.Wait()
	})
}

func TestHoldTakesOneTurnForTheWholeRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := New(1)
		request, end := gate.Bind(t.Context())
		for range 2 {
			if err := Hold(request, 1); err != nil {
				t.Fatalf("Hold: %v", err)
			}
		}
		waiting, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		other, endOther := gate.Bind(waiting)
		defer endOther()
		if err := Hold(other, 1); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a second request's Hold = %v, want it to wait out its deadline", err)
		}

		Release(request)
		if acquireExpired(t, gate, 1) {
			t.Fatal("Release kept the turn")
		}
		if err := Hold(request, 1); err != nil || !acquireExpired(t, gate, 1) {
			t.Fatalf("a Hold after Release took no turn (err %v)", err)
		}
		end()
		if acquireExpired(t, gate, 1) {
			t.Fatal("the end of the request kept the turn")
		}
		// A read after the request ended, from a body still being written,
		// takes no turn nobody would give back.
		if err := Hold(request, 1); err != nil || acquireExpired(t, gate, 1) {
			t.Fatalf("a Hold after the end took a turn (err %v)", err)
		}
	})
}

func TestHoldWithoutALeaseIsNotLimited(t *testing.T) {
	if err := Hold(t.Context(), 1); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	Release(t.Context())
}
