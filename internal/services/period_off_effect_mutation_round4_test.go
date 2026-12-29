package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A lone period day opens a cycle while it is today or yesterday for the owner.
// In the evening in Honolulu UTC is a day ahead, and there the same day is two
// days old: read in UTC, the un-tick would move the cycle start without asking.
func TestMR4PeriodOffEffectReadsTheOwnersToday(t *testing.T) {
	honolulu, err := time.LoadLocation("Pacific/Honolulu")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	logs := []models.DailyLog{{ID: 1, Date: day, IsPeriod: true, Flow: models.FlowMedium}}
	evening := time.Date(2026, time.March, 11, 20, 0, 0, 0, honolulu)

	if effect := periodOffEffectFor(&models.User{Role: models.RoleOwner}, logs, day, evening, honolulu); !effect.MovesCycleStart {
		t.Fatalf("un-ticking yesterday's lone period day asks nothing: %+v", effect)
	}
}
