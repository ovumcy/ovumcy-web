package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

type feedSwitchStore struct {
	values   map[string]string
	fenced   int
	armed    bool
	getErr   error
	setErr   error
	armedErr error
}

func (store *feedSwitchStore) Get(_ context.Context, key string) (string, bool, error) {
	value, found := store.values[key]
	return value, found, store.getErr
}

func (store *feedSwitchStore) Set(_ context.Context, key string, value string) error {
	if store.setErr != nil {
		return store.setErr
	}
	store.values[key] = value
	return nil
}

func (store *feedSwitchStore) SetFenced(_ context.Context, key string, value string) error {
	if store.setErr != nil {
		return store.setErr
	}
	store.values[key] = value
	store.fenced++
	return nil
}

func (store *feedSwitchStore) SetIfAbsent(_ context.Context, key string, value string) (bool, error) {
	if store.setErr != nil {
		return false, store.setErr
	}
	if _, found := store.values[key]; found {
		return false, nil
	}
	store.values[key] = value
	return true, nil
}

func (store *feedSwitchStore) HasArmedCalendarFeed(context.Context) (bool, error) {
	return store.armed, store.armedErr
}

// ASVS V14.2.1: with no operator choice the feed is on only where the record, or
// on the first start a stored link, says the server already used it, and only
// while the restore fence vouches for the database. Ending that record is a
// revocation, so it goes through the fence, unless this boot could not use it.
func TestASVS_V14_2_1_CalendarFeedSwitchDecision(t *testing.T) {
	on, off := true, false
	carried := CalendarFeedSwitchOutcome{Enabled: true, CarriedOver: true}
	endedByRestore := CalendarFeedSwitchOutcome{EndedByRestore: true}
	endedWithoutFence := CalendarFeedSwitchOutcome{EndedWithoutFence: true}
	for _, testCase := range []struct {
		name       string
		stored     string
		armed      bool
		restored   bool
		unanchored bool
		unwritable bool
		choice     *bool
		want       CalendarFeedSwitchOutcome
		wantRecord string
		wantFenced int
	}{
		{name: "new server", wantRecord: calendarFeedPriorUseNo},
		{name: "upgrade with a link", armed: true, want: carried, wantRecord: calendarFeedPriorUseYes},
		{name: "recorded use outlives the link", stored: calendarFeedPriorUseYes, want: carried, wantRecord: calendarFeedPriorUseYes},
		{name: "a link minted by choice does not become prior use", stored: calendarFeedPriorUseNo, armed: true, wantRecord: calendarFeedPriorUseNo},
		{name: "unreadable record stays off", stored: "yes", armed: true, wantRecord: "yes"},
		{name: "operator turns it on", choice: &on, want: CalendarFeedSwitchOutcome{Enabled: true}, wantRecord: calendarFeedPriorUseNo},
		{name: "operator turns it off on the first start", armed: true, choice: &off, wantRecord: calendarFeedPriorUseNo, wantFenced: 1},
		{name: "operator turns off a carried-over feed", stored: calendarFeedPriorUseYes, armed: true, choice: &off, wantRecord: calendarFeedPriorUseNo, wantFenced: 1},
		{name: "operator turns off a new server", choice: &off, wantRecord: calendarFeedPriorUseNo},
		{name: "operator confirms a carried-over feed", armed: true, choice: &on, want: CalendarFeedSwitchOutcome{Enabled: true}, wantRecord: calendarFeedPriorUseYes},
		{name: "restored record", stored: calendarFeedPriorUseYes, restored: true, want: endedByRestore, wantRecord: calendarFeedPriorUseNo, wantFenced: 1},
		{name: "restored links from before the switch", armed: true, restored: true, want: endedByRestore, wantRecord: calendarFeedPriorUseNo, wantFenced: 1},
		{name: "restored database of a server that never used it", restored: true, wantRecord: calendarFeedPriorUseNo},
		{name: "restore with the feed on by choice", stored: calendarFeedPriorUseYes, restored: true, choice: &on, want: CalendarFeedSwitchOutcome{Enabled: true}, wantRecord: calendarFeedPriorUseNo, wantFenced: 1},
		{name: "opt-out boot without a fence ends the feed", stored: calendarFeedPriorUseYes, unanchored: true, want: endedWithoutFence, wantRecord: calendarFeedPriorUseNo},
		{name: "links from before the switch on an opt-out boot without a fence", armed: true, unanchored: true, want: endedWithoutFence, wantRecord: calendarFeedPriorUseNo},
		{name: "turned off on an opt-out boot without a fence", stored: calendarFeedPriorUseYes, unanchored: true, choice: &off, wantRecord: calendarFeedPriorUseNo},
		{name: "on by choice on an opt-out boot without a fence", stored: calendarFeedPriorUseYes, unanchored: true, choice: &on, want: CalendarFeedSwitchOutcome{Enabled: true}, wantRecord: calendarFeedPriorUseNo},
		{name: "new server without a fence", unanchored: true, wantRecord: calendarFeedPriorUseNo},
		{name: "opt-out boot over an unwritable fence ends the feed", stored: calendarFeedPriorUseYes, unwritable: true, want: endedWithoutFence, wantRecord: calendarFeedPriorUseNo},
		{name: "links from before the switch over an unwritable fence", armed: true, unwritable: true, want: endedWithoutFence, wantRecord: calendarFeedPriorUseNo},
		{name: "turned off over an unwritable fence", stored: calendarFeedPriorUseYes, unwritable: true, choice: &off, wantRecord: calendarFeedPriorUseNo},
		{name: "on by choice over an unwritable fence", stored: calendarFeedPriorUseYes, unwritable: true, choice: &on, want: CalendarFeedSwitchOutcome{Enabled: true}, wantRecord: calendarFeedPriorUseNo},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			store := &feedSwitchStore{values: map[string]string{}, armed: testCase.armed}
			if testCase.stored != "" {
				store.values[models.AppStateKeyCalendarFeedPriorUse] = testCase.stored
			}
			feedSwitch := NewCalendarFeedSwitch(store, store)
			before := len(store.values)
			prior, err := feedSwitch.ReadPriorUse(context.Background())
			if err != nil {
				t.Fatalf("ReadPriorUse: %v", err)
			}
			if len(store.values) != before {
				t.Fatal("ReadPriorUse wrote: a boot the restore fence refuses must write nothing")
			}
			fence := CalendarFeedRestoreFenceOutcome{ContinuityBroken: testCase.restored, Unanchored: testCase.unanchored, Unwritable: testCase.unwritable}
			got, err := feedSwitch.Resolve(context.Background(), prior, fence, testCase.choice)
			if err != nil || got != testCase.want {
				t.Fatalf("Resolve = %+v, %v; want %+v", got, err, testCase.want)
			}
			if record := store.values[models.AppStateKeyCalendarFeedPriorUse]; record != testCase.wantRecord {
				t.Fatalf("record = %q, want %q", record, testCase.wantRecord)
			}
			if store.fenced != testCase.wantFenced {
				t.Fatalf("fenced writes = %d, want %d", store.fenced, testCase.wantFenced)
			}
		})
	}
}

func TestCalendarFeedSwitchReportsStoreFailures(t *testing.T) {
	fault := errors.New("database is down")
	for name, store := range map[string]*feedSwitchStore{
		"record read": {values: map[string]string{}, getErr: fault},
		"link lookup": {values: map[string]string{}, armedErr: fault},
	} {
		if _, err := NewCalendarFeedSwitch(store, store).ReadPriorUse(context.Background()); !errors.Is(err, fault) {
			t.Errorf("%s: error = %v, want the store's", name, err)
		}
	}
	off := false
	for name, choice := range map[string]*bool{"first record": nil, "ended record": &off} {
		store := &feedSwitchStore{values: map[string]string{}, armed: true, setErr: fault}
		outcome, err := NewCalendarFeedSwitch(store, store).Resolve(context.Background(), CalendarFeedPriorUse{InUse: true}, CalendarFeedRestoreFenceOutcome{}, choice)
		if !errors.Is(err, fault) || outcome.Enabled {
			t.Errorf("%s: Resolve = %+v, %v; want the store's error and a feed that is off", name, outcome, err)
		}
	}
}
