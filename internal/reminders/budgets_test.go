package reminders

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
)

// A stop cuts the request of a reminder off, and the claim it had taken is given
// back by a write of its own. The database must still be open for the whole of
// that write, or the reminder counts as sent although nothing left.
func TestStopWaitsLongerThanTheWriteThatGivesAClaimBack(t *testing.T) {
	if DefaultStopBudget <= db.ClaimReleaseBudget {
		t.Fatalf("a stop waits %s for a write that may take %s", DefaultStopBudget, db.ClaimReleaseBudget)
	}
	if DefaultStopBudget >= 10*time.Second {
		t.Fatalf("a stop waits %s, past the ten seconds a container gets by default", DefaultStopBudget)
	}
}

// silentMarker takes every call and never answers it.
type silentMarker struct{ deadlines chan time.Time }

func (marker silentMarker) wait(ctx context.Context) error {
	deadline, _ := ctx.Deadline()
	marker.deadlines <- deadline
	return context.DeadlineExceeded
}

func (marker silentMarker) Get(ctx context.Context, _ string) (string, bool, error) {
	return "", false, marker.wait(ctx)
}

func (marker silentMarker) Set(ctx context.Context, _ string, _ string) error {
	return marker.wait(ctx)
}

func TestMarkerCallsCarryADeadline(t *testing.T) {
	marker := silentMarker{deadlines: make(chan time.Time, 2)}
	scheduler := New(nil, marker, Config{Hour: 9, Location: time.UTC})
	scheduler.runCatchUp(context.Background())
	scheduler.markRan(context.Background(), time.Now())
	for _, call := range []string{"read", "write"} {
		if left := time.Until(<-marker.deadlines); left <= 0 || left > markerBudget {
			t.Errorf("the marker %s has %s left, want at most %s", call, left, markerBudget)
		}
	}
}
