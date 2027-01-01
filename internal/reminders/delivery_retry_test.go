package reminders

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

// scriptedRunner answers pass n with reports[n], and every later pass with the
// last of them. Passes named in failing return an error instead.
type scriptedRunner struct {
	mu      sync.Mutex
	reports []services.NotifyReport
	failing map[int]bool
	runs    []string
}

func (runner *scriptedRunner) RunOnce(_ context.Context, now time.Time, _ *time.Location, _ bool) (services.NotifyReport, error) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	pass := len(runner.runs)
	runner.runs = append(runner.runs, now.Format("2006-01-02 15:04"))
	if runner.failing[pass] {
		return services.NotifyReport{}, errors.New("listing owners failed")
	}
	return runner.reports[min(pass, len(runner.reports)-1)], nil
}

// runUntil walks the scheduler from start to horizon on a virtual clock. beforeTimer,
// where a case gives one, sees the clock before each timer is armed.
func runUntil(t *testing.T, start time.Time, horizon time.Time, hour int, runner *scriptedRunner, beforeTimer func(*virtualClock)) *fakeMarker {
	t.Helper()
	clock := &virtualClock{at: start}
	timers := newVirtualTimerFactory(clock, horizon, 200)
	marker := newFakeMarker()
	scheduler := newTestScheduler(runner, marker, hour, time.UTC, clock.now, func(d time.Duration) schedulerTimer {
		if beforeTimer != nil {
			beforeTimer(clock)
		}
		return timers.newTimer(d)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		scheduler.Run(ctx)
	}()
	select {
	case <-timers.parked:
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduler never reached the end of the window")
	}
	cancel()
	<-done
	return marker
}

func assertRuns(t *testing.T, runner *scriptedRunner, want ...string) {
	t.Helper()
	if !slices.Equal(runner.runs, want) {
		t.Errorf("passes at %v, want %v", runner.runs, want)
	}
}

func assertMarked(t *testing.T, marker *fakeMarker, want string, writes int) {
	t.Helper()
	if day, _ := marker.get(markerKey); day != want || marker.setCalls != writes {
		t.Errorf("the day is marked %q in %d writes, want %q in %d", day, marker.setCalls, want, writes)
	}
}

var (
	oneFailed = services.NotifyReport{Due: 1, Failed: 1}
	oneSent   = services.NotifyReport{Due: 1, Sent: 1}
)

// A reminder due on one day only is lost when the day closes after one failed
// attempt.
func TestAFailedDeliveryIsTriedAgainTheSameDay(t *testing.T) {
	start := time.Date(2026, 7, 6, 8, 0, 0, 0, time.UTC)
	runner := &scriptedRunner{reports: []services.NotifyReport{oneFailed, oneFailed, oneSent}}
	marker := runUntil(t, start, start.Add(20*time.Hour), 9, runner, nil)
	assertRuns(t, runner, "2026-07-06 09:00", "2026-07-06 10:00", "2026-07-06 11:00")
	assertMarked(t, marker, "2026-07-06", 1)
}

// An address that stays down all day gets one request an hour, none after
// midnight, and the next day starts at its own hour.
func TestAFailingDeliveryIsGivenUpAtTheEndOfItsDay(t *testing.T) {
	start := time.Date(2026, 7, 6, 20, 30, 0, 0, time.UTC)
	runner := &scriptedRunner{reports: []services.NotifyReport{oneFailed}}
	marker := runUntil(t, start, start.Add(13*time.Hour), 21, runner, nil)
	assertRuns(t, runner, "2026-07-06 21:00", "2026-07-06 22:00", "2026-07-06 23:00")
	assertMarked(t, marker, "2026-07-06", 1)
}

// A reminder whose arrival is unknown is not a reason for another pass.
func TestAnUnconfirmedDeliveryClosesTheDay(t *testing.T) {
	start := time.Date(2026, 7, 6, 8, 0, 0, 0, time.UTC)
	runner := &scriptedRunner{reports: []services.NotifyReport{{Due: 1, Unconfirmed: 1}}}
	marker := runUntil(t, start, start.Add(20*time.Hour), 9, runner, nil)
	assertRuns(t, runner, "2026-07-06 09:00")
	assertMarked(t, marker, "2026-07-06", 1)
}

// A stop during the wait leaves the day open, so the next start tries again.
func TestAStopBeforeTheDeliveryRetryLeavesTheDayOpen(t *testing.T) {
	start := time.Date(2026, 7, 6, 8, 0, 0, 0, time.UTC)
	runner := &scriptedRunner{reports: []services.NotifyReport{oneFailed}}
	marker := runUntil(t, start, start.Add(90*time.Minute), 9, runner, nil)
	assertRuns(t, runner, "2026-07-06 09:00")
	assertMarked(t, marker, "", 0)
}

// A computer that slept through the night wakes past the next day's run hour:
// that day still gets its pass and its own retries.
func TestARetryThatWakesOnALaterDayRunsThatDaysPass(t *testing.T) {
	start := time.Date(2026, 7, 6, 8, 0, 0, 0, time.UTC)
	runner := &scriptedRunner{reports: []services.NotifyReport{oneFailed, oneFailed, oneSent}}
	slept := false
	marker := runUntil(t, start, start.Add(40*time.Hour), 9, runner, func(clock *virtualClock) {
		if len(runner.runs) == 1 && !slept {
			slept = true
			clock.advance(24 * time.Hour)
		}
	})
	assertRuns(t, runner, "2026-07-06 09:00", "2026-07-07 10:00", "2026-07-07 11:00")
	assertMarked(t, marker, "2026-07-07", 1)
}

// A pass that could not start keeps its short retries inside an hourly one.
func TestAPassErrorDuringTheHourlyRetriesKeepsItsOwnBudget(t *testing.T) {
	start := time.Date(2026, 7, 6, 8, 0, 0, 0, time.UTC)
	runner := &scriptedRunner{reports: []services.NotifyReport{oneFailed, oneFailed, oneFailed, oneSent}, failing: map[int]bool{1: true}}
	marker := runUntil(t, start, start.Add(20*time.Hour), 9, runner, nil)
	assertRuns(t, runner, "2026-07-06 09:00", "2026-07-06 10:00", "2026-07-06 10:05", "2026-07-06 11:05")
	assertMarked(t, marker, "2026-07-06", 1)
}
