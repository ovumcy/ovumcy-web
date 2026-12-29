package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// These tests are the runtime half of the ASVS 5.0 evidence for input handling;
// asvs_input_source_evidence_test.go holds the half read from the source tree.
// Each name carries the requirement it stands for.

type inputEvidenceOwner struct {
	app      *fiber.App
	database *gorm.DB
	user     models.User
	cookie   string
}

type inputEvidenceAnswer struct {
	status int
	header http.Header
	body   string
}

func newInputEvidenceOwner(t *testing.T, email string, onboarded bool) inputEvidenceOwner {
	t.Helper()
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
	user := createOnboardingTestUser(t, database, email, "StrongPass1", onboarded)
	return inputEvidenceOwner{app: app, database: database, user: user, cookie: loginAndExtractAuthCookie(t, app, email, "StrongPass1")}
}

func (owner inputEvidenceOwner) send(t *testing.T, method, target, contentType, body string) inputEvidenceAnswer {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Accept", fiber.MIMEApplicationJSON)
	request.Header.Set("Accept-Language", "en")
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if owner.cookie != "" {
		request.Header.Set("Cookie", owner.cookie)
		bindDayWriteForTest(t, request, owner.user.ID)
	}
	sendRequestTimezoneForTest(request, testRequestTimezone)
	response, err := owner.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("%s %s: read answer: %v", method, target, err)
	}
	return inputEvidenceAnswer{status: response.StatusCode, header: response.Header, body: string(raw)}
}

func (owner inputEvidenceOwner) sendForm(t *testing.T, method, target, body string) inputEvidenceAnswer {
	t.Helper()
	return owner.send(t, method, target, fiber.MIMEApplicationForm, body)
}

func (owner inputEvidenceOwner) sendJSON(t *testing.T, method, target, body string) inputEvidenceAnswer {
	t.Helper()
	return owner.send(t, method, target, fiber.MIMEApplicationJSON, body)
}

func (owner inputEvidenceOwner) stored(t *testing.T) models.User {
	t.Helper()
	var user models.User
	if err := owner.database.First(&user, owner.user.ID).Error; err != nil {
		t.Fatalf("load account: %v", err)
	}
	return user
}

func (owner inputEvidenceOwner) storedDay(t *testing.T, day time.Time) models.DailyLog {
	t.Helper()
	entry, err := fetchLogByDateForTest(owner.database, owner.user.ID, day, time.UTC)
	if err != nil {
		t.Fatalf("load day %s: %v", day.Format(time.DateOnly), err)
	}
	return entry
}

func (owner inputEvidenceOwner) reminders(t *testing.T) []models.CycleDayReminder {
	t.Helper()
	var rules []models.CycleDayReminder
	if err := owner.database.Where("user_id = ?", owner.user.ID).Order("id").Find(&rules).Error; err != nil {
		t.Fatalf("load reminders: %v", err)
	}
	return rules
}

func requireAccepted(t *testing.T, what string, answer inputEvidenceAnswer) {
	t.Helper()
	if answer.status >= http.StatusBadRequest {
		t.Fatalf("%s answered %d: %s", what, answer.status, answer.body)
	}
}

// requireRefused wants a refusal of the input: a 5xx would mean the value got
// past validation and broke something behind it.
func requireRefused(t *testing.T, what string, answer inputEvidenceAnswer) {
	t.Helper()
	if answer.status < http.StatusBadRequest || answer.status >= http.StatusInternalServerError {
		t.Fatalf("%s answered %d, want a 4xx refusal: %s", what, answer.status, answer.body)
	}
}

func evidenceDay(offset int) time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day()+offset, 0, 0, 0, 0, time.UTC)
}

func dayPath(day time.Time) string {
	return "/api/v1/days/" + day.Format(time.DateOnly)
}

// ASVS V15.3.7: a form field is read from the form body. The same name in the
// URL neither replaces the posted value nor supplies one the form left out.
func TestASVS_V15_3_7_AURLValueNeverReachesAFormField(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-1537-settings@example.com", true)

	t.Run("cycle", func(t *testing.T) {
		requireAccepted(t, "cycle", owner.sendForm(t, http.MethodPatch,
			"/api/v1/users/current/cycle?cycle_length=40&period_length=7&irregular_cycle=true&unpredictable_cycle=true&usage_goal=avoid&age_group=age_35_plus",
			"cycle_length=30&period_length=4&usage_goal=health"))
		user := owner.stored(t)
		if user.CycleLength != 30 || user.PeriodLength != 4 || user.IrregularCycle || user.UnpredictableCycle || user.UsageGoal != "health" || user.AgeGroup != "" {
			t.Fatalf("a URL value reached the cycle settings: %d/%d irregular=%t unpredictable=%t goal=%q age=%q",
				user.CycleLength, user.PeriodLength, user.IrregularCycle, user.UnpredictableCycle, user.UsageGoal, user.AgeGroup)
		}
		requireRefused(t, "cycle lengths named by the URL alone", owner.sendForm(t, http.MethodPatch,
			"/api/v1/users/current/cycle?cycle_length=40&period_length=7", "irregular_cycle=false"))
	})
	t.Run("reminder lead", func(t *testing.T) {
		requireAccepted(t, "reminders", owner.sendForm(t, http.MethodPatch, "/api/v1/users/current/reminders?reminder_lead_days=9", "reminder_lead_days=5"))
		if got := owner.stored(t).ReminderLeadDays; got != 5 {
			t.Fatalf("lead days %d, want the posted 5", got)
		}
		requireRefused(t, "lead days named by the URL alone", owner.sendForm(t, http.MethodPatch, "/api/v1/users/current/reminders?reminder_lead_days=9", ""))
	})
	t.Run("tracking", func(t *testing.T) {
		requireAccepted(t, "tracking", owner.sendForm(t, http.MethodPatch,
			"/api/v1/users/current/tracking?track_bbt=true&temperature_unit=f&show_notes_field=true&week_starts_on=sunday",
			"temperature_unit=c&week_starts_on=monday"))
		user := owner.stored(t)
		if user.TrackBBT || user.TemperatureUnit != "c" || !user.HideNotesField || user.WeekStartsOn != "monday" {
			t.Fatalf("a URL value reached tracking: bbt=%t unit=%q hide_notes=%t week=%q", user.TrackBBT, user.TemperatureUnit, user.HideNotesField, user.WeekStartsOn)
		}
		if err := owner.database.Model(&models.User{}).Where("id = ?", owner.user.ID).Update("hide_notes_field", false).Error; err != nil {
			t.Fatalf("show notes again: %v", err)
		}
	})
	t.Run("timezone", func(t *testing.T) {
		requireAccepted(t, "timezone", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/timezone?timezone=Asia/Tokyo", "timezone=Europe/Paris"))
		if got := owner.stored(t).Timezone; got != "Europe/Paris" {
			t.Fatalf("timezone %q, want the posted Europe/Paris", got)
		}
	})
	t.Run("webhook", func(t *testing.T) {
		owner.sendForm(t, http.MethodPost,
			"/api/v1/users/current/webhook?webhook_enabled=true&webhook_url=https://hook.example.test/planted", "webhook_notify_period=true")
		if user := owner.stored(t); user.WebhookURL != "" || user.WebhookEnabled {
			t.Fatalf("a URL value stored a webhook address (stored=%t) or switched delivery on (%t)", user.WebhookURL != "", user.WebhookEnabled)
		}
		requireAccepted(t, "webhook in the body", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/webhook",
			"webhook_enabled=true&webhook_url=https://hook.example.test/posted&webhook_notify_period=true"))
		if user := owner.stored(t); user.WebhookURL == "" || !user.WebhookEnabled {
			t.Fatal("the posted webhook was not stored")
		}
	})
	t.Run("cycle-day reminder", func(t *testing.T) {
		requireAccepted(t, "cycle-day reminder", owner.sendForm(t, http.MethodPost,
			"/api/v1/users/current/cycle-day-reminders?cycle_day=9&remind_at_hour=20&label=url&send_label=true", "cycle_day=5&remind_at_hour=8&label=body"))
		rules := owner.reminders(t)
		if len(rules) != 1 || rules[0].CycleDay != 5 || rules[0].RemindAtHour != 8 || rules[0].Label != "body" || rules[0].SendLabel {
			t.Fatalf("stored reminders %+v, want the posted one alone", rules)
		}
	})
	t.Run("calendar feed", func(t *testing.T) {
		requireAccepted(t, "calendar feed", owner.sendForm(t, http.MethodPost,
			"/api/v1/users/current/calendar-feed?calendar_feed_detailed_titles=true&calendar_feed_period_span=true&calendar_feed_fertile_window=true", ""))
		user := owner.stored(t)
		if user.CalendarFeedDetailedTitles || user.CalendarFeedPeriodSpan || user.CalendarFeedFertileWindow {
			t.Fatal("a URL value opened calendar details the form did not ask for")
		}
	})
	t.Run("cycle start", func(t *testing.T) {
		first, second := evidenceDay(-6), evidenceDay(-4)
		requireAccepted(t, "first start", owner.sendForm(t, http.MethodPost, dayPath(first)+"/cycle-start", ""))
		requireRefused(t, "a confirmation named by the URL alone", owner.sendForm(t, http.MethodPost,
			dayPath(second)+"/cycle-start?replace_existing=true&mark_uncertain=true", ""))
		if !owner.storedDay(t, first).CycleStart || owner.storedDay(t, second).CycleStart {
			t.Fatal("a confirmation in the URL moved the cycle start")
		}
		requireAccepted(t, "a confirmation in the body", owner.sendForm(t, http.MethodPost,
			dayPath(second)+"/cycle-start", "replace_existing=true&mark_uncertain=true"))
		if !owner.storedDay(t, second).CycleStart {
			t.Fatal("a confirmation in the body did not move the cycle start")
		}
	})
	t.Run("language switch", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, LanguageSwitchPath+"?lang=de&next=/login", strings.NewReader("lang=fr&next=/privacy"))
		request.Header.Set("Content-Type", fiber.MIMEApplicationForm)
		response := mustAppResponse(t, owner.app, request)
		if got := response.Header.Get("Location"); got != "/privacy" {
			t.Fatalf("redirected to %q, want the posted /privacy", got)
		}
		if got := responseCookieValue(response.Cookies(), languageCookieName); got != "fr" {
			t.Fatalf("language cookie %q, want the posted fr", got)
		}
	})
	t.Run("repeated body value", func(t *testing.T) {
		requireAccepted(t, "repeated lead days", owner.sendForm(t, http.MethodPatch, "/api/v1/users/current/reminders", "reminder_lead_days=2&reminder_lead_days=11"))
		if got := owner.stored(t).ReminderLeadDays; got != 2 {
			t.Fatalf("lead days %d, want the first posted value 2", got)
		}
	})
}

func TestASVS_V15_3_7_AURLValueNeverReachesAnOnboardingField(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-1537-onboarding@example.com", false)
	requireRefused(t, "step 1 with the skip in the URL", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/steps/1?skip_last_period=true", ""))
	requireAccepted(t, "step 1 with the skip in the body", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/steps/1", "skip_last_period=true"))

	requireAccepted(t, "step 1", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/steps/1", "last_period_start="+evidenceDay(-10).Format(time.DateOnly)))
	requireAccepted(t, "step 2", owner.sendForm(t, http.MethodPost,
		"/api/v1/onboarding/steps/2?cycle_length=40&period_length=7&irregular_cycle=true&auto_period_fill=true&usage_goal=avoid",
		"cycle_length=30&period_length=4&usage_goal=health"))
	user := owner.stored(t)
	if user.CycleLength != 30 || user.PeriodLength != 4 || user.IrregularCycle || user.AutoPeriodFill || user.UsageGoal != "health" {
		t.Fatalf("a URL value reached onboarding: %d/%d irregular=%t fill=%t goal=%q", user.CycleLength, user.PeriodLength, user.IrregularCycle, user.AutoPeriodFill, user.UsageGoal)
	}
}

// overflowingNumbers are the values a narrower or wrapping integer would turn
// into something in range: 2^32+k and 2^64+k truncate to k.
func overflowingNumbers(inRange int) []string {
	return []string{
		"-1",
		"-9223372036854775808",
		fmt.Sprint(int64(1)<<32 + int64(inRange)),
		"9223372036854775808",
		fmt.Sprintf("184467440737095516%d", 16+inRange),
		"1.5",
		"1e400",
	}
}

// ASVS V1.4.2: every number a request can set is refused outside its range,
// and a value too wide for the integer that holds it is refused rather than
// wrapped into range. The stored value is the one from before the request.
func TestASVS_V1_4_2_NoNumericSettingWrapsOrLeavesItsRange(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-142-settings@example.com", true)
	requireAccepted(t, "seed cycle", owner.sendJSON(t, http.MethodPatch, "/api/v1/users/current/cycle", `{"cycle_length":31,"period_length":6}`))
	requireAccepted(t, "seed lead", owner.sendJSON(t, http.MethodPatch, "/api/v1/users/current/reminders", `{"reminder_lead_days":4}`))
	requireAccepted(t, "seed rule", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/cycle-day-reminders", "cycle_day=5&remind_at_hour=8&label=kept"))
	rules := owner.reminders(t)
	if len(rules) != 1 {
		t.Fatalf("seeded %d reminders, want 1", len(rules))
	}
	rulePath := fmt.Sprintf("/api/v1/users/current/cycle-day-reminders/%d", rules[0].ID)

	type numericField struct {
		name, method, path string
		inRange            int
		tooFar             []string
		form, json         string
	}
	fields := []numericField{
		{"cycle length", http.MethodPatch, "/api/v1/users/current/cycle", 28, []string{"14", "91"}, "cycle_length=%s&period_length=5", `{"cycle_length":%s}`},
		{"period length", http.MethodPatch, "/api/v1/users/current/cycle", 5, []string{"0", "15"}, "cycle_length=28&period_length=%s", `{"period_length":%s}`},
		{"lead days", http.MethodPatch, "/api/v1/users/current/reminders", 3, []string{"15"}, "reminder_lead_days=%s", `{"reminder_lead_days":%s}`},
		{"cycle day", http.MethodPatch, rulePath, 7, []string{"0", "91"}, "cycle_day=%s&remind_at_hour=8", `{"cycle_day":%s,"remind_at_hour":8}`},
		{"reminder hour", http.MethodPatch, rulePath, 9, []string{"24"}, "cycle_day=5&remind_at_hour=%s", `{"cycle_day":5,"remind_at_hour":%s}`},
	}
	for _, field := range fields {
		for _, value := range append(overflowingNumbers(field.inRange), field.tooFar...) {
			requireRefused(t, field.name+" "+value+" in a form", owner.sendForm(t, field.method, field.path, fmt.Sprintf(field.form, value)))
			requireRefused(t, field.name+" "+value+" in JSON", owner.sendJSON(t, field.method, field.path, fmt.Sprintf(field.json, value)))
			user, rule := owner.stored(t), owner.reminders(t)[0]
			if user.CycleLength != 31 || user.PeriodLength != 6 || user.ReminderLeadDays != 4 || rule.CycleDay != 5 || rule.RemindAtHour != 8 || rule.Label != "kept" {
				t.Fatalf("refused %s %s still changed the account: %d/%d lead=%d rule=%+v", field.name, value, user.CycleLength, user.PeriodLength, user.ReminderLeadDays, rule)
			}
		}
		requireAccepted(t, field.name+" in range in a form", owner.sendForm(t, field.method, field.path, fmt.Sprintf(field.form, fmt.Sprint(field.inRange))))
		requireAccepted(t, field.name+" in range in JSON", owner.sendJSON(t, field.method, field.path, fmt.Sprintf(field.json, fmt.Sprint(field.inRange))))
		user, rule := owner.stored(t), owner.reminders(t)[0]
		if got := map[string]int{
			"cycle length": user.CycleLength, "period length": user.PeriodLength, "lead days": user.ReminderLeadDays,
			"cycle day": rule.CycleDay, "reminder hour": rule.RemindAtHour,
		}[field.name]; got != field.inRange {
			t.Fatalf("%s: stored %d, want the accepted %d", field.name, got, field.inRange)
		}
		if err := owner.database.Model(&models.User{}).Where("id = ?", owner.user.ID).
			Updates(map[string]any{"cycle_length": 31, "period_length": 6, "reminder_lead_days": 4}).Error; err != nil {
			t.Fatalf("restore account: %v", err)
		}
		if err := owner.database.Model(&models.CycleDayReminder{}).Where("id = ?", rules[0].ID).
			Updates(map[string]any{"cycle_day": 5, "remind_at_hour": 8, "label": "kept"}).Error; err != nil {
			t.Fatalf("restore reminder: %v", err)
		}
	}
}

func TestASVS_V1_4_2_OnboardingNumbersStayInRange(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-142-onboarding@example.com", false)
	for _, value := range append(overflowingNumbers(28), "0", "14", "91") {
		for _, member := range []string{"cycle_length", "period_length"} {
			other := map[string]string{"cycle_length": "period_length", "period_length": "cycle_length"}[member]
			otherValue := map[string]string{"cycle_length": "28", "period_length": "5"}[other]
			for transport, answer := range map[string]inputEvidenceAnswer{
				"form": owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/steps/2", member+"="+value+"&"+other+"="+otherValue),
				"JSON": owner.sendJSON(t, http.MethodPost, "/api/v1/onboarding/steps/2", fmt.Sprintf(`{%q:%s,%q:%s}`, member, value, other, otherValue)),
			} {
				if answer.status >= http.StatusInternalServerError {
					t.Fatalf("%s %s in %s answered %d", member, value, transport, answer.status)
				}
			}
			user := owner.stored(t)
			if user.CycleLength < 15 || user.CycleLength > 90 || user.PeriodLength < 1 || user.PeriodLength > 14 {
				t.Fatalf("%s=%s stored %d/%d, outside 15-90 and 1-14", member, value, user.CycleLength, user.PeriodLength)
			}
		}
	}

	// Control: the same request with numbers in range is stored as sent.
	requireAccepted(t, "numbers in range in a form", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/steps/2", "cycle_length=33&period_length=6"))
	if user := owner.stored(t); user.CycleLength != 33 || user.PeriodLength != 6 {
		t.Fatalf("the form stored %d/%d, want 33/6", user.CycleLength, user.PeriodLength)
	}
	requireAccepted(t, "numbers in range in JSON", owner.sendJSON(t, http.MethodPost, "/api/v1/onboarding/steps/2", `{"cycle_length":35,"period_length":4}`))
	if user := owner.stored(t); user.CycleLength != 35 || user.PeriodLength != 4 {
		t.Fatalf("the JSON body stored %d/%d, want 35/4", user.CycleLength, user.PeriodLength)
	}
}

func TestASVS_V1_4_2_NoDayNumberWrapsOrLeavesItsRange(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-142-day@example.com", true)
	if err := owner.database.Model(&models.User{}).Where("id = ?", owner.user.ID).Update("track_bbt", true).Error; err != nil {
		t.Fatalf("track temperature: %v", err)
	}
	day := evidenceDay(-3)
	requireAccepted(t, "seed day", owner.sendJSON(t, http.MethodPut, dayPath(day), `{"is_period":false,"mood":3,"bbt":36.5}`))

	requireSeedKept := func(what string) {
		t.Helper()
		entry := owner.storedDay(t, day)
		if entry.Mood != 3 || entry.BBT == nil || *entry.BBT != 36.5 {
			t.Fatalf("refused %s still changed the day: mood=%d bbt=%v", what, entry.Mood, entry.BBT)
		}
	}
	for _, value := range append(overflowingNumbers(4), "6") {
		requireRefused(t, "mood "+value+" in JSON", owner.sendJSON(t, http.MethodPatch, dayPath(day), `{"mood":`+value+`}`))
		requireRefused(t, "mood "+value+" in a form", owner.sendForm(t, http.MethodPatch, dayPath(day), "mood="+value))
		requireSeedKept("mood " + value)
	}
	for _, value := range []string{"33.9", "43.1", "4294967332.6", "1e308", "1e400"} {
		requireRefused(t, "bbt "+value+" in JSON", owner.sendJSON(t, http.MethodPatch, dayPath(day), `{"bbt":`+value+`}`))
		requireRefused(t, "bbt "+value+" in a form", owner.sendForm(t, http.MethodPatch, dayPath(day), "bbt="+value))
		requireSeedKept("bbt " + value)
	}
	for _, value := range []string{"NaN", "Inf", "-Inf", "0x1p5"} {
		requireRefused(t, "bbt "+value+" in a form", owner.sendForm(t, http.MethodPatch, dayPath(day), "bbt="+value))
		requireSeedKept("bbt " + value)
	}
	// Control: the same requests with numbers in range are stored.
	for _, change := range []struct {
		what   string
		answer func() inputEvidenceAnswer
		mood   int
		bbt    float64
	}{
		{"mood in a form", func() inputEvidenceAnswer { return owner.sendForm(t, http.MethodPatch, dayPath(day), "mood=4") }, 4, 36.5},
		{"bbt in a form", func() inputEvidenceAnswer { return owner.sendForm(t, http.MethodPatch, dayPath(day), "bbt=36.7") }, 4, 36.7},
		{"bbt in JSON", func() inputEvidenceAnswer {
			return owner.sendJSON(t, http.MethodPatch, dayPath(day), `{"bbt":36.8}`)
		}, 4, 36.8},
		{"mood in JSON", func() inputEvidenceAnswer {
			return owner.sendJSON(t, http.MethodPatch, dayPath(day), `{"mood":3}`)
		}, 3, 36.8},
	} {
		requireAccepted(t, change.what, change.answer())
		if entry := owner.storedDay(t, day); entry.Mood != change.mood || entry.BBT == nil || *entry.BBT != change.bbt {
			t.Fatalf("%s: stored mood=%d bbt=%v, want %d and %v", change.what, entry.Mood, entry.BBT, change.mood, change.bbt)
		}
	}
	// Zero and below is the documented way to say "not measured": it empties
	// the field and is never stored as a reading.
	requireAccepted(t, "a negative bbt", owner.sendJSON(t, http.MethodPatch, dayPath(day), `{"bbt":-36.6}`))
	if entry := owner.storedDay(t, day); entry.BBT != nil || entry.Mood != 3 {
		t.Fatalf("a negative bbt stored %v beside mood %d, want no reading", entry.BBT, entry.Mood)
	}
}

// An id that would wrap to the account's own record must not reach it.
func TestASVS_V1_4_2_NoIDInAPathWrapsToAnotherRecord(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-142-ids@example.com", true)
	requireAccepted(t, "seed rule", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/cycle-day-reminders", "cycle_day=5&remind_at_hour=8"))
	requireAccepted(t, "seed symptom", owner.sendJSON(t, http.MethodPost, "/api/v1/symptoms", `{"name":"Evidence symptom"}`))
	var symptom models.SymptomType
	if err := owner.database.Where("user_id = ? AND name = ?", owner.user.ID, "Evidence symptom").First(&symptom).Error; err != nil {
		t.Fatalf("load symptom: %v", err)
	}
	ruleID := owner.reminders(t)[0].ID

	for route, id := range map[string]uint{
		"/api/v1/users/current/cycle-day-reminders/": ruleID,
		"/api/v1/symptoms/":                          symptom.ID,
	} {
		wrapped := fmt.Sprintf("184467440737095%05d", 51616+id)
		for _, value := range []string{"0", fmt.Sprintf("-%d", id), fmt.Sprint(uint64(1)<<32 + uint64(id)), wrapped, fmt.Sprintf("%d.0", id), fmt.Sprintf("0x%x", id)} {
			requireRefused(t, "DELETE "+route+value, owner.sendForm(t, http.MethodDelete, route+value, ""))
		}
	}
	var kept models.SymptomType
	if err := owner.database.First(&kept, symptom.ID).Error; err != nil || kept.ArchivedAt != nil {
		t.Fatalf("a wrapped id archived the symptom (load error %v)", err)
	}
	if len(owner.reminders(t)) != 1 {
		t.Fatal("a wrapped id removed the reminder")
	}

	// Control: the same requests with the account's own ids do remove them.
	requireAccepted(t, "DELETE the reminder", owner.sendForm(t, http.MethodDelete, fmt.Sprintf("/api/v1/users/current/cycle-day-reminders/%d", ruleID), ""))
	requireAccepted(t, "DELETE the symptom", owner.sendForm(t, http.MethodDelete, fmt.Sprintf("/api/v1/symptoms/%d", symptom.ID), ""))
	if err := owner.database.First(&kept, symptom.ID).Error; err != nil || kept.ArchivedAt == nil {
		t.Fatalf("the symptom's own id did not archive it (load error %v)", err)
	}
	if len(owner.reminders(t)) != 0 {
		t.Fatal("the reminder's own id did not remove it")
	}
}

// ASVS V2.2.3: values that are each valid but do not belong together are
// refused, or the dependent one is dropped, by the rules the validation
// reference lists under "Values Checked Together".
func TestASVS_V2_2_3_SettingsValuesAreCheckedTogether(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-223-settings@example.com", true)
	requireAccepted(t, "seed cycle", owner.sendJSON(t, http.MethodPatch, "/api/v1/users/current/cycle", `{"cycle_length":28,"period_length":5}`))
	requireAccepted(t, "seed symptom", owner.sendJSON(t, http.MethodPost, "/api/v1/symptoms", `{"name":"Evidence symptom"}`))

	const cycle = "/api/v1/users/current/cycle"
	requireRefused(t, "period 9 days shorter than the cycle", owner.sendForm(t, http.MethodPatch, cycle, "cycle_length=15&period_length=6"))
	requireRefused(t, "cycle shortened under the stored period", owner.sendJSON(t, http.MethodPatch, cycle, `{"cycle_length":15,"period_length":6}`))
	requireRefused(t, "last period start in the future", owner.sendJSON(t, http.MethodPatch, cycle, `{"last_period_start":"`+evidenceDay(2).Format(time.DateOnly)+`"}`))
	requireRefused(t, "last period start over a year back", owner.sendJSON(t, http.MethodPatch, cycle, `{"last_period_start":"`+evidenceDay(-370).Format(time.DateOnly)+`"}`))
	if user := owner.stored(t); user.CycleLength != 28 || user.PeriodLength != 5 || user.LastPeriodStart != nil {
		t.Fatalf("a refused combination was stored: %d/%d start=%v", user.CycleLength, user.PeriodLength, user.LastPeriodStart)
	}
	requireAccepted(t, "period 10 days shorter than the cycle", owner.sendForm(t, http.MethodPatch, cycle, "cycle_length=15&period_length=5"))
	requireAccepted(t, "last period start ten days back", owner.sendJSON(t, http.MethodPatch, cycle, `{"last_period_start":"`+evidenceDay(-10).Format(time.DateOnly)+`"}`))
	if user := owner.stored(t); user.CycleLength != 15 || user.LastPeriodStart == nil {
		t.Fatalf("an accepted combination was not stored: cycle %d start=%v", user.CycleLength, user.LastPeriodStart)
	}

	owner.sendForm(t, http.MethodPost, "/api/v1/users/current/webhook", "webhook_enabled=true&webhook_notify_period=true")
	if owner.stored(t).WebhookEnabled {
		t.Fatal("reminders were switched on with no address to send to")
	}
	requireAccepted(t, "reminders with an address", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/webhook",
		"webhook_enabled=true&webhook_notify_period=true&webhook_url=https://hook.example.test/topic"))
	if !owner.stored(t).WebhookEnabled {
		t.Fatal("reminders with an address were not switched on")
	}

	const reminders = "/api/v1/users/current/cycle-day-reminders"
	requireAccepted(t, "a reminder with a blank label", owner.sendForm(t, http.MethodPost, reminders, "cycle_day=5&remind_at_hour=8&label=+&send_label=true"))
	requireAccepted(t, "a reminder with a label", owner.sendForm(t, http.MethodPost, reminders, "cycle_day=6&remind_at_hour=8&label=named&send_label=true"))
	rules := owner.reminders(t)
	if len(rules) != 2 || rules[0].SendLabel || !rules[1].SendLabel {
		t.Fatalf("stored %+v, want the label sent by the reminder that has one", rules)
	}

	requireRefused(t, "a symptom name that differs in case and spaces only", owner.sendJSON(t, http.MethodPost, "/api/v1/symptoms", `{"name":"  evidence   SYMPTOM "}`))
	requireAccepted(t, "another symptom name", owner.sendJSON(t, http.MethodPost, "/api/v1/symptoms", `{"name":"Other symptom"}`))

	from, to := evidenceDay(-1).Format(time.DateOnly), evidenceDay(-5).Format(time.DateOnly)
	for _, format := range []string{"json", "csv", "summary"} {
		requireRefused(t, format+" export that ends before it starts", owner.send(t, http.MethodGet, "/api/v1/exports/"+format+"?from="+from+"&to="+to, "", ""))
		requireAccepted(t, format+" export of the same days in order", owner.send(t, http.MethodGet, "/api/v1/exports/"+format+"?from="+to+"&to="+from, "", ""))
	}
}

func TestASVS_V2_2_3_DayValuesAreCheckedTogether(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-223-day@example.com", true)
	if err := owner.database.Model(&models.User{}).Where("id = ?", owner.user.ID).
		Updates(map[string]any{"track_bbt": true, "track_bbt_details": true}).Error; err != nil {
		t.Fatalf("track temperature: %v", err)
	}
	detachedDetails := `"bbt_excluded":true,"bbt_time":"06:30","bbt_site":"oral","new_thermometer":true`

	requireDependentValuesDropped := func(what string, day time.Time) {
		t.Helper()
		entry := owner.storedDay(t, day)
		if entry.IsPeriod || entry.CycleStart || entry.Flow != models.FlowNone {
			t.Fatalf("%s: a day without a period kept flow=%q cycle_start=%t", what, entry.Flow, entry.CycleStart)
		}
		if entry.BBT != nil || entry.BBTExcluded || entry.BBTTimeMinutes != nil || entry.BBTSite != "" || entry.NewThermometer {
			t.Fatalf("%s: temperature details kept without a reading: %+v", what, entry)
		}
		if entry.Mood != 2 {
			t.Fatalf("%s: the rest of the day was not saved, mood=%d", what, entry.Mood)
		}
	}
	saved, imported := evidenceDay(-20), evidenceDay(-21)
	requireAccepted(t, "day", owner.sendJSON(t, http.MethodPut, dayPath(saved), `{"is_period":false,"flow":"heavy","mood":2,`+detachedDetails+`}`))
	requireDependentValuesDropped("day", saved)
	requireAccepted(t, "import", owner.sendJSON(t, http.MethodPost, "/api/v1/imports/json",
		`{"entries":[{"date":"`+imported.Format(time.DateOnly)+`","period":false,"cycle_start":true,"flow":"heavy","mood_rating":2,"cycle_factors":[],`+detachedDetails+`}]}`))
	requireDependentValuesDropped("import", imported)

	// Control: the same values are kept where what they depend on is there.
	period, importedPeriod, tested := evidenceDay(-30), evidenceDay(-31), evidenceDay(-15)
	requireAccepted(t, "a period day with a reading", owner.sendJSON(t, http.MethodPut, dayPath(period), `{"is_period":true,"flow":"heavy","mood":2,"bbt":36.5,`+detachedDetails+`}`))
	requireAccepted(t, "an import of a period day with a reading", owner.sendJSON(t, http.MethodPost, "/api/v1/imports/json",
		`{"entries":[{"date":"`+importedPeriod.Format(time.DateOnly)+`","period":true,"flow":"heavy","mood_rating":2,"bbt":36.5,"cycle_factors":[],`+detachedDetails+`}]}`))
	for _, day := range []time.Time{period, importedPeriod} {
		entry := owner.storedDay(t, day)
		if !entry.IsPeriod || entry.Flow != models.FlowHeavy || entry.BBT == nil || !entry.BBTExcluded || entry.BBTTimeMinutes == nil || entry.BBTSite != "oral" || !entry.NewThermometer {
			t.Fatalf("a period day with a reading lost some of it: %+v", entry)
		}
	}
	requireAccepted(t, "a pregnancy test of a past day", owner.sendJSON(t, http.MethodPut, dayPath(tested), `{"is_period":false,"pregnancy_test":"positive"}`))

	tooFar := evidenceDay(3)
	requireRefused(t, "a period three days ahead", owner.sendJSON(t, http.MethodPut, dayPath(tooFar), `{"is_period":true,"flow":"light"}`))
	requireRefused(t, "a pregnancy test three days ahead", owner.sendJSON(t, http.MethodPut, dayPath(tooFar), `{"is_period":false,"pregnancy_test":"positive"}`))
	requireRefused(t, "an import of a period three days ahead", owner.sendJSON(t, http.MethodPost, "/api/v1/imports/json",
		`{"entries":[{"date":"`+tooFar.Format(time.DateOnly)+`","period":true,"flow":"light","cycle_factors":[]}]}`))
	var recorded int64
	if err := owner.database.Model(&models.DailyLog{}).Where("user_id = ? AND date >= ?", owner.user.ID, tooFar).Count(&recorded).Error; err != nil || recorded != 0 {
		t.Fatalf("a refused future day was stored (%d rows, error %v)", recorded, err)
	}

	first, second := evidenceDay(-6), evidenceDay(-4)
	requireAccepted(t, "first cycle start", owner.sendForm(t, http.MethodPost, dayPath(first)+"/cycle-start", ""))
	requireRefused(t, "a competing cycle start without a confirmation", owner.sendForm(t, http.MethodPost, dayPath(second)+"/cycle-start", ""))
	if !owner.storedDay(t, first).CycleStart || owner.storedDay(t, second).CycleStart {
		t.Fatal("the refused start replaced the recorded one")
	}
	requireAccepted(t, "a competing cycle start with a confirmation", owner.sendForm(t, http.MethodPost, dayPath(second)+"/cycle-start", "replace_existing=true&mark_uncertain=true"))
	if !owner.storedDay(t, second).CycleStart {
		t.Fatal("the confirmed start was not recorded")
	}
}

// ASVS V2.3.1: a step asked for before the one it depends on is refused and
// changes nothing. That the sign-in, the reset and the enrollment pass in order
// is held by TestVerifyTOTPLogin_ValidCode_IssuesSessionAndRedirects,
// TestResetPasswordJSONSuccessDoesNotExposeRecoveryCode and
// TestVerifyTOTP2FAEnrollment_ValidCode_EnablesTOTP.
func TestASVS_V2_3_1_NoFlowStartsAtALaterStep(t *testing.T) {
	t.Run("onboarding", func(t *testing.T) {
		owner := newInputEvidenceOwner(t, "asvs-231-onboarding@example.com", false)
		requireRefused(t, "completing before step 1", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/complete", ""))
		requireRefused(t, "recording a day before onboarding", owner.sendJSON(t, http.MethodPut, dayPath(evidenceDay(-1)), `{"is_period":false,"mood":3}`))
		requireRefused(t, "exporting before onboarding", owner.send(t, http.MethodGet, "/api/v1/exports/json", "", ""))
		requireAccepted(t, "step 2 before step 1", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/steps/2", "cycle_length=28&period_length=5"))
		requireRefused(t, "completing after step 2 alone", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/complete", ""))
		if owner.stored(t).OnboardingCompleted {
			t.Fatal("onboarding finished without its first step")
		}
		requireAccepted(t, "step 1", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/steps/1", "last_period_start="+evidenceDay(-10).Format(time.DateOnly)))
		requireAccepted(t, "completing in order", owner.sendForm(t, http.MethodPost, "/api/v1/onboarding/complete", ""))
		if !owner.stored(t).OnboardingCompleted {
			t.Fatal("onboarding in order did not finish")
		}
		requireAccepted(t, "recording a day after onboarding", owner.sendJSON(t, http.MethodPut, dayPath(evidenceDay(-1)), `{"is_period":false,"mood":3}`))
		requireAccepted(t, "exporting after onboarding", owner.send(t, http.MethodGet, "/api/v1/exports/json", "", ""))
	})
	t.Run("sign-in and password reset", func(t *testing.T) {
		owner := newInputEvidenceOwner(t, "asvs-231-auth@example.com", true)
		before := owner.stored(t)
		visitor := inputEvidenceOwner{app: owner.app, database: owner.database, user: owner.user}
		challenge := visitor.sendJSON(t, http.MethodPost, "/api/v1/sessions/2fa-challenge", `{"code":"123456"}`)
		requireRefused(t, "second factor without a password step", challenge)
		redeem := visitor.sendJSON(t, http.MethodPost, "/api/v1/password-resets/redeem", `{"password":"OtherPass22","confirm_password":"OtherPass22"}`)
		requireRefused(t, "new password without a recovery step", redeem)
		for what, answer := range map[string]inputEvidenceAnswer{"second factor": challenge, "reset": redeem} {
			if strings.Contains(strings.Join(answer.header.Values("Set-Cookie"), "\n"), authCookieName+"=v") {
				t.Fatalf("%s handed out a session", what)
			}
		}
		after := owner.stored(t)
		if after.PasswordHash != before.PasswordHash || after.AuthSessionVersion != before.AuthSessionVersion {
			t.Fatal("a skipped step changed the credential")
		}
	})
	t.Run("second-factor enrollment", func(t *testing.T) {
		owner := newInputEvidenceOwner(t, "asvs-231-totp@example.com", true)
		requireRefused(t, "confirming a code without the setup step", owner.sendJSON(t, http.MethodPut, "/api/v1/users/current/2fa", `{"code":"123456","password":"StrongPass1"}`))
		if user := owner.stored(t); user.TOTPEnabled || user.TOTPSecret != "" {
			t.Fatal("a second factor was stored without its setup step")
		}
	})
	t.Run("recovery code page", func(t *testing.T) {
		owner := newInputEvidenceOwner(t, "asvs-231-recovery@example.com", true)
		answer := owner.send(t, http.MethodGet, "/recovery-code", "", "")
		if answer.status != http.StatusSeeOther {
			t.Fatalf("the reveal page without a fresh code answered %d, want a redirect", answer.status)
		}
		issued := owner.sendForm(t, http.MethodPost, "/api/v1/users/current/recovery-code", "password=StrongPass1")
		requireAccepted(t, "a fresh recovery code", issued)
		var cookies []string
		for _, cookie := range (&http.Response{Header: issued.header}).Cookies() {
			if cookie.Value != "" {
				cookies = append(cookies, cookie.Name+"="+cookie.Value)
			}
		}
		owner.cookie = strings.Join(cookies, "; ")
		if answer := owner.send(t, http.MethodGet, "/recovery-code", "", ""); answer.status != http.StatusOK {
			t.Fatalf("the reveal page with a fresh code answered %d, want 200", answer.status)
		}
	})
}

// ASVS V1.1.1: input is decoded once, where its encoding is expected, and
// before it is checked. A value encoded twice is therefore checked, and
// refused or kept, as the text one decoding leaves.
func TestASVS_V1_1_1_InputIsDecodedOnceBeforeItIsChecked(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-111@example.com", true)
	day := evidenceDay(-2)
	iso := day.Format(time.DateOnly)

	requireAccepted(t, "seed day", owner.sendJSON(t, http.MethodPut, dayPath(day), `{"is_period":false,"mood":3}`))
	requireRefused(t, "a date encoded twice", owner.send(t, http.MethodGet, "/api/v1/days/"+strings.ReplaceAll(iso, "-", "%252D"), "", ""))
	requireRefused(t, "an id encoded twice", owner.sendForm(t, http.MethodDelete, "/api/v1/symptoms/%2531", ""))
	requireRefused(t, "a range bound encoded twice", owner.send(t, http.MethodGet,
		"/api/v1/days?from="+strings.ReplaceAll(iso, "-", "%252D")+"&to="+iso, "", ""))

	// Control: the same values encoded once are read.
	once := strings.ReplaceAll(iso, "-", "%2D")
	requireAccepted(t, "a date encoded once", owner.send(t, http.MethodGet, "/api/v1/days/"+once, "", ""))
	requireAccepted(t, "a range bound encoded once", owner.send(t, http.MethodGet, "/api/v1/days?from="+once+"&to="+iso, "", ""))
	requireAccepted(t, "seed symptom", owner.sendJSON(t, http.MethodPost, "/api/v1/symptoms", `{"name":"Evidence symptom"}`))
	var symptom models.SymptomType
	if err := owner.database.Where("user_id = ? AND name = ?", owner.user.ID, "Evidence symptom").First(&symptom).Error; err != nil {
		t.Fatalf("load symptom: %v", err)
	}
	encodedID := ""
	for _, digit := range fmt.Sprint(symptom.ID) {
		encodedID += "%3" + string(digit)
	}
	requireRefused(t, "the symptom's id encoded twice", owner.sendForm(t, http.MethodDelete, "/api/v1/symptoms/"+strings.ReplaceAll(encodedID, "%", "%25"), ""))
	requireAccepted(t, "the symptom's id encoded once", owner.sendForm(t, http.MethodDelete, "/api/v1/symptoms/"+encodedID, ""))

	for posted, want := range map[string]string{
		"%2Fprivacy":                   "/privacy",
		"%252Fprivacy":                 "/",
		"%2F%2Fevil.example":           "/",
		"%252F%252Fevil.example":       "/",
		"%2F%255Cevil.example":         "",
		"https%253A%252F%252Fevil.ex/": "/",
	} {
		request := httptest.NewRequest(http.MethodPost, LanguageSwitchPath, strings.NewReader("lang=en&next="+posted))
		request.Header.Set("Content-Type", fiber.MIMEApplicationForm)
		got := mustAppResponse(t, owner.app, request).Header.Get("Location")
		if want != "" && got != want {
			t.Errorf("next=%s redirected to %q, want %q", posted, got, want)
		}
		target, err := url.Parse(got)
		if err != nil || target.Host != "" || target.Scheme != "" || !strings.HasPrefix(got, "/") || strings.HasPrefix(got, "//") || strings.HasPrefix(got, `/\`) {
			t.Errorf("next=%s redirected off the site: %q", posted, got)
		}
	}

	const text = `50%25 %41 &amp; &lt;b&gt; %2B+1 \u0041`
	encoded, err := json.Marshal(text)
	if err != nil {
		t.Fatalf("encode note: %v", err)
	}
	for transport, answer := range map[string]func() inputEvidenceAnswer{
		"JSON": func() inputEvidenceAnswer {
			return owner.sendJSON(t, http.MethodPatch, dayPath(day), `{"notes":`+string(encoded)+`}`)
		},
		"form": func() inputEvidenceAnswer {
			return owner.sendForm(t, http.MethodPatch, dayPath(day), url.Values{"notes": {text}}.Encode())
		},
	} {
		if err := owner.database.Model(&models.DailyLog{}).Where("user_id = ?", owner.user.ID).Update("notes", "").Error; err != nil {
			t.Fatalf("reset note: %v", err)
		}
		requireAccepted(t, "note in "+transport, answer())
		if got := owner.storedDay(t, day).Notes; got != text {
			t.Errorf("a note sent in %s was stored as %q, want %q", transport, got, text)
		}
	}
	var exported struct {
		Entries []struct {
			Notes string `json:"notes"`
		} `json:"entries"`
	}
	export := owner.send(t, http.MethodGet, "/api/v1/exports/json", "", "")
	if err := json.Unmarshal([]byte(export.body), &exported); err != nil || len(exported.Entries) != 1 || exported.Entries[0].Notes != text {
		t.Fatalf("the export does not return the note as written (decode error %v, %d entries)", err, len(exported.Entries))
	}
}

// ASVS V1.3.10: text an owner writes is an argument to a format string, never
// the string itself, so its verbs come back as they were typed.
func TestASVS_V1_3_10_OwnerTextIsNeverReadAsAFormat(t *testing.T) {
	owner := newInputEvidenceOwner(t, "asvs-1310@example.com", true)
	const verbs = "%s%n%d%[9]v"
	encoded := url.QueryEscape(verbs)
	requireAccepted(t, "display name", owner.sendForm(t, http.MethodPatch, "/api/v1/users/current/profile", "display_name="+encoded))
	requireAccepted(t, "symptom", owner.sendForm(t, http.MethodPost, "/api/v1/symptoms", "name="+encoded))
	requireAccepted(t, "reminder label", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/cycle-day-reminders", "cycle_day=5&remind_at_hour=8&send_label=true&label="+encoded))
	requireAccepted(t, "note", owner.sendForm(t, http.MethodPut, dayPath(evidenceDay(0)), "is_period=true&flow=light&notes="+encoded))

	for _, page := range []string{"/dashboard", "/calendar", "/stats", "/settings"} {
		request := httptest.NewRequest(http.MethodGet, page, nil)
		request.Header.Set("Cookie", owner.cookie)
		sendRequestTimezoneForTest(request, testRequestTimezone)
		response := mustAppResponse(t, owner.app, request)
		body := mustReadBodyString(t, response.Body)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET %s answered %d", page, response.StatusCode)
		}
		if strings.Contains(body, "%!") {
			t.Errorf("GET %s formatted owner text", page)
		}
		if page == "/settings" && strings.Count(body, verbs) < 3 {
			t.Errorf("GET %s shows the owner's text %d times, want the name, the symptom and the label as typed", page, strings.Count(body, verbs))
		}
	}
}
