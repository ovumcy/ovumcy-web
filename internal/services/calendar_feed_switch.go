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
}

type calendarFeedSwitchUserStore interface {
	HasArmedCalendarFeed(ctx context.Context) (bool, error)
}

// CalendarFeedSwitch decides whether this instance serves the calendar feed at
// all. The feed puts a bearer token in a URL, so it is off unless the operator
// asks for it (ASVS V14.2.1, a declared exception while on). A server that
// already had a feed link on its first start with this switch keeps the feed:
// that fact is recorded and outlives the link, so a routine rotation,
// revocation or password reset does not turn the feature off later. Only the
// operator's explicit "off" withdraws it.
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
// on because of the record alone, with no choice by the operator.
type CalendarFeedSwitchOutcome struct {
	Enabled     bool
	CarriedOver bool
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
// choice is nil when CALENDAR_FEED_ENABLED is unset. An explicit "off" also ends
// the carry-over: a variable lost later must not bring stored links back.
func (feedSwitch *CalendarFeedSwitch) Resolve(ctx context.Context, prior CalendarFeedPriorUse, choice *bool) (CalendarFeedSwitchOutcome, error) {
	switch turnedOff := choice != nil && !*choice; {
	case turnedOff && prior.InUse:
		if err := feedSwitch.appState.Set(ctx, models.AppStateKeyCalendarFeedPriorUse, calendarFeedPriorUseNo); err != nil {
			return CalendarFeedSwitchOutcome{}, err
		}
	case !prior.recorded:
		value := calendarFeedPriorUseNo
		if prior.InUse {
			value = calendarFeedPriorUseYes
		}
		if _, err := feedSwitch.appState.SetIfAbsent(ctx, models.AppStateKeyCalendarFeedPriorUse, value); err != nil {
			return CalendarFeedSwitchOutcome{}, err
		}
	}
	if choice != nil {
		return CalendarFeedSwitchOutcome{Enabled: *choice}, nil
	}
	return CalendarFeedSwitchOutcome{Enabled: prior.InUse, CarriedOver: prior.InUse}, nil
}
