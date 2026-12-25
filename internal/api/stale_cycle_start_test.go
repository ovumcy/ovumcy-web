package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Pages left open while a cycle start changed elsewhere. The journeys' clock is
// 2026-03-15 12:00 UTC: the 15th in westZone and already the 16th in eastZone.
const (
	westZone = "Pacific/Pago_Pago"
	eastZone = "Pacific/Kiritimati"
)

func TestAStartSavedFurtherEastRefusesAnOutdatedSettingsPage(t *testing.T) {
	t.Parallel()
	startSavedFurtherEastRefusesAnOutdatedPage(t, false)
}

func TestAStartSavedFurtherEastRefusesAnOutdatedSettingsPagePostgres(t *testing.T) {
	startSavedFurtherEastRefusesAnOutdatedPage(t, true)
}

func startSavedFurtherEastRefusesAnOutdatedPage(t *testing.T, postgres bool) {
	west := newCycleStartJourneys(t, postgres)(t, "stale-east@example.com", westZone)
	east := west
	east.zone = eastZone
	save := func(t *testing.T, journey cycleStartJourney, changes ...string) {
		t.Helper()
		if status, raw := journey.saveCycleSettings(t, edited(journey.openedCycleSettings(t), changes...)); status != http.StatusOK {
			t.Fatalf("save %v from a fresh page in %s = %d: %s", changes, journey.zone, status, raw)
		}
	}

	save(t, west, "last_period_start", "2026-03-15", "cycle_length", "28")
	outdated := west.openedCycleSettings(t)
	save(t, east, "last_period_start", "2026-03-16")
	east.assertStart(t, "2026-03-16", "2026-03-16", 28)

	change := edited(outdated, "last_period_start", "2026-03-14", "cycle_length", "32")
	status, raw := west.saveCycleSettings(t, change)
	if status != http.StatusConflict || !strings.Contains(raw, periodStartMovedKey) {
		t.Errorf("outdated page = %d %s, want 409 %q", status, raw, periodStartMovedKey)
	}
	status, _, raw = west.answer(t, http.MethodPatch, cycleSettingsPath, cycleStartFormType, change.Encode(), map[string]string{"HX-Request": "true", "Accept": "text/html"})
	if status < http.StatusBadRequest && !strings.Contains(raw, "status-error") {
		t.Errorf("outdated page over htmx = %d %s, want a refusal the form counts as unsaved", status, raw)
	}
	west.assertStart(t, "2026-03-16", "2026-03-16", 28)

	// The page shows the western today, and its own save leaves tomorrow's start.
	fresh := west.openedCycleSettings(t)
	if shown, stored := fresh.Get("last_period_start"), fresh.Get("last_period_start_stored"); shown != "2026-03-15" || stored != "2026-03-16" {
		t.Errorf("western page shows %q over a stored %q, want 2026-03-15 over 2026-03-16", shown, stored)
	}
	save(t, west, "cycle_length", "31")
	west.assertStart(t, "2026-03-16", "2026-03-16", 31)

	// A JSON caller may name the stored date too.
	status, _, raw = west.answer(t, http.MethodPatch, cycleSettingsPath, "application/json",
		`{"last_period_start":"2026-03-14","last_period_start_shown":"2026-03-15","last_period_start_stored":"2026-03-15"}`, nil)
	if status != http.StatusConflict {
		t.Errorf("JSON caller naming an outdated stored date = %d %s, want 409", status, raw)
	}
	west.assertStart(t, "2026-03-16", "2026-03-16", 31)

	// A stored date that is no date is refused, never read as "nothing moved".
	unreadable := edited(west.openedCycleSettings(t), "last_period_start", "2026-03-14", "last_period_start_stored", "soon")
	if status, raw := west.saveCycleSettings(t, unreadable); status < http.StatusBadRequest && !strings.Contains(raw, "status-error") {
		t.Errorf("unreadable stored date = %d %s, want a refusal", status, raw)
	}
	west.assertStart(t, "2026-03-16", "2026-03-16", 31)

	save(t, west, "last_period_start", "2026-03-14")
	west.assertStart(t, "2026-03-14", "2026-03-14", 31)
}

func TestAReplaceAnswerCountsWhetherAStartWasUncertain(t *testing.T) {
	t.Parallel()
	replaceAnswerCountsUncertainty(t, false)
}

func TestAReplaceAnswerCountsWhetherAStartWasUncertainPostgres(t *testing.T) {
	replaceAnswerCountsUncertainty(t, true)
}

func replaceAnswerCountsUncertainty(t *testing.T, postgres bool) {
	open := newCycleStartJourneys(t, postgres)
	for _, tc := range []struct {
		email, zone   string
		wasUncertain  bool
		before, after string
	}{
		{"turned-certain@example.com", westZone, true, "2026-03-01 2026-03-11?", "2026-03-01 2026-03-11"},
		{"turned-uncertain@example.com", eastZone, false, "2026-03-01 2026-03-11", "2026-03-01 2026-03-11?"},
	} {
		t.Run(tc.email, func(t *testing.T) {
			journey := open(t, tc.email, tc.zone)
			journey.markStart(t, "2026-03-01", false)
			journey.markStart(t, "2026-03-11", true)
			setUncertain := func(uncertain bool) {
				if err := journey.database.Model(&models.DailyLog{}).
					Where("user_id = ? AND date >= ? AND date < ?", journey.user.ID, time.Date(2026, time.March, 11, 0, 0, 0, 0, time.UTC), time.Date(2026, time.March, 12, 0, 0, 0, 0, time.UTC)).
					Update("is_uncertain", uncertain).Error; err != nil {
					t.Fatalf("change the start: %v", err)
				}
			}
			setUncertain(tc.wasUncertain)
			// Days between the two make them one period, so one mark replaces both.
			journey.recordPeriodDay(t, "2026-03-07")
			journey.assertMarks(t, tc.before)
			consent := journey.openedConsent(t, "2026-03-04")
			if consent.Get("replace_dates") != "2026-03-01,2026-03-11" || consent.Get("replace_shown") == "" {
				t.Fatalf("the question sends %v, want both dates and its fingerprint", consent)
			}
			setUncertain(!tc.wasUncertain)

			status, raw := journey.confirmReplace(t, "2026-03-04", consent)
			if status != http.StatusConflict || !strings.Contains(raw, "cycle start replace required") {
				t.Errorf("outdated answer = %d %s, want 409 and the question again", status, raw)
			}
			journey.assertMarks(t, tc.after)

			if status, raw := journey.confirmReplace(t, "2026-03-04", journey.openedConsent(t, "2026-03-04")); status != http.StatusOK {
				t.Errorf("answer to the current question = %d: %s", status, raw)
			}
			journey.assertMarks(t, "2026-03-04?")
		})
	}
}

func TestAFutureMarkOutdatedByAStoredStartReloadsThePage(t *testing.T) {
	t.Parallel()
	futureMarkOutdatedByAStoredStartReloads(t, false)
}

func TestAFutureMarkOutdatedByAStoredStartReloadsThePagePostgres(t *testing.T) {
	futureMarkOutdatedByAStoredStartReloads(t, true)
}

func futureMarkOutdatedByAStoredStartReloads(t *testing.T, postgres bool) {
	journey := newCycleStartJourneys(t, postgres)(t, "future-mark@example.com", "UTC")
	storeStart := func(value any) {
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).Update("last_period_start", value).Error; err != nil {
			t.Fatalf("store the start: %v", err)
		}
	}
	journey.markStart(t, "2026-03-14", false)
	journey.recordPeriodDay(t, "2026-03-15")
	storeStart(nil)
	consent := journey.openedConsent(t, "2026-03-16")
	if consent.Get("replace_dates") != "2026-03-14" {
		t.Fatalf("the future day asks %v, want to replace the 14th", consent)
	}
	storeStart(time.Date(2026, time.March, 14, 0, 0, 0, 0, time.UTC))

	status, header, raw := journey.answer(t, http.MethodPost, "/api/v1/days/2026-03-16/cycle-start?source=calendar", cycleStartFormType, consent.Encode(), map[string]string{"HX-Request": "true", "Accept": "text/html"})
	if status != http.StatusBadRequest || header.Get("HX-Refresh") != "true" || header.Get("X-Ovumcy-Notice-Key") != "cycle start mark on the day" || header.Get("X-Ovumcy-Notice") == "" {
		t.Errorf("htmx answer = %d %v %s, want 400, a reload and its reason", status, header, raw)
	}
	journey.assertStart(t, "2026-03-14", "2026-03-14", 28)
}
