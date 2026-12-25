package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Pacific/Apia skipped 2011-12-30. The stored start keeps its own calendar
// date there, so a page opened over the 29th is outdated once the 30th is
// stored, and a page opened over the 30th is up to date.

func aStartOnADayTheZoneSkippedRefusesAnOutdatedPage(t *testing.T, postgres bool) {
	journey := newCycleStartJourneys(t, postgres)(t, "skipped-day@example.com", "Pacific/Apia")
	store := func(day int) {
		t.Helper()
		start := time.Date(2011, time.December, day, 0, 0, 0, 0, time.UTC)
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).Update("last_period_start", start).Error; err != nil {
			t.Fatalf("store the start: %v", err)
		}
	}

	store(29)
	outdated := journey.openedCycleSettings(t)
	store(30)
	status, raw := journey.saveCycleSettings(t, edited(outdated, "last_period_start", "2026-03-14"))
	if status != http.StatusConflict || !strings.Contains(raw, periodStartMovedKey) {
		t.Errorf("page opened over the 29th = %d %s, want 409 %q", status, raw, periodStartMovedKey)
	}
	journey.assertStart(t, "", "2011-12-30", 28)

	fresh := journey.openedCycleSettings(t)
	if stored := fresh.Get("last_period_start_stored"); stored != "2011-12-30" {
		t.Errorf("the page names the stored start %q, want 2011-12-30", stored)
	}
	if status, raw := journey.saveCycleSettings(t, edited(fresh, "last_period_start", "2026-03-14")); status != http.StatusOK {
		t.Errorf("up-to-date page = %d %s, want 200", status, raw)
	}
	journey.assertStart(t, "2026-03-14", "2026-03-14", 28)
}

func TestAStartOnADayTheZoneSkippedRefusesAnOutdatedPage(t *testing.T) {
	aStartOnADayTheZoneSkippedRefusesAnOutdatedPage(t, false)
}

func TestAStartOnADayTheZoneSkippedRefusesAnOutdatedPagePostgres(t *testing.T) {
	aStartOnADayTheZoneSkippedRefusesAnOutdatedPage(t, true)
}
