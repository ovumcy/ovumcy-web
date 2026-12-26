package services

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// Two saves of one closing page may reach the server in reverse order. The
// later one names the earlier, still unanswered one; once the later has
// written, the earlier is refused instead of overwriting it.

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
	replacedSaveLifetime   = 5 * time.Minute
	replacedSavesPerOwner  = 64
	replacedSavesPerServer = 4096
)

type replacedSave struct {
	userID  uint
	id      string
	expires time.Time
}

// replacedSaves is the in-memory record of replaced saves, oldest first. It
// holds no health data. Being per process, it does not order two requests
// served by two processes on one database, or either side of a restart.
type replacedSaves struct {
	mu      sync.Mutex
	entries []replacedSave
}

func (saves *replacedSaves) has(userID uint, id string, now time.Time) bool {
	saves.mu.Lock()
	defer saves.mu.Unlock()
	return slices.ContainsFunc(saves.entries, func(entry replacedSave) bool {
		return entry.userID == userID && entry.id == id && now.Before(entry.expires)
	})
}

// add records ids and returns the ones that were not recorded before.
func (saves *replacedSaves) add(userID uint, ids []string, now time.Time) []string {
	saves.mu.Lock()
	defer saves.mu.Unlock()
	saves.entries = slices.DeleteFunc(saves.entries, func(entry replacedSave) bool {
		return !now.Before(entry.expires)
	})
	var added []string
	for _, id := range ids {
		owned, oldest, known := 0, -1, false
		for index, entry := range saves.entries {
			if entry.userID != userID {
				continue
			}
			owned++
			if oldest < 0 {
				oldest = index
			}
			known = known || entry.id == id
		}
		if known {
			continue
		}
		if owned >= replacedSavesPerOwner {
			saves.entries = slices.Delete(saves.entries, oldest, oldest+1)
		} else if len(saves.entries) >= replacedSavesPerServer {
			saves.entries = slices.Delete(saves.entries, 0, 1)
		}
		saves.entries = append(saves.entries, replacedSave{userID: userID, id: id, expires: now.Add(replacedSaveLifetime)})
		added = append(added, id)
	}
	return added
}

func (saves *replacedSaves) remove(userID uint, ids []string) {
	saves.mu.Lock()
	defer saves.mu.Unlock()
	saves.entries = slices.DeleteFunc(saves.entries, func(entry replacedSave) bool {
		return entry.userID == userID && slices.Contains(ids, entry.id)
	})
}

// orderedDayWrite is one day write's place among its page's saves. begin opens
// its transaction, record is called in it, and settle takes its result. The
// owner row lock (SQLite: the database write lock taken at BEGIN) is held from
// begin until the commit, so the other save of the pair either committed
// already or checks after this one has recorded it. Recording therefore comes
// before the commit, and a transaction that then fails takes its record back.
type orderedDayWrite struct {
	service *DayService
	userID  uint
	now     time.Time
	order   SaveOrder
	added   []string
}

func (service *DayService) orderedWrite(ctx context.Context, userID uint, now time.Time) *orderedDayWrite {
	order, _ := ctx.Value(saveOrderContextKey{}).(SaveOrder)
	return &orderedDayWrite{service: service, userID: userID, now: now, order: order}
}

// begin takes the owner's locks, then refuses a replaced save.
func (write *orderedDayWrite) begin(ctx context.Context, txLogs DayLogRepository) (*DayService, error) {
	// The runner repeats a transaction on a busy database: drop the failed
	// attempt's record.
	write.takeBack()
	txService, err := write.service.lockedTxService(ctx, txLogs, write.userID)
	if err != nil {
		return nil, ErrDayEntryLoadFailed
	}
	if write.order.ID != "" && write.service.replaced.has(write.userID, write.order.ID, write.now) {
		return nil, ErrDaySaveReplaced
	}
	return txService, nil
}

func (write *orderedDayWrite) record() {
	write.added = write.service.replaced.add(write.userID, write.order.Replaces, write.now)
}

func (write *orderedDayWrite) settle(err error) error {
	if err != nil {
		write.takeBack()
	}
	return err
}

func (write *orderedDayWrite) takeBack() {
	write.service.replaced.remove(write.userID, write.added)
	write.added = nil
}
