package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const (
	interfaceSettingsPath = "/api/v1/users/current/interface"
	profileSettingsPath   = "/api/v1/users/current/profile"
	reminderSettingsPath  = "/api/v1/users/current/reminders"
)

func TestAnOldInterfaceProfileOrReminderFormPutsNothingBack(t *testing.T) {
	t.Parallel()
	oldSingleSettingFormsPutNothingBack(t, false)
}

func TestAnOldInterfaceProfileOrReminderFormPutsNothingBackPostgres(t *testing.T) {
	oldSingleSettingFormsPutNothingBack(t, true)
}

func oldSingleSettingFormsPutNothingBack(t *testing.T, postgres bool) {
	owners := newCycleStartJourneys(t, postgres)
	store := func(t *testing.T, journey cycleStartJourney, column string, value any) {
		t.Helper()
		if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).Update(column, value).Error; err != nil {
			t.Fatalf("store %s: %v", column, err)
		}
	}
	save := func(t *testing.T, journey cycleStartJourney, path string, form url.Values, want int) (string, string) {
		t.Helper()
		status, header, raw := journey.answer(t, http.MethodPatch, path, cycleStartFormType, form.Encode(), nil)
		if status != want {
			t.Fatalf("save %s = %d, want %d: %s", path, status, want, raw)
		}
		if want == http.StatusConflict && !strings.Contains(raw, `"error":"`+settingsChangedSinceShown+`"`) {
			t.Fatalf("conflict answer = %s", raw)
		}
		return strings.Join(header.Values("Set-Cookie"), "; "), raw
	}

	t.Run("a theme saved on an old page keeps the newer language", func(t *testing.T) {
		journey := owners(t, "language-kept@example.com", "UTC")
		store(t, journey, "interface_language", "en")
		page := journey.openedSettingsForm(t, interfaceSettingsPath)
		store(t, journey, "interface_language", "ru")

		cookies, raw := save(t, journey, interfaceSettingsPath, edited(page, "theme", "dark"), http.StatusOK)
		if got := journey.storedOwner(t).InterfaceLanguage; got != "ru" {
			t.Errorf("stored language = %q", got)
		}
		if strings.Contains(cookies, languageCookieName) {
			t.Errorf("the save set the language cookie: %s", cookies)
		}
		if !strings.Contains(raw, `"language":"ru"`) {
			t.Errorf("answer does not carry what is stored: %s", raw)
		}
	})

	t.Run("a language nobody stored yet is stored as shown", func(t *testing.T) {
		journey := owners(t, "language-first@example.com", "UTC")
		store(t, journey, "interface_language", "")
		page := journey.openedSettingsForm(t, interfaceSettingsPath)
		shown := page.Get("language")
		cookies, _ := save(t, journey, interfaceSettingsPath, page, http.StatusOK)
		if got := journey.storedOwner(t).InterfaceLanguage; got == "" || got != shown {
			t.Errorf("stored language = %q, shown %q", got, shown)
		}
		if !strings.Contains(cookies, languageCookieName) {
			t.Errorf("the save set no language cookie: %s", cookies)
		}
		// The page stays as it was drawn; its next choice is still its own.
		save(t, journey, interfaceSettingsPath, edited(page, "language", "fr"), http.StatusOK)
		if got := journey.storedOwner(t).InterfaceLanguage; got != "fr" {
			t.Errorf("stored language = %q, want fr", got)
		}
	})

	t.Run("a language picked on both sides", func(t *testing.T) {
		journey := owners(t, "language-conflict@example.com", "UTC")
		store(t, journey, "interface_language", "en")
		page := journey.openedSettingsForm(t, interfaceSettingsPath)
		store(t, journey, "interface_language", "ru")
		save(t, journey, interfaceSettingsPath, edited(page, "language", "de"), http.StatusConflict)
		if got := journey.storedOwner(t).InterfaceLanguage; got != "ru" {
			t.Errorf("a refused save stored %q", got)
		}
		save(t, journey, interfaceSettingsPath, edited(page, "language", "ru"), http.StatusOK)
	})

	// The page draws the cookie's language, which another device's choice leaves
	// behind. A pick made on a page that knew of both is not a conflict.
	t.Run("a page whose language is not the stored one", func(t *testing.T) {
		journey := owners(t, "language-cookie@example.com", "UTC")
		store(t, journey, "interface_language", "it")
		page := journey.openedSettingsForm(t, interfaceSettingsPath)
		if page.Get("language") == "it" {
			t.Fatal("the page was expected to draw another language than the stored one")
		}
		save(t, journey, interfaceSettingsPath, edited(page, "language", "de"), http.StatusOK)
		if got := journey.storedOwner(t).InterfaceLanguage; got != "de" {
			t.Errorf("stored language = %q", got)
		}
	})

	t.Run("the display name", func(t *testing.T) {
		journey := owners(t, "name-stale@example.com", "UTC")
		store(t, journey, "display_name", "Ann")
		page := journey.openedSettingsForm(t, profileSettingsPath)
		store(t, journey, "display_name", "Anna")

		// The form holds one value, so saving it untouched cannot be told from
		// asking for it: neither is answered with "saved" over another name.
		save(t, journey, profileSettingsPath, page, http.StatusConflict)
		save(t, journey, profileSettingsPath, edited(page, "display_name", "Annie"), http.StatusConflict)
		if got := journey.storedOwner(t).DisplayName; got != "Anna" {
			t.Errorf("a refused save stored %q", got)
		}

		fresh := journey.openedSettingsForm(t, profileSettingsPath)
		save(t, journey, profileSettingsPath, edited(fresh, "display_name", "  Annie  "), http.StatusOK)
		// The page now takes what it sent, spaces included, as its base.
		save(t, journey, profileSettingsPath, edited(fresh, "base_display_name", "  Annie  ", "display_name", ""), http.StatusOK)
		if got := journey.storedOwner(t).DisplayName; got != "" {
			t.Errorf("stored name = %q, want none", got)
		}
	})

	t.Run("the reminder days", func(t *testing.T) {
		journey := owners(t, "lead-stale@example.com", "UTC")
		store(t, journey, "reminder_lead_days", 3)
		page := journey.openedSettingsForm(t, reminderSettingsPath)
		store(t, journey, "reminder_lead_days", 7)

		save(t, journey, reminderSettingsPath, page, http.StatusConflict)
		save(t, journey, reminderSettingsPath, edited(page, "reminder_lead_days", "5"), http.StatusConflict)
		save(t, journey, reminderSettingsPath, edited(page, "reminder_lead_days", "7"), http.StatusOK)
		save(t, journey, reminderSettingsPath, edited(page, "base_reminder_lead_days", "x"), http.StatusBadRequest)
		if got := journey.storedOwner(t).ReminderLeadDays; got != 7 {
			t.Errorf("stored days = %d", got)
		}
		save(t, journey, reminderSettingsPath, edited(journey.openedSettingsForm(t, reminderSettingsPath), "reminder_lead_days", "5"), http.StatusOK)
		if got := journey.storedOwner(t).ReminderLeadDays; got != 5 {
			t.Errorf("stored days = %d", got)
		}
	})

	t.Run("JSON", func(t *testing.T) {
		journey := owners(t, "single-json@example.com", "UTC")
		store(t, journey, "display_name", "Ann")
		store(t, journey, "reminder_lead_days", 3)
		store(t, journey, "interface_language", "en")
		send := func(path string, body string, want int) {
			t.Helper()
			if status, _, raw := journey.answer(t, http.MethodPatch, path, "application/json", body, nil); status != want {
				t.Errorf("%s %s = %d, want %d: %s", path, body, status, want, raw)
			}
		}
		send(profileSettingsPath, `{"display_name":"Eve","base_display_name":"Bea"}`, http.StatusConflict)
		send(profileSettingsPath, `{"display_name":"Eve"}`, http.StatusOK)
		send(reminderSettingsPath, `{"reminder_lead_days":9,"base_reminder_lead_days":4}`, http.StatusConflict)
		send(reminderSettingsPath, `{"reminder_lead_days":9}`, http.StatusOK)
		send(interfaceSettingsPath, `{"language":"de","theme":"dark","base_language":"fr","base_language_stored":"fr"}`, http.StatusConflict)
		send(interfaceSettingsPath, `{"language":"de","theme":"dark"}`, http.StatusOK)
		stored := journey.storedOwner(t)
		if stored.DisplayName != "Eve" || stored.ReminderLeadDays != 9 || stored.InterfaceLanguage != "de" {
			t.Errorf("stored name=%q days=%d language=%q", stored.DisplayName, stored.ReminderLeadDays, stored.InterfaceLanguage)
		}
	})
}
