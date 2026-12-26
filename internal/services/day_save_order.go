package services

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Two saves of one closing page may reach the server in reverse order. The
// later one names the earlier, still unanswered one; once the later has
// written, the earlier is refused instead of overwriting it. When the earlier
// landed first, what it left is the page's own doing, so the later save is not
// refused for it, while anything else that changed since the page was rendered
// still refuses it.

// ErrDaySaveReplaced refuses a day save that a later save of the same page
// named and that has already written. Nothing is written.
var ErrDaySaveReplaced = errors.New("day save replaced by a later one")

// SaveOrder is what a day write says about its place among its page's saves:
// its own random id, and the ids of the unanswered saves it replaces. Both are
// optional.
type SaveOrder struct {
	ID       string
	Replaces []string
}

type saveOrderContextKey struct{}

// WithSaveOrder carries order to the day write run under ctx.
func WithSaveOrder(ctx context.Context, order SaveOrder) context.Context {
	return context.WithValue(ctx, saveOrderContextKey{}, order)
}

const (
	recordedSaveLifetime   = 5 * time.Minute
	recordedSavesPerOwner  = 64
	recordedSavesPerServer = 4096
)

type recordedSave[T any] struct {
	userID  uint
	id      string
	expires time.Time
	value   T
}

// recordedSaves is an in-memory record kept per save id, oldest first. Being
// per process, it does not order two requests served by two processes on one
// database, or either side of a restart.
type recordedSaves[T any] struct {
	mu      sync.Mutex
	entries []recordedSave[T]
}

func (saves *recordedSaves[T]) find(userID uint, id string, now time.Time) (T, bool) {
	saves.mu.Lock()
	defer saves.mu.Unlock()
	for _, entry := range saves.entries {
		if entry.userID == userID && entry.id == id && now.Before(entry.expires) {
			return entry.value, true
		}
	}
	var none T
	return none, false
}

// add records value under id. An id already recorded keeps its first record: a
// re-sent request says nothing new.
func (saves *recordedSaves[T]) add(userID uint, id string, value T, now time.Time) {
	saves.mu.Lock()
	defer saves.mu.Unlock()
	saves.entries = slices.DeleteFunc(saves.entries, func(entry recordedSave[T]) bool {
		return !now.Before(entry.expires)
	})
	owned, oldest := 0, -1
	for index, entry := range saves.entries {
		if entry.userID != userID {
			continue
		}
		if entry.id == id {
			return
		}
		owned++
		if oldest < 0 {
			oldest = index
		}
	}
	if owned >= recordedSavesPerOwner {
		saves.entries = slices.Delete(saves.entries, oldest, oldest+1)
	} else if len(saves.entries) >= recordedSavesPerServer {
		saves.entries = slices.Delete(saves.entries, 0, 1)
	}
	saves.entries = append(saves.entries, recordedSave[T]{userID: userID, id: id, expires: now.Add(recordedSaveLifetime), value: value})
}

// landedSave is what one committed save left of its day: a keyed digest per
// field it named or changed, and per part of shown_day its page had been shown.
// It never holds a value.
type landedSave map[string][sha256.Size]byte

var landedSaveKey = []byte(rand.Text())

// The parts of shown_day in a landedSave, beside the names of dayFields.
const (
	shownContentPart   = "shown content"
	shownPeriodOffPart = "shown period off"
	shownDetailsPart   = "shown details"
	shownDeletePart    = "shown delete"
)

// ownerGate lets one day write of an account run at a time in this process. It
// is taken before the write's transaction and left after its outcome is
// recorded, so a waiting save never judges a record of a write that may still
// fail to commit, and holds no database connection or lock while it waits. On
// SQLite, where transactions queue for the whole database, it also leaves an
// account's day writes one place in that queue, however many of them wait.
// Never enter it inside a transaction.
type ownerGate struct {
	mu     sync.Mutex
	owners map[uint]*ownerTurn
}

type ownerTurn struct {
	taken chan struct{}
	users int
}

// enter waits for the account's turn, or for ctx. leave must be called once.
func (gate *ownerGate) enter(ctx context.Context, userID uint) (leave func(), err error) {
	gate.mu.Lock()
	turn := gate.owners[userID]
	if turn == nil {
		if gate.owners == nil {
			gate.owners = map[uint]*ownerTurn{}
		}
		turn = &ownerTurn{taken: make(chan struct{}, 1)}
		gate.owners[userID] = turn
	}
	turn.users++
	gate.mu.Unlock()

	forget := func() {
		gate.mu.Lock()
		defer gate.mu.Unlock()
		if turn.users--; turn.users == 0 {
			delete(gate.owners, userID)
		}
	}
	select {
	case turn.taken <- struct{}{}:
		return func() {
			<-turn.taken
			forget()
		}, nil
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}

// orderedDayWrite is one day write's place among its page's saves. It holds the
// account's gate from orderedWrite until leave; begin opens its transaction,
// and settle takes that transaction's result and records the write only when it
// committed.
type orderedDayWrite struct {
	service *DayService
	userID  uint
	day     string
	now     time.Time
	order   SaveOrder
	leave   func()
	// landed are the replaced saves that landed before this write.
	landed []landedSave
	// left is what this write leaves, recorded under its own id.
	left landedSave
}

func (service *DayService) orderedWrite(ctx context.Context, userID uint, day time.Time, now time.Time) (*orderedDayWrite, error) {
	leave, err := service.gate.enter(ctx, userID)
	if err != nil {
		return nil, err
	}
	order, _ := ctx.Value(saveOrderContextKey{}).(SaveOrder)
	return &orderedDayWrite{service: service, userID: userID, day: CalendarDayKey(day), now: now, order: order, leave: leave}, nil
}

// begin takes the owner's locks, then refuses a replaced save. The runner may
// repeat a transaction on a busy database, so it starts the write over.
func (write *orderedDayWrite) begin(ctx context.Context, txLogs DayLogRepository) (*DayService, error) {
	write.landed, write.left = nil, landedSave{}
	txService, err := write.service.lockedTxService(ctx, txLogs, write.userID)
	if err != nil {
		return nil, ErrDayEntryLoadFailed
	}
	if _, replaced := write.service.replaced.find(write.userID, write.order.ID, write.now); replaced {
		return nil, ErrDaySaveReplaced
	}
	for _, id := range write.order.Replaces {
		if landed, ok := write.service.landed.find(write.userID, id, write.now); ok {
			write.landed = append(write.landed, landed)
		}
	}
	txService.ordered = write
	return txService, nil
}

func (write *orderedDayWrite) settle(err error) error {
	if err != nil {
		return err
	}
	for _, id := range write.order.Replaces {
		write.service.replaced.add(write.userID, id, struct{}{}, write.now)
	}
	if write.order.ID != "" {
		write.service.landed.add(write.userID, write.order.ID, write.left, write.now)
	}
	return nil
}

func (write *orderedDayWrite) digest(part string, value any) [sha256.Size]byte {
	mac := hmac.New(sha256.New, landedSaveKey)
	_, _ = fmt.Fprintf(mac, "%d|%s|%s|%v", write.userID, write.day, part, value)
	return [sha256.Size]byte(mac.Sum(nil))
}

func (write *orderedDayWrite) leaves(part string, value any) {
	write.left[part] = write.digest(part, value)
}

// leftByReplaced reports whether value is what a save this one replaces, and
// that landed first, left in part.
func (write *orderedDayWrite) leftByReplaced(part string, value any) bool {
	if len(write.landed) == 0 {
		return false
	}
	digest := write.digest(part, value)
	return slices.ContainsFunc(write.landed, func(landed landedSave) bool {
		left, ok := landed[part]
		return ok && left == digest
	})
}

// shownParts are the parts of a day its page was shown as they stand now.
type shownParts struct {
	content   bool
	periodOff bool
	details   bool
	deletes   bool
}

// shows compares sent, what the page was shown, with the day as it is: a part
// holds when it is the same, or is what a save this one replaces answered with.
// The page sends the parts whole, so an empty one holds nothing.
func (write *orderedDayWrite) shows(sent DayShown, before DayShown) shownParts {
	return shownParts{
		content:   sent.Content == before.Content || write.leftByReplaced(shownContentPart, before.Content),
		periodOff: sent.PeriodOff == before.PeriodOff || write.leftByReplaced(shownPeriodOffPart, before.PeriodOff),
		details:   sent.Details == before.Details || write.leftByReplaced(shownDetailsPart, before.Details),
		deletes:   sent.Delete == before.Delete || write.leftByReplaced(shownDeletePart, before.Delete),
	}
}

// noteLeft runs in the transaction after the write and notes what it left, for
// a later save that replaces it. before is the day it wrote over; nil says it
// stated the whole day. held is what its page had been shown; a part it had not
// is left out, since a later save of that page has not been shown it either. It
// returns the day's fingerprint now, zero when neither the page nor the record
// takes one.
func (service *DayService) noteLeft(ctx context.Context, dayStart time.Time, before *DayEntryInput, fields DayEntryFields, held shownParts, location *time.Location) (DayShown, error) {
	write := service.ordered
	if write.order.ID != "" {
		row, _, err := service.logs.FindByUserAndDayRangeForUpdate(ctx, write.userID, dayStart, dayStart.AddDate(0, 0, 1))
		if err != nil {
			return DayShown{}, ErrDayEntryLoadFailed
		}
		after := normalizedStoredDayEntry(row)
		for _, field := range dayFields {
			value := field.value(after)
			if before == nil || field.named(fields) || field.value(*before) != value {
				write.leaves(field.name, value)
			}
		}
	}
	if !held.content && (write.order.ID == "" || (!held.periodOff && !held.details && !held.deletes)) {
		return DayShown{}, nil
	}
	next, err := service.dayShownNow(ctx, write.userID, dayStart, write.now, location)
	if err != nil {
		return DayShown{}, err
	}
	if held.content {
		write.leaves(shownContentPart, next.Content)
	}
	if held.periodOff {
		write.leaves(shownPeriodOffPart, next.PeriodOff)
	}
	if held.details {
		write.leaves(shownDetailsPart, next.Details)
	}
	if held.deletes {
		write.leaves(shownDeletePart, next.Delete)
	}
	return next, nil
}
