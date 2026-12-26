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

const trackingSettingsPath = "/api/v1/users/current/tracking"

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

		// Without them the body is the whole bundle, as before.
		journey.send(t, http.MethodPatch, trackingSettingsPath, "application/json", `{"temperature_unit":"c"}`)
		if stored := journey.storedOwner(t); stored.TrackBBT || stored.TrackLHTest || stored.TemperatureUnit != "c" {
			t.Errorf("stored bbt=%t lh=%t unit=%q", stored.TrackBBT, stored.TrackLHTest, stored.TemperatureUnit)
		}
	})
}
