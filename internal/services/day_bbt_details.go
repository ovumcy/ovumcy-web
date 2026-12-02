package services

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The temperature's measurement details (migration 050): the local time of day
// the reading was taken, the measurement site and a marker for the first
// reading on a new thermometer. They are recorded behind the owner's
// track_bbt_details setting, describe a reading, and are owner-only like the
// reading itself: owner pages and the owner's own export, never the .ics feed
// or a webhook. No estimate reads them.

var (
	ErrInvalidDayBBTTime = errors.New("invalid day bbt time")
	ErrInvalidDayBBTSite = errors.New("invalid day bbt site")
)

const minutesPerDay = 24 * 60

// IsValidDayBBTTimeMinutes reports whether a stored measurement time is a
// minute of the day. nil means "not recorded" and is always valid.
func IsValidDayBBTTimeMinutes(minutes *int) bool {
	return minutes == nil || (*minutes >= 0 && *minutes < minutesPerDay)
}

// ParseDayBBTTime reads the wire spelling "HH:MM" (00:00 to 23:59) into a
// minute of the day. An empty value is "not recorded"; any other spelling is
// refused rather than guessed at.
func ParseDayBBTTime(raw string) (*int, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, nil
	}
	if len(value) != 5 || value[2] != ':' {
		return nil, ErrInvalidDayBBTTime
	}
	hours, hoursOK := twoDigits(value[0:2])
	minutes, minutesOK := twoDigits(value[3:5])
	if !hoursOK || !minutesOK || hours > 23 || minutes > 59 {
		return nil, ErrInvalidDayBBTTime
	}
	total := hours*60 + minutes
	return &total, nil
}

func twoDigits(value string) (int, bool) {
	if value[0] < '0' || value[0] > '9' || value[1] < '0' || value[1] > '9' {
		return 0, false
	}
	return int(value[0]-'0')*10 + int(value[1]-'0'), true
}

// FormatDayBBTTime is the wire and form spelling of a stored measurement time:
// "HH:MM", or "" when none is recorded or the stored value is not a minute of
// the day.
func FormatDayBBTTime(minutes *int) string {
	if minutes == nil || !IsValidDayBBTTimeMinutes(minutes) {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", *minutes/60, *minutes%60)
}

// NormalizeDayBBTSite maps a site onto its stored spelling; anything that is
// not a known site is "not recorded".
func NormalizeDayBBTSite(value string) string {
	switch site := strings.ToLower(strings.TrimSpace(value)); site {
	case models.BBTSiteOral, models.BBTSiteVaginal, models.BBTSiteRectal, models.BBTSiteAxillary:
		return site
	default:
		return models.BBTSiteNone
	}
}

// IsValidDayBBTSite reports whether a written site is one the day accepts:
// empty ("not recorded") or one of the four sites.
func IsValidDayBBTSite(value string) bool {
	site := strings.ToLower(strings.TrimSpace(value))
	return site == models.BBTSiteNone || NormalizeDayBBTSite(site) == site
}

// BBTSiteTranslationKey names the label of a stored site; "" for none.
func BBTSiteTranslationKey(site string) string {
	normalized := NormalizeDayBBTSite(site)
	if normalized == models.BBTSiteNone {
		return ""
	}
	return "dashboard.bbt_site." + normalized
}

// dayBBTDetails is the three details as one value, so every reader normalizes
// them by the same rule.
type dayBBTDetails struct {
	TimeMinutes    *int
	Site           string
	NewThermometer bool
}

// normalizeDayBBTDetails keeps the measurement details only beside a reading,
// as the exclusion is kept: a day without a reading stores no time, no site
// and no new-thermometer marker, so removing a reading removes its details and
// a reading entered later starts out without any.
func normalizeDayBBTDetails(bbt *float64, details dayBBTDetails) dayBBTDetails {
	if bbt == nil {
		return dayBBTDetails{}
	}
	if !IsValidDayBBTTimeMinutes(details.TimeMinutes) {
		details.TimeMinutes = nil
	}
	details.Site = NormalizeDayBBTSite(details.Site)
	return details
}

func (input DayEntryInput) bbtDetails() dayBBTDetails {
	return dayBBTDetails{TimeMinutes: input.BBTTimeMinutes, Site: input.BBTSite, NewThermometer: input.NewThermometer}
}

func (input *DayEntryInput) setBBTDetails(details dayBBTDetails) {
	input.BBTTimeMinutes = details.TimeMinutes
	input.BBTSite = details.Site
	input.NewThermometer = details.NewThermometer
}

func storedDayBBTDetails(entry models.DailyLog) dayBBTDetails {
	return dayBBTDetails{TimeMinutes: entry.BBTTimeMinutes, Site: entry.BBTSite, NewThermometer: entry.NewThermometer}
}

func sameDayBBTTime(a *int, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
