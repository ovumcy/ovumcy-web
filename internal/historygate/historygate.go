// Package historygate bounds how many whole day histories the server holds in
// memory at once: one per account, and a fixed number in all. A caller past the
// bound waits for its turn, up to its context's deadline, and is not refused.
package historygate

import (
	"context"
	"sync"
)

// Gate hands out turns: one per owner at a time, a fixed number in all.
type Gate struct {
	total  chan struct{}
	mu     sync.Mutex
	owners map[uint]*ownerTurn
}

type ownerTurn struct {
	turn chan struct{}
	// callers counts who holds or waits for the turn, so the last one out
	// removes the entry and the map does not grow with every account seen.
	callers int
}

// New returns a gate with total turns in all; a total below 1 counts as 1.
func New(total int) *Gate {
	return &Gate{total: make(chan struct{}, max(total, 1)), owners: make(map[uint]*ownerTurn)}
}

// Acquire waits for owner's turn. The owner's own turn comes first, so requests
// of one account queue behind each other and take one place in the common queue.
// release may be called more than once.
func (gate *Gate) Acquire(ctx context.Context, owner uint) (release func(), err error) {
	own := gate.join(owner)
	select {
	case own.turn <- struct{}{}:
	case <-ctx.Done():
		gate.leave(owner, own)
		return nil, ctx.Err()
	}
	select {
	case gate.total <- struct{}{}:
	case <-ctx.Done():
		<-own.turn
		gate.leave(owner, own)
		return nil, ctx.Err()
	}
	return sync.OnceFunc(func() {
		<-gate.total
		<-own.turn
		gate.leave(owner, own)
	}), nil
}

func (gate *Gate) join(owner uint) *ownerTurn {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	own, ok := gate.owners[owner]
	if !ok {
		own = &ownerTurn{turn: make(chan struct{}, 1)}
		gate.owners[owner] = own
	}
	own.callers++
	return own
}

func (gate *Gate) leave(owner uint, own *ownerTurn) {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	own.callers--
	if own.callers == 0 {
		delete(gate.owners, owner)
	}
}

type leaseContextKey struct{}

// lease is one request's turn, taken by its first history read and kept until
// the request ends: the rows stay in memory while the answer is built.
type lease struct {
	gate    *Gate
	mu      sync.Mutex
	release func()
	ended   bool
}

// Bind gives a request a lease. The caller runs end when the request is over.
func (gate *Gate) Bind(ctx context.Context) (bound context.Context, end func()) {
	held := &lease{gate: gate}
	return context.WithValue(ctx, leaseContextKey{}, held), func() { held.giveBack(true) }
}

// Hold takes the request's turn for owner, or returns at once when the request
// already holds one. A context without a lease, or one whose request is over,
// is not limited: an operator command, the reminder pass.
//
// Never call it inside a database transaction: the turn's holder may be waiting
// for a lock that transaction has.
func Hold(ctx context.Context, owner uint) error {
	held, ok := ctx.Value(leaseContextKey{}).(*lease)
	if !ok {
		return nil
	}
	held.mu.Lock()
	defer held.mu.Unlock()
	if held.ended || held.release != nil {
		return nil
	}
	release, err := held.gate.Acquire(ctx, owner)
	if err != nil {
		return err
	}
	held.release = release
	return nil
}

// Release gives the request's turn back early, once it no longer needs the
// history it read. A later Hold takes a turn again.
func Release(ctx context.Context) {
	if held, ok := ctx.Value(leaseContextKey{}).(*lease); ok {
		held.giveBack(false)
	}
}

func (held *lease) giveBack(ended bool) {
	held.mu.Lock()
	defer held.mu.Unlock()
	if held.release != nil {
		held.release()
		held.release = nil
	}
	held.ended = held.ended || ended
}
