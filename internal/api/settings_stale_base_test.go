package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A Settings form posts every control it has. It also posts what each one was
// rendered with (base_<name>), so a page opened before a change elsewhere writes
// only what its owner changed on it.

const (
	trackingSettingsPath      = "/api/v1/users/current/tracking"
	settingsChangedSinceShown = "settings changed elsewhere"
)

func TestAnOldCycleFormWritesOnlyWhatItsOwnerChanged(t *testing.T) {
	t.Parallel()
	oldCycleFormWritesOnlyItsChanges(t, false)
}

func TestAnOldCycleFormWritesOnlyWhatItsOwnerChangedPostgres(t *testing.T) {
	oldCycleFormWritesOnlyItsChanges(t, true)
}

func oldCycleFormWritesOnlyItsChanges(t *testing.T, postgres bool) {
	owners := newCycleStartJourneys(t, postgres)

	// open stores 28 and 5 and returns the page rendered from them.
	open := func(t *testing.T, email string) (cycleStartJourney, url.Values) {
		t.Helper()
		journey := owners(t, email, "UTC")
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).Updates(map[string]any{"cycle_length": 28, "period_length": 5}).Error; err != nil {
			t.Fatalf("store the lengths: %v", err)
		}
		return journey, journey.openedCycleSettings(t)
	}
	save := func(t *testing.T, journey cycleStartJourney, form url.Values, want int) string {
		t.Helper()
		status, raw := journey.saveCycleSettings(t, form)
		if status != want {
			t.Fatalf("save = %d, want %d: %s", status, want, raw)
		}
		return raw
	}

	t.Run("what changed elsewhere stays", func(t *testing.T) {
		journey, page := open(t, "cycle-kept@example.com")
		save(t, journey, edited(journey.openedCycleSettings(t), "period_length", "7", "usage_goal", "avoid_pregnancy",
			"age_group", "age_40_45", "irregular_cycle", "true", "unpredictable_cycle", "true", "auto_period_fill", "true"), http.StatusOK)

		save(t, journey, edited(page, "cycle_length", "31"), http.StatusOK)
		stored := journey.storedOwner(t)
		if stored.CycleLength != 31 || stored.PeriodLength != 7 || stored.UsageGoal != "avoid_pregnancy" || stored.AgeGroup != "age_40_45" ||
			!stored.IrregularCycle || !stored.UnpredictableCycle || !stored.AutoPeriodFill {
			t.Errorf("stored cycle=%d period=%d goal=%q age=%q irregular=%t unpredictable=%t fill=%t", stored.CycleLength, stored.PeriodLength,
				stored.UsageGoal, stored.AgeGroup, stored.IrregularCycle, stored.UnpredictableCycle, stored.AutoPeriodFill)
		}
	})

	t.Run("changed on both sides", func(t *testing.T) {
		journey, page := open(t, "cycle-conflict@example.com")
		save(t, journey, edited(page, "cycle_length", "31"), http.StatusOK)
		save(t, journey, edited(page, "cycle_length", "31"), http.StatusOK)
		raw := save(t, journey, edited(page, "cycle_length", "33", "usage_goal", "avoid_pregnancy"), http.StatusConflict)
		if !strings.Contains(raw, `"error":"`+settingsChangedSinceShown+`"`) {
			t.Errorf("conflict answer = %s", raw)
		}
		if stored := journey.storedOwner(t); stored.CycleLength != 31 || stored.UsageGoal == "avoid_pregnancy" {
			t.Errorf("a refused save wrote: cycle=%d goal=%q", stored.CycleLength, stored.UsageGoal)
		}
	})

	// Each page's own pair is valid; the two changes together are not.
	t.Run("lengths that do not fit together", func(t *testing.T) {
		journey, page := open(t, "cycle-pair@example.com")
		save(t, journey, edited(page, "cycle_length", "21"), http.StatusOK)
		status, raw := journey.saveCycleSettings(t, edited(page, "period_length", "14"))
		if status < http.StatusBadRequest && !strings.Contains(raw, "status-error") {
			t.Errorf("incompatible pair = %d: %s", status, raw)
		}
		if stored := journey.storedOwner(t); stored.CycleLength != 21 || stored.PeriodLength != 5 {
			t.Errorf("stored cycle=%d period=%d", stored.CycleLength, stored.PeriodLength)
		}
	})

	t.Run("JSON", func(t *testing.T) {
		journey, _ := open(t, "cycle-json@example.com")
		journey.send(t, http.MethodPatch, cycleSettingsPath, "application/json", `{"cycle_length":31}`)
		journey.send(t, http.MethodPatch, cycleSettingsPath, "application/json", `{"cycle_length":28,"base_cycle_length":28,"usage_goal":"avoid_pregnancy","base_usage_goal":"health"}`)
		if stored := journey.storedOwner(t); stored.CycleLength != 31 || stored.UsageGoal != "avoid_pregnancy" {
			t.Errorf("stored cycle=%d goal=%q", stored.CycleLength, stored.UsageGoal)
		}
		journey.send(t, http.MethodPatch, cycleSettingsPath, "application/json", `{"cycle_length":28}`)
		if got := journey.storedOwner(t).CycleLength; got != 28 {
			t.Errorf("a body without a base: cycle=%d", got)
		}
	})

	t.Run("a base that is no number", func(t *testing.T) {
		journey, page := open(t, "cycle-base@example.com")
		for _, name := range []string{"base_cycle_length", "base_period_length"} {
			save(t, journey, edited(page, "cycle_length", "31", name, "many"), http.StatusBadRequest)
		}
		if got := journey.storedOwner(t).CycleLength; got != 28 {
			t.Errorf("a refused save wrote cycle=%d", got)
		}
	})
}

// openedSettingsForm is what a form of a freshly loaded Settings page submits
// when nothing on it is touched.
func (journey cycleStartJourney) openedSettingsForm(t *testing.T, action string) url.Values {
	t.Helper()
	page := mustParseHTMLDocument(t, journey.send(t, http.MethodGet, "/settings", "", ""))
	form := htmlFindElement(page, func(node *html.Node) bool {
		return node.Data == "form" && htmlAttr(node, "action") == action
	})
	if form == nil {
		t.Fatalf("the Settings page has no form for %s", action)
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

func (journey cycleStartJourney) saveSettingsForm(t *testing.T, path string, form url.Values) (int, string) {
	t.Helper()
	status, _, raw := journey.answer(t, http.MethodPatch, path, cycleStartFormType, form.Encode(), nil)
	return status, raw
}

func (journey cycleStartJourney) storedOwner(t *testing.T) models.User {
	t.Helper()
	var user models.User
	if err := journey.database.First(&user, journey.user.ID).Error; err != nil {
		t.Fatalf("load the owner: %v", err)
	}
	return user
}

func without(form url.Values, names ...string) url.Values {
	form = cloneFormValues(form)
	for _, name := range names {
		form.Del(name)
	}
	return form
}

func TestAnOldTrackingFormWritesOnlyWhatItsOwnerChanged(t *testing.T) {
	t.Parallel()
	oldTrackingFormWritesOnlyItsChanges(t, false)
}

func TestAnOldTrackingFormWritesOnlyWhatItsOwnerChangedPostgres(t *testing.T) {
	oldTrackingFormWritesOnlyItsChanges(t, true)
}

func oldTrackingFormWritesOnlyItsChanges(t *testing.T, postgres bool) {
	owners := newCycleStartJourneys(t, postgres)

	save := func(t *testing.T, journey cycleStartJourney, form url.Values, want int) string {
		t.Helper()
		status, raw := journey.saveSettingsForm(t, trackingSettingsPath, form)
		if status != want {
			t.Fatalf("save = %d, want %d: %s", status, want, raw)
		}
		return raw
	}

	t.Run("sections hidden since stay hidden", func(t *testing.T) {
		journey := owners(t, "tracking-hidden@example.com", "UTC")
		page := journey.openedSettingsForm(t, trackingSettingsPath)

		// Another tab: two sections hidden, one field switched on, Fahrenheit.
		other := without(journey.openedSettingsForm(t, trackingSettingsPath), "show_sex_chip", "show_notes_field")
		save(t, journey, edited(other, "track_lh_test", "true", "temperature_unit", "f"), http.StatusOK)

		save(t, journey, edited(page, "track_bbt", "true"), http.StatusOK)
		stored := journey.storedOwner(t)
		if !stored.TrackBBT || !stored.TrackLHTest || !stored.HideSexChip || !stored.HideNotesField || stored.TemperatureUnit != "f" {
			t.Errorf("stored bbt=%t lh=%t hideSex=%t hideNotes=%t unit=%q", stored.TrackBBT, stored.TrackLHTest, stored.HideSexChip, stored.HideNotesField, stored.TemperatureUnit)
		}
	})

	t.Run("an unticked box is a change", func(t *testing.T) {
		journey := owners(t, "tracking-untick@example.com", "UTC")
		page := journey.openedSettingsForm(t, trackingSettingsPath)
		save(t, journey, without(page, "show_cycle_factors"), http.StatusOK)
		if !journey.storedOwner(t).HideCycleFactors {
			t.Error("unticking the section did not hide it")
		}
	})

	// Both settings with a choice have two values, so two changes of one value
	// agree; a second submit of the same body is one such pair.
	t.Run("the same change twice", func(t *testing.T) {
		journey := owners(t, "tracking-twice@example.com", "UTC")
		page := edited(journey.openedSettingsForm(t, trackingSettingsPath), "temperature_unit", "f", "week_starts_on", "monday")
		save(t, journey, page, http.StatusOK)
		save(t, journey, page, http.StatusOK)
		if stored := journey.storedOwner(t); stored.TemperatureUnit != "f" || stored.WeekStartsOn != "monday" {
			t.Errorf("stored unit=%q week=%q", stored.TemperatureUnit, stored.WeekStartsOn)
		}
	})

	t.Run("JSON", func(t *testing.T) {
		journey := owners(t, "tracking-json@example.com", "UTC")
		journey.send(t, http.MethodPatch, trackingSettingsPath, "application/json", `{"track_lh_test":true,"temperature_unit":"f"}`)

		// With base members: the untouched ones are left, and echoed as stored.
		answer := journey.send(t, http.MethodPatch, trackingSettingsPath, "application/json",
			`{"track_bbt":true,"base_track_bbt":false,"track_lh_test":false,"base_track_lh_test":false,"temperature_unit":"c","base_temperature_unit":"c"}`)
		if !strings.Contains(answer, `"track_lh_test":true`) || !strings.Contains(answer, `"temperature_unit":"f"`) {
			t.Errorf("answer does not carry what is stored: %s", answer)
		}
		if stored := journey.storedOwner(t); !stored.TrackBBT || !stored.TrackLHTest || stored.TemperatureUnit != "f" {
			t.Errorf("stored bbt=%t lh=%t unit=%q", stored.TrackBBT, stored.TrackLHTest, stored.TemperatureUnit)
		}

		// The published hide_* members are compared in their shown spelling.
		journey.send(t, http.MethodPatch, trackingSettingsPath, "application/json", `{"track_bbt":true,"track_lh_test":true,"temperature_unit":"f","hide_sex_chip":true}`)
		journey.send(t, http.MethodPatch, trackingSettingsPath, "application/json",
			`{"track_bbt":true,"track_lh_test":true,"temperature_unit":"f","hide_sex_chip":false,"base_hide_sex_chip":false,"hide_notes_field":true,"base_hide_notes_field":false}`)
		if stored := journey.storedOwner(t); !stored.HideSexChip || !stored.HideNotesField {
			t.Errorf("stored hideSex=%t hideNotes=%t", stored.HideSexChip, stored.HideNotesField)
		}

		// Without them the body is the whole bundle, as before.
		journey.send(t, http.MethodPatch, trackingSettingsPath, "application/json", `{"temperature_unit":"c"}`)
		if stored := journey.storedOwner(t); stored.TrackBBT || stored.TrackLHTest || stored.TemperatureUnit != "c" {
			t.Errorf("stored bbt=%t lh=%t unit=%q", stored.TrackBBT, stored.TrackLHTest, stored.TemperatureUnit)
		}
	})
}
