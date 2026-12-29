package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Whether the stored start lies on the day is part of what a form shows of it;
// a start on any other day is not.
func TestMR4ADaysFingerprintTellsWhetherTheStartIsOnIt(t *testing.T) {
	day := topUpDay(10)
	entry := models.DailyLog{ID: 1, Date: day, Flow: models.FlowNone, Mood: 3}
	content := func(start *time.Time) string {
		return DayShownFor(&models.User{Role: models.RoleOwner, LastPeriodStart: start}, []models.DailyLog{entry}, entry, day, topUpDay(20), time.UTC).Content
	}
	onDay, elsewhere := day, topUpDay(2)

	if content(&onDay) == content(nil) {
		t.Error("a start set on the day leaves its fingerprint as it was")
	}
	if content(&elsewhere) != content(nil) {
		t.Error("a start on another day changes this day's fingerprint")
	}
}

// Nothing changes for the owner between the morning and the evening of one day,
// though in Honolulu UTC passes midnight between them.
func TestMR4ADaysFingerprintHoldsThroughTheOwnersDay(t *testing.T) {
	honolulu, err := time.LoadLocation("Pacific/Honolulu")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	entry := models.DailyLog{ID: 1, Date: day, IsPeriod: true, Flow: models.FlowMedium}
	shownAt := func(hour int) DayShown {
		now := time.Date(2026, time.March, 11, hour, 0, 0, 0, honolulu)
		return DayShownFor(&models.User{Role: models.RoleOwner}, []models.DailyLog{entry}, entry, day, now, honolulu)
	}
	if morning, evening := shownAt(9), shownAt(20); morning != evening {
		t.Fatalf("the same day reads differently in the evening: %+v, then %+v", morning, evening)
	}
}
