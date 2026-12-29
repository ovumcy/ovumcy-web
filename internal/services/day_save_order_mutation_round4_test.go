package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// orderedPageFixture is one page's writes of 10 February over the stub storage.
type orderedPageFixture struct {
	service *DayService
	logs    *dayLogRepositoryStub
	now     time.Time
}

func newOrderedPageFixture(row *models.DailyLog) orderedPageFixture {
	service, logs, _ := newTopUpService(false, 5)
	if row != nil {
		seedTopUpRow(logs, 10, *row)
	}
	return orderedPageFixture{service: service, logs: logs, now: time.Date(2026, time.February, 20, 12, 0, 0, 0, time.UTC)}
}

func (page orderedPageFixture) context(form int, number int, openFrom int) context.Context {
	return WithSaveOrder(context.Background(), SaveOrder{Page: "p", Form: form, Number: number, OpenFrom: openFrom})
}

func (page orderedPageFixture) save(ctx context.Context, patch DayEntryInput, fields DayEntryFields, base DayEntryBase) error {
	_, err := page.service.PatchDayEntryWithAutoFillAt(ctx, topUpOwnerID, topUpDay(10), patch, fields, base, page.now, time.UTC)
	return err
}

func (page orderedPageFixture) shown(t *testing.T) DayShown {
	t.Helper()
	shown, err := page.service.dayShownNow(context.Background(), topUpOwnerID, topUpDay(10), page.now, time.UTC)
	if err != nil {
		t.Fatalf("fingerprint: %v", err)
	}
	return shown
}

func (page orderedPageFixture) change(change func(*models.DailyLog)) {
	row := page.logs.entries[topUpKey(10)]
	change(&row)
	page.logs.entries[topUpKey(10)] = row
}

// With nothing older in the record, an owner over the bound still loses the
// form not written for longest, not the one after it.
func TestMR4AnOwnerOverTheBoundLosesTheOldestForm(t *testing.T) {
	now := time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
	var saves savedForms
	for index := range savedFormsPerOwner + 1 {
		saves.add(savedFormKey{userID: 1, page: fmt.Sprintf("page-%d", index), day: "day", form: 1}, 1, nil, now)
	}
	held := func(page string) bool {
		return len(saves.replacing(1, "day", SaveOrder{Page: page, Form: 1}, now)) == 1
	}
	if held("page-0") || !held("page-1") {
		t.Fatalf("the oldest form held: %t, the second oldest: %t", held("page-0"), held("page-1"))
	}
}

// The page saves again before it heard the answer to its first save: what it
// finds stored is its own, so nothing is refused. A value another writer left
// meanwhile is not its own.
func TestMR4APagesNextSaveKnowsItsOwnUnansweredOne(t *testing.T) {
	page := newOrderedPageFixture(&models.DailyLog{Flow: models.FlowNone, Notes: "old"})
	write := func(number int, note string) error {
		return page.save(page.context(1, number, 1), DayEntryInput{Notes: note}, DayEntryFields{Notes: true},
			DayEntryBase{Values: DayEntryInput{Notes: "old"}, Fields: DayEntryFields{Notes: true}})
	}
	if err := write(1, "first"); err != nil {
		t.Fatalf("the first save: %v", err)
	}
	if err := write(2, "second"); err != nil || page.logs.entries[topUpKey(10)].Notes != "second" {
		t.Fatalf("the page's own unanswered save refused the next one: %v, stored %q", err, page.logs.entries[topUpKey(10)].Notes)
	}

	page.change(func(row *models.DailyLog) { row.Notes = "from another device" })
	if err := write(3, "third"); !errors.Is(err, ErrDayEntryConflict) || page.logs.entries[topUpKey(10)].Notes != "from another device" {
		t.Fatalf("another writer's note: %v, stored %q", err, page.logs.entries[topUpKey(10)].Notes)
	}
}

// A save changes more than it names: un-ticking the period drops the flow. The
// page's next save has to know that change for its own as well.
func TestMR4APagesNextSaveKnowsWhatItsUntickDropped(t *testing.T) {
	page := newOrderedPageFixture(&models.DailyLog{IsPeriod: true, Flow: models.FlowHeavy})
	if err := page.save(page.context(1, 1, 1), DayEntryInput{}, DayEntryFields{IsPeriod: true},
		DayEntryBase{Values: DayEntryInput{IsPeriod: true}, Fields: DayEntryFields{IsPeriod: true}}); err != nil {
		t.Fatalf("the un-tick: %v", err)
	}
	if flow := page.logs.entries[topUpKey(10)].Flow; flow != models.FlowNone {
		t.Fatalf("the un-tick left flow %q", flow)
	}
	both := DayEntryFields{IsPeriod: true, Flow: true}
	err := page.save(page.context(1, 2, 1), DayEntryInput{IsPeriod: true, Flow: models.FlowLight}, both,
		DayEntryBase{Values: DayEntryInput{IsPeriod: true, Flow: models.FlowHeavy}, Fields: both})
	if row := page.logs.entries[topUpKey(10)]; err != nil || !row.IsPeriod || row.Flow != models.FlowLight {
		t.Fatalf("ticked again with another flow: %v, stored period=%t flow=%q", err, row.IsPeriod, row.Flow)
	}
}

// A page whose picture of the rest of the day is outdated still knows the
// measurement details, and so it knows the details its own save left.
func TestMR4APagesNextSaveKnowsTheDetailsItsLastOneLeft(t *testing.T) {
	reading, before, after := 36.5, 7*60, 8*60
	page := newOrderedPageFixture(&models.DailyLog{Flow: models.FlowNone, BBT: &reading, BBTTimeMinutes: &before})
	shown := DayShown{Content: "outdated", Details: page.shown(t).Details}.String()

	if err := page.save(page.context(1, 1, 1), DayEntryInput{BBTTimeMinutes: &after}, DayEntryFields{BBTTime: true},
		DayEntryBase{Shown: &PageDayShown{Sent: shown}}); err != nil {
		t.Fatalf("the new time: %v", err)
	}
	if err := page.save(page.context(1, 2, 1), DayEntryInput{}, DayEntryFields{BBT: true},
		DayEntryBase{Shown: &PageDayShown{Sent: shown}}); err != nil || page.logs.entries[topUpKey(10)].BBT != nil {
		t.Fatalf("clearing the reading refused over the page's own change: %v", err)
	}
}

// A delete replaces every earlier write of its page: a save sent before it and
// late on the way must not bring the day back. Two forms do not replace each
// other.
func TestMR4ASaveThatArrivesAfterItsPagesDeleteStaysOut(t *testing.T) {
	page := newOrderedPageFixture(&models.DailyLog{Flow: models.FlowNone, Mood: 3})
	mood := func(form int, number int) error {
		return page.save(page.context(form, number, number), DayEntryInput{Mood: 4}, DayEntryFields{Mood: true}, DayEntryBase{})
	}
	if err := mood(2, 2); err != nil {
		t.Fatalf("the second form's save: %v", err)
	}
	if err := mood(1, 1); err != nil {
		t.Fatalf("a save of one form replaced by another form's: %v", err)
	}

	sent := page.shown(t).String()
	remove := func() error {
		return page.service.DeleteShownDayEntry(page.context(deleteForm, 4, 4), topUpOwnerID, topUpDay(10), sent, page.now, time.UTC)
	}
	if err := remove(); err != nil {
		t.Fatalf("the delete: %v", err)
	}
	if err := mood(1, 3); !errors.Is(err, ErrDaySaveReplaced) {
		t.Fatalf("a save sent before the delete: %v", err)
	}
	if err := remove(); err != nil {
		t.Fatalf("the same delete sent again: %v", err)
	}
	requireTopUpNoRow(t, page.logs, 10)
}
