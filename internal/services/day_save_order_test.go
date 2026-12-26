package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestReplacedSavesAreBoundedPerOwnerAndInTotal(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var saves replacedSaves

	saves.add(7, []string{"other-owner"}, now)
	for index := range replacedSavesPerOwner + 1 {
		saves.add(1, []string{fmt.Sprintf("id-%d", index)}, now)
	}
	if saves.has(1, "id-0", now) || !saves.has(1, "id-1", now) {
		t.Fatal("one owner over its bound must lose its own oldest, and only it")
	}
	if !saves.has(7, "other-owner", now) {
		t.Fatal("one owner's saves evicted another's")
	}
	if added := saves.add(1, []string{"id-5"}, now); added != nil {
		t.Fatalf("a recorded id reported as added: %v", added)
	}

	for owner := range uint(replacedSavesPerServer) {
		saves.add(owner+100, []string{"one"}, now)
	}
	if len(saves.entries) != replacedSavesPerServer {
		t.Fatalf("%d entries, bound is %d", len(saves.entries), replacedSavesPerServer)
	}
	if saves.has(7, "other-owner", now) || !saves.has(replacedSavesPerServer+99, "one", now) {
		t.Fatal("over the total bound the oldest entry goes first")
	}
}

func TestReplacedSavesExpire(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var saves replacedSaves
	saves.add(1, []string{"a"}, now)
	if !saves.has(1, "a", now.Add(replacedSaveLifetime-time.Second)) {
		t.Fatal("gone before its lifetime")
	}
	later := now.Add(replacedSaveLifetime)
	if saves.has(1, "a", later) {
		t.Fatal("kept past its lifetime")
	}
	saves.add(1, []string{"b"}, later)
	if len(saves.entries) != 1 {
		t.Fatalf("%d entries, the expired one stays", len(saves.entries))
	}
}

// runOrderedDayWrite is the shape of the day service's own ordered writes.
func runOrderedDayWrite(service *DayService, ctx context.Context, userID uint, now time.Time, write func(*DayService) error) error {
	ordered := service.orderedWrite(ctx, userID, now)
	return ordered.settle(service.withinTransaction(ctx, userID, func(txLogs DayLogRepository) error {
		txService, err := ordered.begin(ctx, txLogs)
		if err != nil {
			return err
		}
		if err := write(txService); err != nil {
			return err
		}
		ordered.record()
		return nil
	}))
}

// unreadableStartLogs passes the owner-session check and then cannot read the
// stored start the day write locks next.
type unreadableStartLogs struct{ checkedOnlyTxLogs }

func (*unreadableStartLogs) LoadLastPeriodStartForUpdate(context.Context, uint) (*time.Time, error) {
	return nil, errors.New("read failed")
}

func TestADayWriteWhoseOwnerLockReadFailsWritesNothing(t *testing.T) {
	service := &DayService{runInTx: func(_ context.Context, fn func(DayLogRepository) error) error {
		return fn(&unreadableStartLogs{})
	}}
	err := runOrderedDayWrite(service, WithOwnerSession(context.Background(), 1, 1), 1, time.Now(), func(*DayService) error {
		t.Fatal("wrote without the lock")
		return nil
	})
	if !errors.Is(err, ErrDayEntryLoadFailed) {
		t.Fatalf("err = %v", err)
	}
}

func TestAReplacedDaySaveIsRefusedBeforeItWrites(t *testing.T) {
	service := &DayService{runInTx: func(_ context.Context, fn func(DayLogRepository) error) error {
		return fn(&checkedOnlyTxLogs{})
	}}
	service.replaced.add(1, []string{"a"}, time.Now())
	ctx := WithSaveOrder(WithOwnerSession(context.Background(), 1, 1), SaveOrder{ID: "a"})
	err := runOrderedDayWrite(service, ctx, 1, time.Now(), func(*DayService) error {
		t.Fatal("a replaced save wrote")
		return nil
	})
	if !errors.Is(err, ErrDaySaveReplaced) {
		t.Fatalf("err = %v", err)
	}
}

// A transaction that records and then fails to commit leaves nothing recorded,
// and so does an attempt the busy retry repeats.
func TestAFailedCommitRecordsNoReplacedSave(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	failure := errors.New("commit failed")
	attempts := 0
	service := &DayService{runInTx: func(_ context.Context, fn func(DayLogRepository) error) error {
		attempts++
		if err := fn(&checkedOnlyTxLogs{}); err != nil {
			return err
		}
		if err := fn(&checkedOnlyTxLogs{}); err != nil {
			return err
		}
		return failure
	}}
	ctx := WithSaveOrder(WithOwnerSession(context.Background(), 1, 1), SaveOrder{Replaces: []string{"a"}})
	err := runOrderedDayWrite(service, ctx, 1, now, func(*DayService) error { return nil })
	if !errors.Is(err, failure) || attempts != 1 {
		t.Fatalf("err = %v after %d attempts", err, attempts)
	}
	if service.replaced.has(1, "a", now) {
		t.Fatal("a save that never committed replaces nothing")
	}
}
