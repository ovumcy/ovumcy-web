// Package reminders holds the trigger for the built-in daily reminder scheduler
// (issue #125). It is a thin, lifecycle-tied wrapper around the request-free
// webhook notify pass (issue #124): the pass itself — listing owners, deciding
// due reminders, delivering, and writing each per-reminder watermark — is
// unchanged and remains the authoritative idempotency guard. This package adds
// ONLY the trigger: when to call the pass, a once-per-local-day "ran today"
// marker for restart safety and current-day catch-up, a bounded retry when a
// pass fails outright (so a transient failure costs minutes, not the whole
// day), an hourly retry for the rest of the day while a pass leaves reminders
// unsent, panic isolation so a bad pass cannot crash the web process, and a
// bounded drain on shutdown.
//
// Why here and not in cmd/ovumcy: keeping the schedule math (nextRun),
// catch-up, marker handling, and drain in an internal package makes them fully
// unit-testable with an injected clock and stubs — cmd/ovumcy is the codecov-
// ignored composition root and only supplies ~3 lines of glue.
//
// Concurrency contract (this is the first long-lived, request-path-adjacent
// goroutine in the codebase): a Scheduler.Run runs in exactly ONE goroutine.
// The "ran today" marker is read and written only by that goroutine, so it needs
// no Go-level locking. The Scheduler captures only value config, the PassRunner
// and MarkerStore interfaces (built once at boot), and a clock — it shares NO
// mutable Go state with the HTTP handlers. The underlying DB handle is the
// concurrency-safe *gorm.DB the rest of the process already shares. The
// scheduler never touches the fiber app, the server's `served` channel, or app
// shutdown; it only reads its clock/timer, calls RunOnce, and selects on the
// signal context — so it cannot participate in the fiber/fasthttp boot-window
// shutdown race (#146/#147/#165).
package reminders

import (
	"context"
	"log"
	"runtime/debug"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

// dateLayout is the marker's stored form: a bare local calendar date. Comparing
// dates (not instants) is what makes "already ran today" independent of the
// wall-clock time within the day.
const dateLayout = "2006-01-02"

// maxPassAttempts bounds how many times ONE scheduled slot may attempt the
// notify pass before it gives up for the day. A pass-level error aborts the pass
// before any owner is processed (the owner listing is what fails), so the whole
// day's reminders are still unsent and only another attempt can save them. The
// budget is what preserves the anti-busy-loop property the day marker used to
// provide on its own: a permanently broken database costs a bounded number of
// attempts per slot, never an unbounded spin.
const maxPassAttempts = 3

// passRetryDelay is the wait between two attempts inside one slot. Long enough
// that a transient outage (a database restart, a lock storm) has plausibly
// passed by the next attempt, short enough that the whole budget is spent well
// inside the local day the slot belongs to.
const passRetryDelay = 5 * time.Minute

// deliveryRetryInterval is the wait before the pass runs again the same day
// because it left something unsent (NotifyReport.Incomplete). A reminder due on
// that one day is otherwise lost. What did go out stays claimed, so a retry
// sends the rest only.
const deliveryRetryInterval = time.Hour

// markerBudget bounds one read or write of the "ran today" marker. Without it a
// database that takes the call and never answers would hold the scheduler until
// a restart.
const markerBudget = 30 * time.Second

// PassRunner is the single behavior the scheduler needs from the notify service:
// run one pass. It is satisfied by *services.WebhookNotifyService.RunOnce, kept
// as an interface so the scheduler is testable with a stub that records calls
// and never opens a socket. dryRun is always false from the scheduler — a dry
// run is an operator-CLI concern.
type PassRunner interface {
	RunOnce(ctx context.Context, now time.Time, location *time.Location, dryRun bool) (services.NotifyReport, error)
}

// MarkerStore is the narrow persistence the scheduler needs for its once-per-
// local-day marker. It is satisfied by *db.AppStateRepository (Get/Set on the
// app_state key/value table). Only the scheduler goroutine calls it.
type MarkerStore interface {
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key string, value string) error
}

// Config is the value-only configuration captured at boot. Hour is the LOCAL
// hour-of-day (0-23) the daily pass should run at; Location is the server's
// configured timezone (the same one the notify pass uses as its per-owner
// fallback — there is no separate reminder TZ).
type Config struct {
	Hour     int
	Location *time.Location
}

// Scheduler triggers the daily notify pass. It is constructed once at boot and
// driven by a single Run goroutine. All fields are set at construction and never
// mutated afterward, so the struct is safe to share by value-capture into the
// goroutine.
type Scheduler struct {
	runner PassRunner
	marker MarkerStore
	config Config

	// now returns the current instant. Injected so tests drive scheduling
	// deterministically without touching the wall clock; production passes
	// time.Now.
	now func() time.Time
	// newTimer creates a timer that fires after d. Injected so tests can make
	// "wait until next run" fire immediately (or never) without real sleeps;
	// production wraps time.NewTimer. The scheduler consumes only C() and
	// Stop(), so the fake need not be a real *time.Timer (calling Stop on a
	// hand-built *time.Timer panics on modern Go).
	newTimer func(d time.Duration) schedulerTimer
	// markerKey is the app_state key for the "ran today" date. A field (not a
	// bare const at the call site) purely so tests can assert against it.
	markerKey string
}

// schedulerTimer is the minimal timer seam the scheduler needs: a fire channel
// and a Stop. It decouples the loop from *time.Timer so tests can supply a
// fully deterministic fake (fire-now / never-fire) without constructing a real
// runtime timer.
type schedulerTimer interface {
	C() <-chan time.Time
	Stop()
}

// realTimer adapts *time.Timer to schedulerTimer for production.
type realTimer struct{ timer *time.Timer }

func (t realTimer) C() <-chan time.Time { return t.timer.C }
func (t realTimer) Stop()               { t.timer.Stop() }

func newRealTimer(d time.Duration) schedulerTimer { return realTimer{timer: time.NewTimer(d)} }

// New builds a Scheduler with production wiring: the real clock and real timers.
// runner and marker are the boot-built collaborators; config carries the local
// run hour and server location.
func New(runner PassRunner, marker MarkerStore, config Config) *Scheduler {
	return &Scheduler{
		runner:    runner,
		marker:    marker,
		config:    config,
		now:       time.Now,
		newTimer:  newRealTimer,
		markerKey: markerKey,
	}
}

// Run is the scheduler goroutine body. It runs until ctx is cancelled (the same
// signal context that stops the HTTP server), then returns so the caller can
// sequence the DB close after it. The flow is:
//
//  1. Catch-up on start: if the marker shows the last run was before today AND
//     now is at/after today's fire instant (localHourReached), run one pass immediately
//     (covers "the process was down when the scheduled hour passed"). A marker
//     equal to today means a same-day restart — skip, do not re-fire.
//  2. Loop: arm a timer to the next instant whose local hour == Hour, wait for
//     it (or ctx), run one pass (with the in-slot retries runScheduledPass
//     describes), mark today, and recompute the next instant.
//     Recomputing each cycle (rather than a fixed 24h ticker) keeps the fire
//     pinned to the wall-clock hour across DST transitions.
//
// ctx flows into every RunOnce, so a shutdown mid-pass cancels the in-flight
// outbound work.
func (s *Scheduler) Run(ctx context.Context) {
	s.runCatchUp(ctx)
	if ctx.Err() != nil {
		return
	}

	for {
		timer := s.newTimer(s.untilNextRun(s.now()))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C():
		}

		// Re-check cancellation: a timer that fires in the same scheduling round
		// as ctx cancellation must not start a pass we are trying to drain.
		if ctx.Err() != nil {
			return
		}
		s.runScheduledPass(ctx)
	}
}

// runCatchUp performs the current-day catch-up described on Run. It runs at most
// one slot — one pass plus that slot's retries — and only for TODAY: it never
// backfills historical missed days.
func (s *Scheduler) runCatchUp(ctx context.Context) {
	now := s.now()
	today := now.In(s.config.Location).Format(dateLayout)

	readCtx, cancel := context.WithTimeout(ctx, markerBudget)
	lastRun, ok, err := s.marker.Get(readCtx, s.markerKey)
	cancel()
	if err != nil {
		// A marker read failure must not fire a pass that idempotency would then
		// double-guard on the marker: fail safe by skipping catch-up. The next
		// scheduled fire still runs. #124's watermark remains the true backstop.
		log.Printf("reminder scheduler: marker read failed on startup, skipping catch-up")
		return
	}
	if ok && lastRun == today {
		// Already ran today (restart safety): do not re-fire.
		return
	}
	if !s.localHourReached(now) {
		// Today's scheduled hour has not arrived yet; the normal timer loop will
		// fire it. Nothing to catch up.
		return
	}
	s.runScheduledPass(ctx)
}

// runScheduledPass runs the notify pass for one scheduled slot, with panic
// isolation, and marks today once a pass left nothing unsent or the retries are
// over.
//
// A pass that ran but left something unsent (NotifyReport.Incomplete) runs again
// every deliveryRetryInterval while the slot's local day lasts. The day stays
// unmarked meanwhile, so a restart tries again at once.
//
// A wait that ends on a later day at or past its run hour — the computer slept —
// turns into that day's slot: the main loop would arm its timer for the day after.
//
// A pass-level error is NOT a completed day: the only error RunOnce raises at
// pass level is the owner listing failing, which returns before a single owner
// is processed, so zero reminders went out. Marking the day on it recorded an
// attempt as a success — the local day was then closed for good, and a same-day
// restart hit the marker-equals-today early return and made no call at all.
// Instead the marker is left alone and the pass is retried after
// passRetryDelay, up to maxPassAttempts attempts in this slot. Marking the day
// after the LAST failed attempt is what keeps the original anti-busy-loop
// property: a broken database costs a bounded number of attempts, then the
// scheduler waits for the next scheduled fire rather than spinning. #124's
// per-reminder watermark remains the authoritative idempotency guard, so an
// attempt that overlaps a partially delivered earlier one still sends nothing
// twice.
//
// A panic is a different failure class and keeps its own semantics: recovered so
// the scheduler survives, day NOT marked so the next fire retries, and it does
// not spend the error budget — an attempt is only worth repeating immediately
// when the failure is the transient shape a returned error describes.
//
// Each attempt resolves its own clock, so a pass always computes due reminders
// against the moment it actually runs. The MARKED day is not that clock: it is
// the slot's own day, resolved once below. The two differ whenever a slot's
// backoff crosses local midnight — reachable because runCatchUp fires at any
// hour, so a late-evening start can spend its whole budget past midnight — and
// marking the last attempt's day would then close TOMORROW, a day whose pass has
// not run and whose scheduled hour has not arrived. A restart on that day reads
// marker == today and skips its catch-up, losing exactly the day this retry
// exists to save. Guard: TestSpentBudgetMarksTheSlotsOwnDayNotTheDayItsRetriesRanInto.
func (s *Scheduler) runScheduledPass(ctx context.Context) {
	slotNow := s.now()
	now := slotNow
	failedPasses := 0
	for {
		report, completed, err := s.runPassRecovered(ctx, now)
		if !completed {
			// Panicked: leave the marker untouched so the next fire retries.
			return
		}
		var delay time.Duration
		switch {
		case err != nil:
			// The error itself is logged by reason only; RunOnce already logged the
			// per-owner detail and never surfaces reminder contents.
			failedPasses++
			if failedPasses >= maxPassAttempts {
				log.Printf("reminder scheduler: notify pass failed %d times (see prior notify logs), marking today and giving up until the next scheduled run", failedPasses)
				s.markRan(ctx, slotNow)
				return
			}
			delay = passRetryDelay
			log.Printf("reminder scheduler: notify pass returned an error (see prior notify logs), attempt %d of %d, retrying in %s", failedPasses, maxPassAttempts, delay)
		case report.Incomplete():
			failedPasses = 0
			delay = deliveryRetryInterval
			if !s.sameLocalDay(slotNow, s.now().Add(delay)) {
				log.Printf("reminder scheduler: notify pass left reminders unsent (see prior notify logs) and its day ends, giving up until the next scheduled run")
				s.markRan(ctx, slotNow)
				return
			}
			log.Printf("reminder scheduler: notify pass left reminders unsent (see prior notify logs), retrying in %s", delay)
		default:
			s.markRan(ctx, slotNow)
			return
		}
		if !s.waitBeforeRetry(ctx, delay) {
			// Shutting down mid-backoff: leave the marker untouched so the next
			// start's catch-up re-runs today's pass.
			return
		}
		now = s.now()
		if !s.sameLocalDay(slotNow, now) && s.localHourReached(now) {
			slotNow, failedPasses = now, 0
		}
	}
}

// sameLocalDay reports whether two instants fall on one local calendar day.
func (s *Scheduler) sameLocalDay(a, b time.Time) bool {
	return a.In(s.config.Location).Format(dateLayout) == b.In(s.config.Location).Format(dateLayout)
}

// waitBeforeRetry waits delay before the next attempt in this slot,
// through the same injected timer seam the main loop uses, and reports whether
// the retry may proceed. It returns false when the signal context is cancelled
// during (or in the same round as) the backoff, so a shutdown never starts a
// pass the caller is trying to drain.
func (s *Scheduler) waitBeforeRetry(ctx context.Context, delay time.Duration) bool {
	timer := s.newTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C():
	}
	// The same re-check the main loop makes after its own fire, for the same
	// reason: a backoff elapsing in the round that cancels must not start a pass.
	return ctx.Err() == nil
}

// runPassRecovered calls RunOnce inside a recover() so a panic in the batch pass
// (or anything it calls) is contained to this goroutine instead of crashing the
// process — fiber's recover middleware only covers request handlers. It returns
// completed=true when the pass ran to completion without panicking, together
// with whatever report and error the pass itself returned: a pass-level error is an
// expected-transient outcome, and what to do about it (retry, then give up for
// the day) is the caller's decision, not this function's. The recovery logs only
// a stable reason and a scrubbed stack — NEVER per-owner reminder contents
// (RunOnce itself never surfaces them).
func (s *Scheduler) runPassRecovered(ctx context.Context, now time.Time) (report services.NotifyReport, completed bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			completed = false
			err = nil
			log.Printf("reminder scheduler: notify pass panicked, recovered and continuing; stack:\n%s", debug.Stack())
		}
	}()

	report, err = s.runner.RunOnce(ctx, now, s.config.Location, false)
	return report, true, err
}

// markRan records today's local date as the last successful run. A write failure
// is logged only — it is not fatal: the worst case is the next start re-runs the
// pass, and #124's watermark still prevents a double-send.
func (s *Scheduler) markRan(ctx context.Context, now time.Time) {
	today := now.In(s.config.Location).Format(dateLayout)
	writeCtx, cancel := context.WithTimeout(ctx, markerBudget)
	defer cancel()
	if err := s.marker.Set(writeCtx, s.markerKey, today); err != nil {
		log.Printf("reminder scheduler: failed to persist last-run marker")
	}
}

// untilNextRun returns the duration from now until the next scheduled fire.
func (s *Scheduler) untilNextRun(now time.Time) time.Duration {
	return nextRun(now, s.config.Hour, s.config.Location).Sub(now)
}

// localHourReached reports whether now is at or past today's fire instant as
// nextRun computes it. Comparing clock hours instead disagrees on a spring-forward
// day: a skipped hour resolves to an earlier instant, the timer rolls past it, and
// catch-up would still wait for an hour that never comes.
// Guard: TestCatchUpAndTimerAgreeOnTodaysFire.
func (s *Scheduler) localHourReached(now time.Time) bool {
	location := s.config.Location
	return !now.Before(fireOnCalendarDay(now.In(location), s.config.Hour, location))
}
