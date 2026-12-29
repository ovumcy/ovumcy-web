package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A flow stated for a day that is not a period day cannot be stored. A page is
// told so, whichever way it says what it was shown; a caller that says neither
// is served as sent.
func TestMR4APageIsToldThatItsValueWasNotStored(t *testing.T) {
	flow := DayEntryFields{Flow: true}
	for name, tc := range map[string]struct {
		base  func(page orderedPageFixture) DayEntryBase
		wants error
	}{
		"by its base": {func(orderedPageFixture) DayEntryBase {
			return DayEntryBase{Values: DayEntryInput{Flow: models.FlowNone}, Fields: flow}
		}, ErrDayEntryConflict},
		"by what it was shown": {func(page orderedPageFixture) DayEntryBase {
			return DayEntryBase{Shown: &PageDayShown{Sent: page.shown(t).String()}}
		}, ErrDayEntryConflict},
		"no page": {func(orderedPageFixture) DayEntryBase { return DayEntryBase{} }, nil},
	} {
		page := newOrderedPageFixture(&models.DailyLog{Flow: models.FlowNone, Mood: 3})
		if err := page.save(context.Background(), DayEntryInput{Flow: models.FlowHeavy}, flow, tc.base(page)); !errors.Is(err, tc.wants) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.wants)
		}
	}
}

// Clearing a reading removes its measurement details with it, so it is refused
// when they are not the ones the page showed. A write that keeps the reading
// removes nothing and is not held to them.
func TestMR4ClearingAReadingIsHeldToTheDetailsThePageShowed(t *testing.T) {
	reading, shownTime, storedTime := 36.5, 7*60, 8*60
	outdated := func() (orderedPageFixture, DayEntryBase) {
		page := newOrderedPageFixture(&models.DailyLog{Flow: models.FlowNone, BBT: &reading, BBTTimeMinutes: &shownTime})
		base := DayEntryBase{Shown: &PageDayShown{Sent: page.shown(t).String()}}
		page.change(func(row *models.DailyLog) { row.BBTTimeMinutes = &storedTime })
		return page, base
	}

	page, base := outdated()
	err := page.save(context.Background(), DayEntryInput{}, DayEntryFields{BBT: true}, base)
	if row := page.logs.entries[topUpKey(10)]; !errors.Is(err, ErrDayEntryConflict) || row.BBT == nil || row.BBTTimeMinutes == nil {
		t.Fatalf("cleared over a time the page never showed: %v, reading %v", err, row.BBT)
	}
	page, base = outdated()
	if err := page.save(context.Background(), DayEntryInput{Mood: 4}, DayEntryFields{Mood: true}, base); err != nil {
		t.Fatalf("a mood beside the kept reading: %v", err)
	}
	base = DayEntryBase{Shown: &PageDayShown{Sent: page.shown(t).String()}}
	if err := page.save(context.Background(), DayEntryInput{}, DayEntryFields{BBT: true}, base); err != nil || page.logs.entries[topUpKey(10)].BBT != nil {
		t.Fatalf("cleared from an up-to-date page: %v", err)
	}
}

// The text of a cleared note must not wait in the database's journal.
func TestMR4ClearingANoteCutsTheJournal(t *testing.T) {
	for name, tc := range map[string]struct {
		stored, written string
		cuts            int
	}{
		"cleared":          {"private", "", 1},
		"cleared to blank": {"private", "  ", 1},
		"rewritten":        {"private", "other", 0},
		"none before":      {"", "", 0},
		"first note":       {"", "private", 0},
	} {
		page := newOrderedPageFixture(&models.DailyLog{Flow: models.FlowNone, Mood: 3, Notes: tc.stored})
		journal := &countingErasureJournal{}
		page.service.BindErasureJournal(journal)
		if err := page.save(context.Background(), DayEntryInput{Notes: tc.written}, DayEntryFields{Notes: true}, DayEntryBase{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if journal.cuts != tc.cuts {
			t.Errorf("%s: the journal was cut %d times, want %d", name, journal.cuts, tc.cuts)
		}
	}
}
