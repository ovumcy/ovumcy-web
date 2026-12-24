package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The Settings cycle form posts the last period start on every save. A page
// opened before the start moved must not put the old one back: it sends the date
// it was rendered with, and the save compares the two.

const (
	cycleSettingsPath   = "/api/v1/users/current/cycle"
	periodStartMovedKey = "period start changed elsewhere"
)

// openedCycleSettings is what the cycle form of a freshly loaded Settings page
// submits when nothing on it is touched.
func (journey cycleStartJourney) openedCycleSettings(t *testing.T) url.Values {
	t.Helper()
	page := mustParseHTMLDocument(t, journey.send(t, http.MethodGet, "/settings", "", ""))
	form := htmlFindElement(page, func(node *html.Node) bool {
		return node.Data == "form" && htmlAttr(node, "data-settings-draft-form") == "cycle"
	})
	if form == nil {
		t.Fatal("the Settings page has no cycle form")
	}
	values := url.Values{}
	for _, input := range htmlFindElements(form, func(node *html.Node) bool { return node.Data == "input" && htmlAttr(node, "name") != "" }) {
		if kind := htmlAttr(input, "type"); (kind == "checkbox" || kind == "radio") && !htmlHasAttr(input, "checked") {
			continue
		}
		values.Add(htmlAttr(input, "name"), htmlAttr(input, "value"))
	}
	return values
}

func edited(form url.Values, changes ...string) url.Values {
	form = cloneFormValues(form)
	for index := 0; index < len(changes); index += 2 {
		form.Set(changes[index], changes[index+1])
	}
	return form
}

func (journey cycleStartJourney) saveCycleSettings(t *testing.T, form url.Values) (int, string) {
	t.Helper()
	status, _, raw := journey.answer(t, http.MethodPatch, cycleSettingsPath, cycleStartFormType, form.Encode(), nil)
	return status, raw
}

// assertStart compares the marked days, the stored start and the cycle length.
func (journey cycleStartJourney) assertStart(t *testing.T, marks string, stored string, cycleLength int) {
	t.Helper()
	journey.assertMarks(t, marks)
	var user models.User
	if err := journey.database.First(&user, journey.user.ID).Error; err != nil {
		t.Fatalf("load the owner: %v", err)
	}
	start := ""
	if user.LastPeriodStart != nil {
		start = user.LastPeriodStart.UTC().Format("2006-01-02")
	}
	if start != stored || user.CycleLength != cycleLength {
		t.Errorf("stored start %q and cycle length %d, want %q and %d", start, user.CycleLength, stored, cycleLength)
	}
}

func TestAnOldSettingsPageLeavesAMovedPeriodStartAlone(t *testing.T) {
	t.Parallel()
	oldSettingsPageLeavesAMovedStartAlone(t, false)
}

func TestAnOldSettingsPageLeavesAMovedPeriodStartAlonePostgres(t *testing.T) {
	oldSettingsPageLeavesAMovedStartAlone(t, true)
}

func oldSettingsPageLeavesAMovedStartAlone(t *testing.T, postgres bool) {
	owner := newCycleStartJourneys(t, postgres)
	number := 0
	open := func(t *testing.T, zone string) (cycleStartJourney, url.Values) {
		t.Helper()
		number++
		journey := owner(t, fmt.Sprintf("stale-settings-%d@example.com", number), zone)
		journey.markStart(t, "2026-03-01", false)
		stored := map[string]any{"last_period_start": time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC), "cycle_length": 28}
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).Updates(stored).Error; err != nil {
			t.Fatalf("store the start: %v", err)
		}
		return journey, journey.openedCycleSettings(t)
	}
	onTheCalendar := func(uncertain bool) func(t *testing.T, journey cycleStartJourney) {
		return func(t *testing.T, journey cycleStartJourney) {
			if status, raw := journey.confirmReplace(t, "2026-03-04", journey.openedConsent(t, "2026-03-04")); status != http.StatusOK {
				t.Fatalf("replace = %d: %s", status, raw)
			}
			if !uncertain {
				if err := journey.database.Model(&models.DailyLog{}).Where("user_id = ? AND cycle_start = ?", journey.user.ID, true).Update("is_uncertain", false).Error; err != nil {
					t.Fatalf("make the start certain: %v", err)
				}
			}
		}
	}
	inSettings := func(date string) func(t *testing.T, journey cycleStartJourney) {
		return func(t *testing.T, journey cycleStartJourney) {
			if status, raw := journey.saveCycleSettings(t, edited(journey.openedCycleSettings(t), "last_period_start", date)); status != http.StatusOK {
				t.Fatalf("move the start in Settings = %d: %s", status, raw)
			}
		}
	}

	for _, tc := range []struct {
		name   string
		move   func(t *testing.T, journey cycleStartJourney)
		marks  string
		stored string
	}{
		{"moved on the calendar, uncertain", onTheCalendar(true), "2026-03-04?", "2026-03-04"},
		{"moved on the calendar, certain", onTheCalendar(false), "2026-03-04", "2026-03-04"},
		{"moved in Settings", inSettings("2026-03-05"), "2026-03-05", "2026-03-05"},
		{"cleared in Settings", inSettings(""), "2026-03-01", ""},
	} {
		for _, zone := range []string{"UTC", "America/New_York"} {
			t.Run(tc.name+"/"+zone, func(t *testing.T) {
				journey, page := open(t, zone)
				tc.move(t, journey)

				// The date is untouched: everything else is saved.
				if status, raw := journey.saveCycleSettings(t, edited(page, "cycle_length", "31")); status != http.StatusOK {
					t.Fatalf("save the cycle length = %d: %s", status, raw)
				}
				journey.assertStart(t, tc.marks, tc.stored, 31)

				// The date is edited on the old page, or emptied: nothing is saved.
				for _, date := range []string{"2026-03-02", ""} {
					status, raw := journey.saveCycleSettings(t, edited(page, "cycle_length", "33", "last_period_start", date))
					if status != http.StatusConflict || !strings.Contains(raw, `"error":"`+periodStartMovedKey+`"`) {
						t.Errorf("old page with %q = %d: %s, want 409", date, status, raw)
					}
					journey.assertStart(t, tc.marks, tc.stored, 31)
				}
			})
		}
	}

	t.Run("a page without a start", func(t *testing.T) {
		journey, _ := open(t, "UTC")
		inSettings("")(t, journey)
		page := journey.openedCycleSettings(t)
		inSettings("2026-03-05")(t, journey)
		if status, raw := journey.saveCycleSettings(t, edited(page, "cycle_length", "31")); status != http.StatusOK {
			t.Fatalf("save the cycle length = %d: %s", status, raw)
		}
		journey.assertStart(t, "2026-03-01 2026-03-05", "2026-03-05", 31)
		if status, raw := journey.saveCycleSettings(t, edited(page, "last_period_start", "2026-03-02")); status != http.StatusConflict {
			t.Errorf("date over a start set since = %d: %s, want 409", status, raw)
		}
		journey.assertStart(t, "2026-03-01 2026-03-05", "2026-03-05", 31)
	})

	t.Run("nothing moved", func(t *testing.T) {
		journey, page := open(t, "UTC")
		if status, raw := journey.saveCycleSettings(t, edited(page, "last_period_start", "2026-03-02")); status != http.StatusOK {
			t.Fatalf("correct the start = %d: %s", status, raw)
		}
		journey.assertStart(t, "2026-03-02", "2026-03-02", 28)
		if status, raw := journey.saveCycleSettings(t, edited(journey.openedCycleSettings(t), "last_period_start", "")); status != http.StatusOK {
			t.Fatalf("clear the start = %d: %s", status, raw)
		}
		journey.assertStart(t, "2026-03-02", "", 28)
	})

	// The form shows a stored start later than today as today, so that is what
	// the comparison reads, too.
	t.Run("a stored start in the future", func(t *testing.T) {
		journey, _ := open(t, "UTC")
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).Update("last_period_start", time.Date(2026, time.March, 20, 0, 0, 0, 0, time.UTC)).Error; err != nil {
			t.Fatalf("store a future start: %v", err)
		}
		page := journey.openedCycleSettings(t)
		if status, raw := journey.saveCycleSettings(t, edited(page, "cycle_length", "31")); status != http.StatusOK {
			t.Fatalf("save the cycle length = %d: %s", status, raw)
		}
		journey.assertStart(t, "2026-03-01", "2026-03-20", 31)
		if status, raw := journey.saveCycleSettings(t, edited(page, "last_period_start", "2026-03-10")); status != http.StatusOK {
			t.Errorf("correct the future start = %d: %s", status, raw)
		}
	})

	// A caller that does not say which date it was shown gives an instruction.
	t.Run("without the shown date", func(t *testing.T) {
		journey, page := open(t, "UTC")
		inSettings("2026-03-05")(t, journey)
		page.Del("last_period_start_shown")
		if status, raw := journey.saveCycleSettings(t, page); status != http.StatusOK {
			t.Fatalf("form without the shown date = %d: %s", status, raw)
		}
		journey.assertStart(t, "2026-03-01", "2026-03-01", 28)
		journey.send(t, http.MethodPatch, cycleSettingsPath, "application/json", `{"last_period_start":"2026-03-05"}`)
		journey.assertStart(t, "2026-03-05", "2026-03-05", 28)
	})

	t.Run("JSON", func(t *testing.T) {
		journey, _ := open(t, "UTC")
		inSettings("2026-03-05")(t, journey)
		for _, tc := range []struct {
			body   map[string]any
			status int
		}{
			{map[string]any{"cycle_length": 31, "last_period_start": "2026-03-01", "last_period_start_shown": "2026-03-01"}, http.StatusOK},
			{map[string]any{"cycle_length": 33, "last_period_start": "2026-03-02", "last_period_start_shown": "2026-03-01"}, http.StatusConflict},
			{map[string]any{"cycle_length": 33, "last_period_start": "2026-03-02", "last_period_start_shown": ""}, http.StatusConflict},
			{map[string]any{"cycle_length": 33, "last_period_start": "2026-03-02", "last_period_start_shown": "March 1"}, http.StatusBadRequest},
			{map[string]any{"last_period_start_shown": "2026-03-01"}, http.StatusBadRequest},
		} {
			body, err := json.Marshal(tc.body)
			if err != nil {
				t.Fatal(err)
			}
			if status, _, raw := journey.answer(t, http.MethodPatch, cycleSettingsPath, "application/json", string(body), nil); status != tc.status {
				t.Errorf("%s = %d: %s, want %d", body, status, raw, tc.status)
			}
			journey.assertStart(t, "2026-03-05", "2026-03-05", 31)
		}
	})
}

// The refusal reaches the person at the form: in place through htmx, on the
// reloaded page without JavaScript.
func TestARefusedOldSettingsPageAsksToReload(t *testing.T) {
	t.Parallel()
	journey := newCycleStartJourneys(t, false)(t, "stale-settings-page@example.com", "UTC")
	page := journey.openedCycleSettings(t)
	if status, raw := journey.saveCycleSettings(t, edited(page, "last_period_start", "2026-03-05")); status != http.StatusOK {
		t.Fatalf("set the start = %d: %s", status, raw)
	}
	stale := edited(page, "last_period_start", "2026-03-02")
	const message = "Nothing was saved. Reload the page"

	status, _, raw := journey.answer(t, http.MethodPatch, cycleSettingsPath, cycleStartFormType, stale.Encode(), map[string]string{"HX-Request": "true", "Accept": "text/html"})
	if status >= http.StatusInternalServerError || !strings.Contains(raw, message) {
		t.Errorf("htmx answer = %d: %s", status, raw)
	}

	status, header, raw := journey.answer(t, http.MethodPost, cycleSettingsPath, cycleStartFormType, stale.Encode(), map[string]string{"Accept": "text/html"})
	if status == http.StatusSeeOther {
		if location := header.Get("Location"); location != "/settings" {
			t.Fatalf("the plain form is sent to %q", location)
		}
	} else if status != http.StatusConflict || !strings.Contains(raw, message) || !strings.Contains(raw, `href="/settings"`) {
		t.Errorf("plain form answer = %d: %s", status, raw)
	}
	journey.assertStart(t, "2026-03-05", "2026-03-05", journey.user.CycleLength)
}
