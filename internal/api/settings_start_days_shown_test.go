package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A correction of the period start in Settings takes the old start's bare day
// with it. A page opened before that day was there has not shown it, so its
// correction is refused; one that has shown it corrects as documented.

func startDaysPage(t *testing.T, postgres bool) (cycleStartJourney, string) {
	t.Helper()
	const start = "2026-03-03"
	makeOwner := newCycleStartJourneys(t, postgres)
	storeStart := func(journey cycleStartJourney) {
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).
			Update("last_period_start", time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)).Error; err != nil {
			t.Fatalf("store the start: %v", err)
		}
	}
	source := makeOwner(t, "start-days-source@example.com", "UTC")
	source.markStart(t, start, false)
	storeStart(source)
	owner := makeOwner(t, "start-days@example.com", "UTC")
	storeStart(owner)
	return owner, source.export(t)
}

func (journey cycleStartJourney) countDays(t *testing.T) int64 {
	t.Helper()
	var count int64
	if err := journey.database.Model(&models.DailyLog{}).Where("user_id = ?", journey.user.ID).Count(&count).Error; err != nil {
		t.Fatalf("count days: %v", err)
	}
	return count
}

func anOldSettingsPageKeepsADayRestoredAtTheOldStart(t *testing.T, postgres bool) {
	owner, file := startDaysPage(t, postgres)
	page := owner.openedCycleSettings(t)
	owner.restore(t, file, `{"ok":true,"added":1,"adjusted":0,"rejected":0,"skipped":0}`)

	status, answer := owner.saveCycleSettings(t, edited(page, "last_period_start", "2026-03-05", "cycle_length", "31"))
	if status != http.StatusConflict || !strings.Contains(answer, "period start days changed elsewhere") {
		t.Fatalf("the old page's correction answered %d %s", status, answer)
	}
	owner.assertMarks(t, "2026-03-03")

	// An edit of anything else on the old page does not touch the day.
	if status, answer := owner.saveCycleSettings(t, edited(page, "cycle_length", "31")); status != http.StatusOK {
		t.Fatalf("an edit beside the start answered %d %s", status, answer)
	}
	// A page that has shown the day corrects the start and takes the bare day along.
	if status, answer := owner.saveCycleSettings(t, edited(owner.openedCycleSettings(t), "last_period_start", "2026-03-05")); status != http.StatusOK {
		t.Fatalf("a correction from a current page answered %d %s", status, answer)
	}
	if got := owner.countDays(t); got != 1 {
		t.Fatalf("%d days stored after the correction, want the new start alone", got)
	}
}

func TestAnOldSettingsPageKeepsADayRestoredAtTheOldStart(t *testing.T) {
	anOldSettingsPageKeepsADayRestoredAtTheOldStart(t, false)
}

func TestAnOldSettingsPageKeepsADayRestoredAtTheOldStartPostgres(t *testing.T) {
	anOldSettingsPageKeepsADayRestoredAtTheOldStart(t, true)
}

// The card is not rendered again after a save, so the answer carries what the
// next correction from it is judged by.
func TestASettingsPageCorrectsTheStartTwice(t *testing.T) {
	owner, _ := startDaysPage(t, false)
	page := owner.openedCycleSettings(t)
	for _, step := range [][2]string{{"2026-03-03", "2026-03-05"}, {"2026-03-05", "2026-03-06"}} {
		form := edited(page, "last_period_start_shown", step[0], "last_period_start_stored", step[0], "last_period_start", step[1])
		status, header, answer := owner.answer(t, http.MethodPatch, cycleSettingsPath, cycleStartFormType, form.Encode(), map[string]string{"HX-Request": "true"})
		next := header.Get(startDaysShownHeader)
		if status != http.StatusOK || next == "" {
			t.Fatalf("correction to %s answered %d, next %q: %s", step[1], status, next, answer)
		}
		page.Set("shown_start_days", next)
	}
	if got := owner.countDays(t); got != 1 {
		t.Fatalf("%d days stored after two corrections, want 1", got)
	}
}

// A script may send the condition as well, in JSON.
func TestAStaleStartDaysFingerprintIsRefusedInJSON(t *testing.T) {
	owner, _ := startDaysPage(t, false)
	shown := owner.openedCycleSettings(t).Get("shown_start_days")
	owner.markStart(t, "2026-03-03", false)
	body := `{"last_period_start":"2026-03-05","last_period_start_shown":"2026-03-03","shown_start_days":"` + shown + `"}`
	status, _, answer := owner.answer(t, http.MethodPatch, cycleSettingsPath, "application/json", body, nil)
	if status != http.StatusConflict || !strings.Contains(answer, "period start days changed elsewhere") {
		t.Fatalf("answered %d %s", status, answer)
	}
	owner.assertMarks(t, "2026-03-03")
}
