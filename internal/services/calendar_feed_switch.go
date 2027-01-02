package services

import (
	"context"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The two values of models.AppStateKeyCalendarFeedPriorUse. Any other stored
// value reads as "not in use": the feed stays off unless the record says it.
const (
	calendarFeedPriorUseYes = "in_use"
	calendarFeedPriorUseNo  = "not_in_use"
)

type calendarFeedSwitchAppState interface {
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key string, value string) error
	SetIfAbsent(ctx context.Context, key string, value string) (bool, error)
	// SetFenced also moves the restore fence, so a backup taken before the write
	// is read as a restore.
	SetFenced(ctx context.Context, key string, value string) error
}

type calendarFeedSwitchUserStore interface {
	HasArmedCalendarFeed(ctx context.Context) (bool, error)
}

// CalendarFeedSwitch decides whether this instance serves the calendar feed at
// all. The feed puts a bearer token in a URL, so it is off unless the operator
// asks for it (ASVS V14.2.1, a declared exception while on). A server that
// already had a feed link on its first start with this switch keeps the feed:
// that fact is recorded and outlives the link, so a routine rotation,
// revocation or password reset does not turn the feature off later. The
// operator's explicit "off", a restored database and a start that cannot use the
// restore fence end it.
type CalendarFeedSwitch struct {
	appState calendarFeedSwitchAppState
	users    calendarFeedSwitchUserStore
}

func NewCalendarFeedSwitch(appState calendarFeedSwitchAppState, users calendarFeedSwitchUserStore) *CalendarFeedSwitch {
	return &CalendarFeedSwitch{appState: appState, users: users}
}

// CalendarFeedPriorUse is what the database said before this boot changed it.
type CalendarFeedPriorUse struct {
	InUse    bool
	recorded bool
}

// CalendarFeedSwitchOutcome is the resolved answer. CarriedOver says the feed is
// on because of the record alone, with no choice by the operator. The other two
// say why a recorded feed is off with no choice either: EndedByRestore, the
// record came from a restored database; EndedWithoutFence, this boot could not
// use the restore fence, so it cannot tell whether it did.
type CalendarFeedSwitchOutcome struct {
	Enabled           bool
	CarriedOver       bool
	EndedByRestore    bool
	EndedWithoutFence bool
}

// ReadPriorUse only reads. It must run before the restore fence and the key
// sentinel, both of which may clear every armed link, and it leaves the write to
// Resolve because a boot the fence refuses writes nothing.
func (feedSwitch *CalendarFeedSwitch) ReadPriorUse(ctx context.Context) (CalendarFeedPriorUse, error) {
	stored, found, err := feedSwitch.appState.Get(ctx, models.AppStateKeyCalendarFeedPriorUse)
	if err != nil {
		return CalendarFeedPriorUse{}, err
	}
	if found {
		return CalendarFeedPriorUse{InUse: stored == calendarFeedPriorUseYes, recorded: true}, nil
	}
	armed, err := feedSwitch.users.HasArmedCalendarFeed(ctx)
	if err != nil {
		return CalendarFeedPriorUse{}, err
	}
	return CalendarFeedPriorUse{InUse: armed}, nil
}

// Resolve records a first answer and applies the operator's choice over it.
// choice is nil when CALENDAR_FEED_ENABLED is unset. An explicit "off" ends the
// carry-over, so a variable lost later does not bring stored links back. Where
// fence broke continuity, the record and the links may predate an "off", so they
// carry nothing over. Nor does a boot that could not use the fence
// (CALENDAR_FEED_FENCE_OPTOUT, Unanchored or Unwritable): it cannot tell a
// restore, so only an explicit "on" turns the feed on there.
func (feedSwitch *CalendarFeedSwitch) Resolve(ctx context.Context, prior CalendarFeedPriorUse, fence CalendarFeedRestoreFenceOutcome, choice *bool) (CalendarFeedSwitchOutcome, error) {
	turnedOff := choice != nil && !*choice
	withoutFence := fence.Unanchored || fence.Unwritable
	carried := prior.InUse && !turnedOff && !fence.ContinuityBroken && !withoutFence
	if err := feedSwitch.recordPriorUse(ctx, prior, carried, withoutFence); err != nil {
		return CalendarFeedSwitchOutcome{}, err
	}
	if choice != nil {
		return CalendarFeedSwitchOutcome{Enabled: *choice}, nil
	}
	ended := prior.InUse && !carried
	return CalendarFeedSwitchOutcome{
		Enabled:           carried,
		CarriedOver:       carried,
		EndedByRestore:    ended && !withoutFence,
		EndedWithoutFence: ended && withoutFence,
	}, nil
}

// recordPriorUse stores whether the feed's prior use carries over: a use that
// ended overwrites the record, a first answer fills an empty one. The write that
// ends a use moves the restore fence, so an older backup does not bring the
// links back. Without a usable fence it is a plain one. An Unanchored boot has
// just dropped the database half of the fence, and an advance would record it
// again and make every later sign-out and password change refuse; over an
// Unwritable file an advance would move the database half alone, and the next
// boot would answer that with the full revocation.
func (feedSwitch *CalendarFeedSwitch) recordPriorUse(ctx context.Context, prior CalendarFeedPriorUse, carried bool, withoutFence bool) error {
	switch {
	case prior.InUse && !carried:
		write := feedSwitch.appState.SetFenced
		if withoutFence {
			write = feedSwitch.appState.Set
		}
		return write(ctx, models.AppStateKeyCalendarFeedPriorUse, calendarFeedPriorUseNo)
	case !prior.recorded:
		value := calendarFeedPriorUseNo
		if carried {
			value = calendarFeedPriorUseYes
		}
		_, err := feedSwitch.appState.SetIfAbsent(ctx, models.AppStateKeyCalendarFeedPriorUse, value)
		return err
	}
	return nil
}
