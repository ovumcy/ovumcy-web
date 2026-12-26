package services

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"gorm.io/gorm"
)

func TestRecordedSavesAreBoundedPerOwnerAndInTotal(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var saves recordedSaves[int]
	has := func(userID uint, id string) bool {
		_, found := saves.find(userID, id, now)
		return found
	}

	saves.add(7, "other-owner", 0, now)
	for index := range recordedSavesPerOwner + 1 {
		saves.add(1, fmt.Sprintf("id-%d", index), index, now)
	}
	if has(1, "id-0") || !has(1, "id-1") {
		t.Fatal("one owner over its bound must lose its own oldest, and only it")
	}
	if !has(7, "other-owner") {
		t.Fatal("one owner's saves evicted another's")
	}
	saves.add(1, "id-5", -1, now)
	if value, _ := saves.find(1, "id-5", now); value != 5 || !has(1, "id-1") {
		t.Fatalf("an id recorded again: value %d, want its first", value)
	}

	for owner := range uint(recordedSavesPerServer) {
		saves.add(owner+100, "one", 0, now)
	}
	if len(saves.entries) != recordedSavesPerServer {
		t.Fatalf("%d entries, bound is %d", len(saves.entries), recordedSavesPerServer)
	}
	if has(7, "other-owner") || !has(recordedSavesPerServer+99, "one") {
		t.Fatal("over the total bound the oldest entry goes first")
	}
}

func TestRecordedSavesExpire(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var saves recordedSaves[struct{}]
	saves.add(1, "a", struct{}{}, now)
	if _, found := saves.find(1, "a", now.Add(recordedSaveLifetime-time.Second)); !found {
		t.Fatal("gone before its lifetime")
	}
	later := now.Add(recordedSaveLifetime)
	if _, found := saves.find(1, "a", later); found {
		t.Fatal("kept past its lifetime")
	}
	saves.add(1, "b", struct{}{}, later)
	if len(saves.entries) != 1 {
		t.Fatalf("%d entries, the expired one stays", len(saves.entries))
	}
}

// Every field a partial write can name is one a landed save is remembered for.
func TestDayFieldsCoverEveryNameableField(t *testing.T) {
	names := reflect.TypeFor[DayEntryFields]()
	if len(dayFields) != names.NumField() {
		t.Fatalf("%d day fields, DayEntryFields has %d", len(dayFields), names.NumField())
	}
	for index := range names.NumField() {
		var fields DayEntryFields
		reflect.ValueOf(&fields).Elem().Field(index).SetBool(true)
		if !slices.ContainsFunc(dayFields, func(field dayField) bool { return field.named(fields) }) {
			t.Errorf("no day field for %s", names.Field(index).Name)
		}
	}
}

func TestTheOwnerGateLetsOneWriteOfAnAccountRunAtATime(t *testing.T) {
	var gate ownerGate
	leave, err := gate.enter(context.Background(), 1)
	if err != nil {
		t.Fatalf("enter: %v", err)
	}
	other, err := gate.enter(context.Background(), 2)
	if err != nil {
		t.Fatalf("another account waits: %v", err)
	}
	other()

	cancelled, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		_, err := gate.enter(cancelled, 1)
		waiting <- err
	}()
	select {
	case err := <-waiting:
		t.Fatalf("a second write entered: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	if err := <-waiting; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the request's", err)
	}
	leave()
	if len(gate.owners) != 0 {
		t.Fatalf("%d accounts kept with nobody writing", len(gate.owners))
	}
}

// Every day write waits its account's turn, and a request that ends while
// waiting writes nothing.
func TestADayWriteWhoseRequestEndsWhileItWaitsWritesNothing(t *testing.T) {
	service := &DayService{runInTx: func(context.Context, func(DayLogRepository) error) error {
		t.Fatal("opened a transaction")
		return nil
	}}
	leave, err := service.gate.enter(context.Background(), 1)
	if err != nil {
		t.Fatalf("enter: %v", err)
	}
	defer leave()
	ctx, cancel := context.WithCancel(WithOwnerSession(context.Background(), 1, 1))
	cancel()
	now := time.Now()
	fields := DayEntryFields{Mood: true}
	for name, write := range map[string]func() error{
		"partial": func() error {
			_, err := service.PatchDayEntryWithAutoFillAt(ctx, 1, now, DayEntryInput{Mood: 3}, fields, DayEntryBase{}, now, time.UTC)
			return err
		},
		"full": func() error {
			_, err := service.UpsertDayEntryWithAutoFillAt(ctx, 1, now, DayEntryInput{Flow: "none"}, now, time.UTC)
			return err
		},
		"delete": func() error { return service.DeleteDayEntry(ctx, 1, now, time.UTC) },
		"mark": func() error {
			return service.MarkCycleStartManually(ctx, 1, now, now, time.UTC, ManualCycleStartOptions{})
		},
	} {
		if err := write(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// runOrderedDayWrite is the shape of the day service's own ordered writes.
func runOrderedDayWrite(service *DayService, ctx context.Context, userID uint, now time.Time, write func(*DayService) error) error {
	ordered, err := service.orderedWrite(ctx, userID, now, now)
	if err != nil {
		return err
	}
	defer ordered.leave()
	return ordered.settle(service.withinTransaction(ctx, userID, func(txLogs DayLogRepository) error {
		txService, err := ordered.begin(ctx, txLogs)
		if err != nil {
			return err
		}
		return write(txService)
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
	service.replaced.add(1, "a", struct{}{}, time.Now())
	ctx := WithSaveOrder(WithOwnerSession(context.Background(), 1, 1), SaveOrder{ID: "a"})
	err := runOrderedDayWrite(service, ctx, 1, time.Now(), func(*DayService) error {
		t.Fatal("a replaced save wrote")
		return nil
	})
	if !errors.Is(err, ErrDaySaveReplaced) {
		t.Fatalf("err = %v", err)
	}
}

// A transaction that ran and then fails to commit leaves nothing recorded, and
// so does an attempt the busy retry repeats.
func TestAFailedCommitRecordsNoSave(t *testing.T) {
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
	ctx := WithSaveOrder(WithOwnerSession(context.Background(), 1, 1), SaveOrder{ID: "b", Replaces: []string{"a"}})
	err := runOrderedDayWrite(service, ctx, 1, now, func(*DayService) error { return nil })
	if !errors.Is(err, failure) || attempts != 1 {
		t.Fatalf("err = %v after %d attempts", err, attempts)
	}
	if _, found := service.replaced.find(1, "a", now); found {
		t.Fatal("a save that never committed replaces nothing")
	}
	if _, found := service.landed.find(1, "b", now); found {
		t.Fatal("a save that never committed left nothing")
	}
}

// The replaced save waits outside the transaction: between the failed commit,
// which frees the database lock, and the runner's return, nothing of the
// failed write is there for it to judge.
func TestASaveWaitingForAFailedReplacementIsSaved(t *testing.T) {
	service, database := newDayServiceIntegration(t)
	saveWaitingForAFailedReplacementIsSaved(t, service, database)
}

func TestASaveWaitingForAFailedReplacementIsSavedPostgres(t *testing.T) {
	service, database := newDayServicePostgresIntegration(t)
	saveWaitingForAFailedReplacementIsSaved(t, service, database)
}

func saveWaitingForAFailedReplacementIsSaved(t *testing.T, service *DayService, database *gorm.DB) {
	user := createDayServiceTestUser(t, database, "failed-commit@example.com")
	for _, statement := range []string{
		"CREATE TABLE commit_parent (id INTEGER PRIMARY KEY)",
		"CREATE TABLE commit_child (parent_id INTEGER REFERENCES commit_parent(id) DEFERRABLE INITIALLY DEFERRED)",
	} {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	// The first day row written carries a row whose constraint fails at commit.
	var written atomic.Bool
	if err := database.Callback().Create().After("gorm:create").Register("test:fail-commit", func(tx *gorm.DB) {
		if tx.Statement.Table == "daily_logs" && written.CompareAndSwap(false, true) {
			if err := tx.Session(&gorm.Session{NewDB: true}).Exec("INSERT INTO commit_child VALUES (1)").Error; err != nil {
				t.Errorf("the constraint fails before the commit: %v", err)
			}
		}
	}); err != nil {
		t.Fatalf("register the failing row: %v", err)
	}

	logs := db.NewRepositories(database).DailyLogs
	started, failed, answered := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	service.runInTx = func(ctx context.Context, fn func(DayLogRepository) error) error {
		replacing := first.CompareAndSwap(false, true)
		if replacing {
			close(started)
		}
		err := logs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error { return fn(tx) })
		if replacing {
			close(failed)
			// The lock is free and the outcome not yet recorded.
			select {
			case <-answered:
				t.Error("the waiting save was judged before the failed one settled")
			case <-time.After(300 * time.Millisecond):
			}
		}
		return err
	}
	now := time.Now().UTC()
	save := func(note string, order SaveOrder) error {
		ctx := WithSaveOrder(WithOwnerSession(context.Background(), user.ID, user.AuthSessionVersion), order)
		_, err := service.PatchDayEntryWithAutoFillAt(ctx, user.ID, now, DayEntryInput{Notes: note}, DayEntryFields{Notes: true}, DayEntryBase{Fields: DayEntryFields{Notes: true}}, now, time.UTC)
		return err
	}
	replacing := make(chan error, 1)
	go func() { replacing <- save("C", SaveOrder{ID: "closing", Replaces: []string{"open"}}) }()
	<-started
	err := save("B", SaveOrder{ID: "open"})
	close(answered)
	<-failed
	if closing := <-replacing; closing == nil || !strings.Contains(strings.ToLower(closing.Error()), "foreign key") {
		t.Fatalf("the replacing save did not fail at its commit: %v", closing)
	}
	if err != nil {
		t.Fatalf("the replaced save was refused although nothing replaced it: %v", err)
	}
	if entry, err := service.FetchLogByDate(context.Background(), user.ID, now, time.UTC); err != nil || entry.Notes != "B" {
		t.Fatalf("stored note %q (%v), want B", entry.Notes, err)
	}
}

// A write that cannot read back what it left fails, and nothing is remembered
// of it: a later save is then judged by the plain check.
func TestASaveThatCannotNoteWhatItLeftFails(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	user := createDayServiceTestUser(t, database, "note-left-fault@example.com")
	repositories := db.NewRepositories(database)
	now := time.Now().UTC()
	day := CalendarDay(now.AddDate(0, 0, -30), time.UTC)
	ctx := WithSaveOrder(context.Background(), SaveOrder{ID: "a"})
	payload := DayEntryInput{Flow: "none", Mood: 3, SymptomIDs: []uint{}}
	current := func() string {
		t.Helper()
		shown, err := NewDayService(repositories.DailyLogs, repositories.Users).dayShownNow(context.Background(), user.ID, day, now, time.UTC)
		if err != nil {
			t.Fatalf("fingerprint: %v", err)
		}
		return shown.String()
	}
	for name, write := range map[string]func(*DayService) error{
		"partial": func(service *DayService) error {
			_, err := service.PatchDayEntryWithAutoFillAt(ctx, user.ID, day, payload, DayEntryFields{Mood: true}, DayEntryBase{Shown: &PageDayShown{Sent: current()}}, now, time.UTC)
			return err
		},
		"full": func(service *DayService) error {
			_, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, payload, &PageDayShown{Sent: current()}, now, time.UTC)
			return err
		},
		"delete": func(service *DayService) error {
			return service.DeleteShownDayEntry(ctx, user.ID, day, current(), now, time.UTC)
		},
	} {
		for _, read := range []string{"history", "day"} {
			failures := 0
			for nth := 1; nth <= 8; nth++ {
				fault := &shownReadFault{read: read, remaining: nth}
				service := NewDayService(shownFaultLogs{repositories.DailyLogs, fault}, repositories.Users)
				err := write(service)
				if _, noted := service.landed.find(user.ID, "a", now); noted != (err == nil) {
					t.Errorf("%s, %s read %d failing: noted %v, err %v", name, read, nth, noted, err)
				}
				if err != nil {
					failures++
				}
			}
			if failures < 2 {
				t.Errorf("%s: %d failures over the %s reads, want one before the write and one after it", name, failures, read)
			}
		}
	}
}
