package reminders

import (
	"context"
	"log"
	"sync"
	"time"
)

// DefaultStopBudget bounds how long the caller waits for an in-flight pass to
// unwind after the signal context is cancelled. It outlasts
// db.ClaimReleaseBudget, the write that gives a cut-off reminder back: closing
// the database under that write would keep the claim and lose the reminder. It
// stays under the server's own stop budget, beside which it runs (DrainOnStop), so the
// scheduler never dominates a stop; if a pass does not finish in time the caller logs
// and proceeds (the leaked run is bounded by #124's outbound timeout plus the
// cancelled ctx that already flowed into RunOnce).
const DefaultStopBudget = 7 * time.Second

// Start launches the scheduler goroutine bound to ctx and returns a channel that
// closes when Run has fully returned (ctx cancelled and any in-flight pass
// unwound). Keeping the goroutine launch + the completion signal here lets
// cmd/ovumcy stay a ~3-line glue call and keeps the drain logic unit-testable.
//
// ctx MUST be the server's signal context so the scheduler stops on the same
// SIGINT/SIGTERM that stops the HTTP server. The launched goroutine never
// touches the fiber app or its shutdown.
//
// A runner that also serves the hourly cycle-day pass gets a second goroutine;
// done closes only once both loops have returned.
func (s *Scheduler) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	var loops sync.WaitGroup
	loops.Go(func() { s.Run(ctx) })
	if hourly, ok := s.runner.(CycleDayPassRunner); ok {
		loops.Go(func() { s.RunHourly(ctx, hourly) })
	}
	go func() {
		loops.Wait()
		close(done)
	}()
	return done
}

// DrainOnStop runs Drain once ctx is done and closes the returned channel when it
// returns. Its budget runs from the stop itself, beside the server's wait for open
// requests: one after the other would outlast the time a container gets.
func DrainOnStop(ctx context.Context, done <-chan struct{}, budget time.Duration) <-chan struct{} {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		Drain(done, budget)
	}()
	return drained
}

// Drain waits up to budget for done to close (the scheduler goroutine returning),
// then returns. The DB is closed only after it, so the database stays open until the
// last reminder read/write completes. On timeout it logs and returns anyway; the
// caller then closes the DB regardless, keeping "DB closes on both exit paths" true.
func Drain(done <-chan struct{}, budget time.Duration) {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		log.Printf("reminder scheduler: drain timed out after %s, proceeding with shutdown", budget)
	}
}
