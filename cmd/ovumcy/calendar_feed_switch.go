package main

import (
	"context"
	"os"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const calendarFeedEnabledEnv = "CALENDAR_FEED_ENABLED"

// resolveCalendarFeedChoice reads CALENDAR_FEED_ENABLED. Unset or blank is nil,
// not false: only then may the record of a feed in use before the upgrade
// decide. Strict: a typo must not leave the operator guessing which way it went.
func resolveCalendarFeedChoice() (*bool, error) {
	if strings.TrimSpace(os.Getenv(calendarFeedEnabledEnv)) == "" {
		return nil, nil
	}
	enabled, err := getEnvBoolStrict(calendarFeedEnabledEnv, false)
	if err != nil {
		return nil, err
	}
	return &enabled, nil
}

// calendarFeedSwitchBoot carries the switch across the restore fence, which may
// clear every armed link: it reads before the fence and records right after it,
// because a boot the fence refuses must write nothing.
type calendarFeedSwitchBoot struct {
	feedSwitch *services.CalendarFeedSwitch
	prior      services.CalendarFeedPriorUse
}

func readCalendarFeedSwitch(ctx context.Context, repositories *db.Repositories) (calendarFeedSwitchBoot, error) {
	feedSwitch := services.NewCalendarFeedSwitch(repositories.AppState, repositories.Users)
	prior, err := feedSwitch.ReadPriorUse(ctx)
	return calendarFeedSwitchBoot{feedSwitch: feedSwitch, prior: prior}, err
}

// settle takes the fence's outcome: a boot that broke continuity, or could not
// use the fence, carries no feed over, whatever the database it was handed says.
func (boot calendarFeedSwitchBoot) settle(ctx context.Context, fence services.CalendarFeedRestoreFenceOutcome, choice *bool) (services.CalendarFeedSwitchOutcome, error) {
	return boot.feedSwitch.Resolve(ctx, boot.prior, fence, choice)
}

// calendarFeedSwitchStartupMessage is the warning an enabled feed prints on
// every start. A feed that is off says nothing, except on the one start that
// ended a carried-over feed without the operator asking.
func calendarFeedSwitchStartupMessage(outcome services.CalendarFeedSwitchOutcome) string {
	const risk = "Each subscribe link carries its secret in the URL, so calendar apps, their servers and proxy logs hold it, and anyone with the link reads that owner's estimated days."
	switch {
	case outcome.CarriedOver:
		return "WARNING: the calendar feed is on because this server already had a feed link when it was upgraded. " + risk + " Set CALENDAR_FEED_ENABLED=true to keep it by choice, or false to turn it off."
	case outcome.Enabled:
		return "WARNING: CALENDAR_FEED_ENABLED=true — the calendar feed is on. " + risk + " Set it to false to turn the feed off."
	case outcome.EndedByRestore:
		return "the calendar feed is now off: this server had it on only because it used the feed before the upgrade, and the restore fence did not recognise this database. Set CALENDAR_FEED_ENABLED=true to turn the feed on."
	case outcome.EndedWithoutFence:
		return "the calendar feed is now off: this server had it on only because it used the feed before the upgrade, and without a usable restore fence this start cannot tell whether the feed was turned off since. Set CALENDAR_FEED_ENABLED=true to turn the feed on."
	default:
		return ""
	}
}
