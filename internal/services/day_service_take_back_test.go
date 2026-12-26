package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// newTickedTopUp has the 10th as a period day and the 13th ticked by hand on
// the 13th, so that tick filled the 11th and the 12th.
func newTickedTopUp(t *testing.T) (*DayService, *dayLogRepositoryStub, *dayUserRepositoryStub) {
	t.Helper()
	service, logs, users := newTopUpService(true, 5)
	seedTopUpRow(logs, 10, models.DailyLog{IsPeriod: true, Flow: models.FlowMedium})
	markTopUpPeriodDay(t, service, 13, 13)
	requireTopUpPeriodRow(t, logs, 11)
	requireTopUpPeriodRow(t, logs, 12)
	// The database stamps a row on create and the stub does not, so the days are
	// given the stamps a stored tick of the 13th leaves.
	stampTopUpTick(logs, 13, 12, 11)
	return service, logs, users
}

func stampTopUpTick(logs *dayLogRepositoryStub, ticked int, filled ...int) {
	markedAt := time.Date(2026, time.February, ticked, 12, 0, 0, 0, time.UTC)
	byHand := false
	anchor := logs.entries[topUpKey(ticked)]
	anchor.CreatedAt, anchor.AutoFilled = markedAt, &byHand
	logs.entries[topUpKey(ticked)] = anchor
	for _, day := range filled {
		row := logs.entries[topUpKey(day)]
		row.CreatedAt = filledByTickStamp(markedAt, day-ticked)
		logs.entries[topUpKey(day)] = row
	}
}

func unTickTopUpDay(service *DayService, day int) error {
	now := time.Date(2026, time.February, day, 13, 0, 0, 0, time.UTC)
	_, err := service.UpsertDayEntryWithAutoFillAt(context.Background(), topUpOwnerID, topUpDay(day),
		DayEntryInput{IsPeriod: false, Flow: models.FlowNone}, now, time.UTC)
	return err
}

func TestTakingATickBackRemovesTheDaysItFilled(t *testing.T) {
	operations := map[string]func(service *DayService) error{
		"un-tick": func(service *DayService) error { return unTickTopUpDay(service, 13) },
		"delete": func(service *DayService) error {
			return service.DeleteDayEntry(context.Background(), topUpOwnerID, topUpDay(13), nil)
		},
	}
	for name, operation := range operations {
		t.Run(name, func(t *testing.T) {
			service, logs, _ := newTickedTopUp(t)
			if err := operation(service); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			requireTopUpNoRow(t, logs, 11, 12)
			requireTopUpPeriodRow(t, logs, 10)
		})
	}
}

// The stored start is a day the owner named, whatever its row's stamp says.
func TestTakingATickBackStopsAtTheStoredStart(t *testing.T) {
	service, logs, users := newTickedTopUp(t)
	start := topUpDay(12)
	users.settings.LastPeriodStart = &start
	if err := unTickTopUpDay(service, 13); err != nil {
		t.Fatalf("un-tick: %v", err)
	}
	requireTopUpPeriodRow(t, logs, 11)
	requireTopUpPeriodRow(t, logs, 12)
}

func TestFilledByTickStampLeavesAnUnknownMarkToTheWrite(t *testing.T) {
	if got := filledByTickStamp(time.Time{}, -3); !got.IsZero() {
		t.Fatalf("expected no stamp without the ticked day's own, got %v", got)
	}
}

// failingDeleteLogs fails every delete of a stored day.
type failingDeleteLogs struct {
	*dayLogRepositoryStub
	failFrom time.Time
}

func (logs failingDeleteLogs) DeleteByUserAndDayRange(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) error {
	if canonicalStoredDayDate(dayStart).Equal(logs.failFrom) {
		return context.DeadlineExceeded
	}
	return logs.dayLogRepositoryStub.DeleteByUserAndDayRange(ctx, userID, dayStart, dayEnd)
}

func TestTakingATickBackSurfacesItsFailures(t *testing.T) {
	cases := map[string]func(logs *dayLogRepositoryStub, users *dayUserRepositoryStub) DayLogRepository{
		"the locking read of a filled day": func(logs *dayLogRepositoryStub, _ *dayUserRepositoryStub) DayLogRepository {
			logs.findErrByDay[topUpKey(12)] = context.DeadlineExceeded
			return logs
		},
		"the delete of a filled day": func(logs *dayLogRepositoryStub, _ *dayUserRepositoryStub) DayLogRepository {
			return failingDeleteLogs{logs, topUpDay(12)}
		},
		"the stored start": func(logs *dayLogRepositoryStub, users *dayUserRepositoryStub) DayLogRepository {
			users.loadErr = context.DeadlineExceeded
			return logs
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			_, logs, users := newTickedTopUp(t)
			service := NewDayService(arrange(logs, users), users)
			anchor := logs.entries[topUpKey(13)]
			if err := service.takeBackDaysFilledByTick(context.Background(), topUpOwnerID, topUpDay(13), anchor, nil); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected the failure to surface, got %v", err)
			}
			if err := service.DeleteDayEntry(context.Background(), topUpOwnerID, topUpDay(13), time.UTC); !errors.Is(err, ErrDeleteDayFailed) {
				t.Fatalf("delete: expected %v, got %v", ErrDeleteDayFailed, err)
			}
			logs.entries[topUpKey(13)] = anchor
			if err := unTickTopUpDay(service, 13); err == nil {
				t.Fatal("un-tick: expected the failure to refuse the save")
			}
		})
	}

	t.Run("the read of the deleted day itself", func(t *testing.T) {
		service, logs, _ := newTickedTopUp(t)
		logs.findErrByDay[topUpKey(13)] = context.DeadlineExceeded
		if err := service.DeleteDayEntry(context.Background(), topUpOwnerID, topUpDay(13), time.UTC); !errors.Is(err, ErrDeleteDayFailed) {
			t.Fatalf("expected %v, got %v", ErrDeleteDayFailed, err)
		}
		requireTopUpPeriodRow(t, logs, 13)
	})
}

func TestClearingTheDaysAfterAnUnTickedDay(t *testing.T) {
	t.Run("surfaces a failed locking read", func(t *testing.T) {
		service, logs, _ := newTickedTopUp(t)
		anchor := logs.entries[topUpKey(13)]
		logs.findErrByDay[topUpKey(14)] = context.DeadlineExceeded
		if err := service.ClearAutoFilledPeriodNeighbors(context.Background(), topUpOwnerID, topUpDay(13), 5, anchor, time.UTC); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected the failure to surface, got %v", err)
		}
	})

	t.Run("leaves every day when the day was not a period day", func(t *testing.T) {
		service, logs, _ := newTickedTopUp(t)
		notPeriod := logs.entries[topUpKey(10)]
		notPeriod.IsPeriod = false
		if err := service.ClearAutoFilledPeriodNeighbors(context.Background(), topUpOwnerID, topUpDay(10), 5, notPeriod, time.UTC); err != nil {
			t.Fatalf("clear: %v", err)
		}
		requireTopUpPeriodRow(t, logs, 11)
		requireTopUpPeriodRow(t, logs, 12)
	})
}
