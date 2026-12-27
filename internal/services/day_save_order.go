package services

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

// The saves of one page may reach the server in any order, and any number of
// them may still be unanswered when the next one goes out. So a page numbers its
// day writes, and once one has written, an earlier one of the same form arriving
// late is refused instead of overwriting it. When the earlier landed first, what
// it left is the page's own doing, so the later save is not refused for it,
// while anything else that changed since the page was rendered still refuses it.

// ErrDaySaveReplaced refuses a day write arriving after a later write of the
// same page that replaces it. Nothing is written.
var ErrDaySaveReplaced = errors.New("day save replaced by a later one")

// errDayDeleteRepeated answers a delete that this server already carried out: a
// browser may send a DELETE again when its connection breaks.
var errDayDeleteRepeated = errors.New("day delete already carried out")

// SaveOrder is a day write's place among the writes of the page it was sent
// from. The zero value has none.
type SaveOrder struct {
	// Page is the page's own random id.
	Page string
	// Form tells the forms of one page apart: a save replaces the earlier saves
	// of its own form and the earlier deletes of the day. deleteForm marks a
	// delete, which replaces every earlier write of the day.
	Form int
	// Number rises with every day write of the page.
	Number int
	// OpenFrom is the oldest write this one replaces that the page has no answer
	// to, Number itself when there is none. What an answered write left is in the
	// bases the page sends, so only the others are judged as the page's own.
	OpenFrom int
}

const deleteForm = 0

type saveOrderContextKey struct{}

// WithSaveOrder carries order to the day write run under ctx.
func WithSaveOrder(ctx context.Context, order SaveOrder) context.Context {
	return context.WithValue(ctx, saveOrderContextKey{}, order)
}

const (
	savedFormLifetime   = 5 * time.Minute
	savedFormsPerOwner  = 64
	savedFormsPerServer = 4096
)

// savedFormKey names one form of one page on one day; deleteForm stands for the
// page's deletes of that day.
type savedFormKey struct {
	userID uint
	page   string
	day    string
	form   int
}

// savedForm is what the committed writes of one form did: the number of the last
// one, and per part of the day the last one that left something there.
type savedForm struct {
	savedFormKey
	expires time.Time
	last    int
	left    map[string]leftPart
}

type leftPart struct {
	number int
	digest [sha256.Size]byte
}

// savedForms is an in-memory record, the longest unused first. Being per
// process, it does not order two requests served by two processes on one
// database, or either side of a restart.
type savedForms struct {
	mu    sync.Mutex
	forms []savedForm
}

// replacing lists the forms whose writes order replaces, or is replaced by.
func (saves *savedForms) replacing(userID uint, day string, order SaveOrder, now time.Time) []savedForm {
	if order.Page == "" {
		return nil
	}
	saves.mu.Lock()
	defer saves.mu.Unlock()
	var found []savedForm
	for _, saved := range saves.forms {
		if saved.userID == userID && saved.page == order.Page && saved.day == day && now.Before(saved.expires) &&
			(saved.form == order.Form || saved.form == deleteForm || order.Form == deleteForm) {
			saved.left = maps.Clone(saved.left)
			found = append(found, saved)
		}
	}
	return found
}

// add records a committed write of key.
func (saves *savedForms) add(key savedFormKey, number int, left landedSave, now time.Time) {
	saves.mu.Lock()
	defer saves.mu.Unlock()
	saves.forms = slices.DeleteFunc(saves.forms, func(other savedForm) bool { return !now.Before(other.expires) })
	saved := savedForm{savedFormKey: key, left: map[string]leftPart{}}
	owned, oldest := 0, -1
	for index := 0; index < len(saves.forms); index++ {
		switch other := saves.forms[index]; {
		case other.savedFormKey == key:
			saved = other
			saves.forms = slices.Delete(saves.forms, index, index+1)
			index--
		case other.userID == key.userID:
			if owned++; oldest < 0 {
				oldest = index
			}
		}
	}
	if owned >= savedFormsPerOwner {
		saves.forms = slices.Delete(saves.forms, oldest, oldest+1)
	} else if len(saves.forms) >= savedFormsPerServer {
		saves.forms = slices.Delete(saves.forms, 0, 1)
	}
	saved.expires, saved.last = now.Add(savedFormLifetime), number
	for part, digest := range left {
		saved.left[part] = leftPart{number: number, digest: digest}
	}
	saves.forms = append(saves.forms, saved)
}

// landedSave is what one committed save left of its day: a keyed digest per
// field it named or changed, and per part of shown_day its page had been shown.
// It never holds a value.
type landedSave map[string][sha256.Size]byte

var landedSaveKey = []byte(rand.Text())

// The parts of shown_day in a landedSave, beside the names of dayFields. What a
// delete takes along (DayShown.Delete) is not one: its question has to have
// counted exactly the days that go, whoever filled them.
const (
	shownContentPart   = "shown content"
	shownPeriodOffPart = "shown period off"
	shownDetailsPart   = "shown details"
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
	// earlier are the page's committed writes this one replaces.
	earlier []savedForm
	// left is what this write leaves, recorded once it committed.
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
	write.earlier, write.left = nil, landedSave{}
	txService, err := write.service.lockedTxService(ctx, txLogs, write.userID)
	if err != nil {
		return nil, ErrDayEntryLoadFailed
	}
	write.earlier = write.service.saves.replacing(write.userID, write.day, write.order, write.now)
	last, deleted := 0, 0
	for _, saved := range write.earlier {
		last = max(last, saved.last)
		if saved.form == deleteForm {
			deleted = saved.last
		}
	}
	switch {
	case last == 0 || last < write.order.Number:
	case write.order.Form == deleteForm && deleted == write.order.Number && last == deleted:
		return nil, errDayDeleteRepeated
	default:
		return nil, ErrDaySaveReplaced
	}
	txService.ordered = write
	return txService, nil
}

func (write *orderedDayWrite) settle(err error) error {
	if err == nil && write.order.Page != "" {
		key := savedFormKey{userID: write.userID, page: write.order.Page, day: write.day, form: write.order.Form}
		write.service.saves.add(key, write.order.Number, write.left, write.now)
	}
	return err
}

func (write *orderedDayWrite) digest(part string, value any) [sha256.Size]byte {
	mac := hmac.New(sha256.New, landedSaveKey)
	_, _ = fmt.Fprintf(mac, "%d|%s|%s|%v", write.userID, write.day, part, value)
	return [sha256.Size]byte(mac.Sum(nil))
}

func (write *orderedDayWrite) leaves(part string, value any) {
	write.left[part] = write.digest(part, value)
}

// leftByReplaced reports whether value is what the page's own earlier writes, of
// those it has no answer to, last left in part.
func (write *orderedDayWrite) leftByReplaced(part string, value any) bool {
	var latest leftPart
	for _, saved := range write.earlier {
		if left, ok := saved.left[part]; ok && left.number >= write.order.OpenFrom && left.number > latest.number {
			latest = left
		}
	}
	return latest.number > 0 && latest.digest == write.digest(part, value)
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
// The days a delete takes along have to be the same: its question named their
// number. The page sends the parts whole, so an empty one holds nothing.
func (write *orderedDayWrite) shows(sent DayShown, before DayShown) shownParts {
	return shownParts{
		content:   sent.Content == before.Content || write.leftByReplaced(shownContentPart, before.Content),
		periodOff: sent.PeriodOff == before.PeriodOff || write.leftByReplaced(shownPeriodOffPart, before.PeriodOff),
		details:   sent.Details == before.Details || write.leftByReplaced(shownDetailsPart, before.Details),
		deletes:   sent.Delete == before.Delete,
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
	if write.order.Page != "" {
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
	if !held.content && (write.order.Page == "" || (!held.periodOff && !held.details)) {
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
	return next, nil
}
