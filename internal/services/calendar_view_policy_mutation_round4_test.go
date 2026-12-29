package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Both bounds count from the owner's own day: east of UTC the next month has
// already begun while UTC is still on the last evening of the previous one.
func TestMR4TheCalendarBoundsFollowTheOwnersMonth(t *testing.T) {
	kiritimati := time.FixedZone("UTC+14", 14*60*60)
	lastEvening := time.Date(2026, time.March, 31, 20, 0, 0, 0, time.UTC)

	if got := CalendarMaximumNavigableMonth(lastEvening, kiritimati).Format("2006-01-02"); got != "2029-04-01" {
		t.Errorf("last month %s, want 2029-04-01", got)
	}
	user := &models.User{CreatedAt: lastEvening}
	if got := CalendarMinimumNavigableMonth(user, time.Time{}, kiritimati).Format("2006-01-02"); got != "2023-04-01" {
		t.Errorf("first month %s, want 2023-04-01", got)
	}
}

func TestMR4TheLastMonthIsReachableFromTheOneBeforeIt(t *testing.T) {
	last := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	if _, next := CalendarAdjacentMonthValuesWithinBounds(last.AddDate(0, -1, 0), time.Time{}, last); next != "2026-05" {
		t.Fatalf("next month %q, want 2026-05", next)
	}
}
