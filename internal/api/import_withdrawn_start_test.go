package api

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A file saved before the owner took a start back must not bring it back: the
// day itself stays as the account has it, so its start would mark a period on a
// day the forms show without one.
func TestARestoreLeavesAWithdrawnStartOut(t *testing.T) {
	restoreOverAWithdrawnStart(t, false)
}

func TestARestoreLeavesAWithdrawnStartOutPostgres(t *testing.T) {
	restoreOverAWithdrawnStart(t, true)
}

func restoreOverAWithdrawnStart(t *testing.T, postgres bool) {
	newJourney := newCycleStartJourneys(t, postgres)
	const day = "/api/v1/days/2026-03-03"

	storedStart := func(journey cycleStartJourney) *time.Time {
		t.Helper()
		var user models.User
		if err := journey.database.First(&user, journey.user.ID).Error; err != nil {
			t.Fatalf("read the account: %v", err)
		}
		return user.LastPeriodStart
	}
	prepare := func(email string) (cycleStartJourney, string) {
		t.Helper()
		journey := newJourney(t, email, "UTC")
		journey.send(t, "PUT", day, "application/json", `{"is_period":true,"flow":"medium"}`)
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).
			Update("last_period_start", time.Date(2026, time.March, 3, 0, 0, 0, 0, time.UTC)).Error; err != nil {
			t.Fatalf("store the start: %v", err)
		}
		return journey, journey.export(t)
	}

	withdrawn, file := prepare("withdrawn-start@example.com")
	withdrawn.send(t, "PUT", day, "application/json", `{"is_period":false,"flow":"none","notes":"was not a period"}`)
	if start := storedStart(withdrawn); start != nil {
		t.Fatalf("un-ticking the day left the start %v", start)
	}
	withdrawn.restore(t, file, `{"ok":true,"added":0,"adjusted":0,"rejected":0,"skipped":1}`)
	if start := storedStart(withdrawn); start != nil {
		t.Errorf("the restore brought back the withdrawn start %v", start)
	}

	// The same file still fills the start where the account's day is a period
	// day, or where it has no such day.
	kept, file := prepare("kept-start@example.com")
	if err := kept.database.Model(&models.User{}).Where("id = ?", kept.user.ID).Update("last_period_start", nil).Error; err != nil {
		t.Fatalf("unset the start: %v", err)
	}
	kept.restore(t, file, `{"ok":true,"added":0,"adjusted":0,"rejected":0,"skipped":1}`)
	if start := storedStart(kept); start == nil {
		t.Error("the restore left the start of a stored period day out")
	}
	empty := newJourney(t, "empty-start@example.com", "UTC")
	empty.restore(t, file, `{"ok":true,"added":1,"adjusted":0,"rejected":0,"skipped":0}`)
	if start := storedStart(empty); start == nil {
		t.Error("the restore into an empty account left the start out")
	}
}
