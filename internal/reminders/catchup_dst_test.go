package reminders

import (
	"context"
	"testing"
	"time"
)

// On a spring-forward day the configured hour may not exist (America/New_York
// 2026-03-08 skips 02:00); nextRun resolves it to 01:00 EST. Catch-up must
// treat that same instant as "the hour", or a start between 01:00 and 01:59
// sees the timer roll to tomorrow while catch-up still waits for 02:00 — and
// the day's pass never runs.
func TestCatchUpRunsAfterTheResolvedFireOfASkippedHour(t *testing.T) {
	ny := mustLoadLocation(t, "America/New_York")
	now := time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC) // 01:30 EST
	if got := now.In(ny).Format("15:04 MST"); got != "01:30 EST" {
		t.Fatalf("fixture drifted: %s", got)
	}
	if next := nextRun(now, 2, ny); next.In(ny).Day() != 9 {
		t.Fatalf("fixture premise: the timer should already have rolled to the 9th, got %s", next.In(ny))
	}

	runner := newFakeRunner()
	marker := newFakeMarker()
	marker.values[markerKey] = "2026-03-07"
	scheduler := newTestScheduler(runner, marker, 2, ny, func() time.Time { return now }, neverFireTimerFactory())

	scheduler.runCatchUp(context.Background())

	if got := runner.callCount(); got != 1 {
		t.Fatalf("expected the day's pass from catch-up, got %d passes", got)
	}
	if v, _ := marker.get(markerKey); v != "2026-03-08" {
		t.Fatalf("expected marker 2026-03-08, got %q", v)
	}
}

// A restart during the repeated fall-back hour (America/New_York 2026-11-01,
// 01:00 occurs twice) after the first occurrence's pass must not send again.
func TestCatchUpDoesNotRepeatAcrossTheFallBackHour(t *testing.T) {
	ny := mustLoadLocation(t, "America/New_York")
	firstPass := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC) // 01:30 EDT
	restart := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)   // 01:30 EST
	if a, b := firstPass.In(ny).Format("15:04 MST"), restart.In(ny).Format("15:04 MST"); a != "01:30 EDT" || b != "01:30 EST" {
		t.Fatalf("fixture drifted: %s / %s", a, b)
	}

	runner := newFakeRunner()
	marker := newFakeMarker()
	marker.values[markerKey] = "2026-10-31"
	now := firstPass
	scheduler := newTestScheduler(runner, marker, 1, ny, func() time.Time { return now }, neverFireTimerFactory())

	scheduler.runCatchUp(context.Background())
	now = restart
	scheduler.runCatchUp(context.Background())

	if got := runner.callCount(); got != 1 {
		t.Fatalf("expected one pass across the repeated hour, got %d", got)
	}
}

// For every start instant across both DST days, exactly one of the two paths
// owns today's pass: either the timer still fires today, or catch-up fires now.
// Neither (a skipped day) and both (a double send) are defects.
func TestCatchUpAndTimerAgreeOnTodaysFire(t *testing.T) {
	ny := mustLoadLocation(t, "America/New_York")
	cases := []struct {
		name  string
		start time.Time
		hour  int
	}{
		{"spring-forward, skipped hour", time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC), 2},
		{"spring-forward, later hour", time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC), 3},
		{"fall-back, repeated hour", time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC), 1},
		{"fall-back, later hour", time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC), 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scheduler := newTestScheduler(newFakeRunner(), newFakeMarker(), tc.hour, ny, time.Now, neverFireTimerFactory())
			today := tc.start.In(ny).Format(dateLayout)
			for now := tc.start; now.In(ny).Format(dateLayout) == today; now = now.Add(15 * time.Minute) {
				timerToday := nextRun(now, tc.hour, ny).In(ny).Format(dateLayout) == today
				if catchUp := scheduler.localHourReached(now); catchUp == timerToday {
					t.Fatalf("at %s: catch-up=%v, timer fires today=%v", now.In(ny).Format(time.RFC3339), catchUp, timerToday)
				}
			}
		})
	}
}
