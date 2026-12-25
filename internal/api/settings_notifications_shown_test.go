package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Outdated notification forms (WEB-657): a form posts back the fingerprint of
// what it showed, and a write from a page the row has moved on from writes
// nothing.

const shownWebhookPath = "/api/v1/users/current/webhook"

func shownFormRequest(t *testing.T, ctx settingsSecurityTestContext, method, path string, form url.Values, htmx bool) (int, string) {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", settingsCookieHeader(ctx.authCookie, ctx.csrfCookie))
	request.Header.Set("X-CSRF-Token", ctx.csrfToken)
	if htmx {
		request.Header.Set("HX-Request", "true")
		// An HTMX write comes from a rendered page, which names its account.
		binding := dayFormAccountInputPattern.FindStringSubmatch(shownPage(t, ctx))
		if binding == nil {
			t.Fatal("the page renders no account binding")
		}
		request.Header.Set(dayFormAccountHeader, binding[1])
	}
	response := mustAppResponse(t, ctx.app, request)
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode, mustReadBodyString(t, response.Body)
}

// shownPage is the settings page as one open tab holds it.
func shownPage(t *testing.T, ctx settingsSecurityTestContext) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Cookie", settingsCookieHeader(ctx.authCookie, ctx.csrfCookie))
	response := mustAppResponse(t, ctx.app, request)
	defer func() { _ = response.Body.Close() }()
	return mustReadBodyString(t, response.Body)
}

func shownValue(t *testing.T, page, name string) string {
	t.Helper()
	match := regexp.MustCompile(`name="` + name + `" value="([0-9a-f]+)"`).FindStringSubmatch(page)
	if match == nil {
		t.Fatalf("the page renders no %s field", name)
	}
	return match[1]
}

type storedNotifications struct {
	URL                      string
	Enabled, Period, Ovulate bool
	Rules                    []models.CycleDayReminder
}

func readNotifications(t *testing.T, ctx settingsSecurityTestContext) storedNotifications {
	t.Helper()
	var user models.User
	if err := ctx.database.First(&user, ctx.user.ID).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	stored := storedNotifications{URL: user.WebhookURL, Enabled: user.WebhookEnabled, Period: user.WebhookNotifyPeriod, Ovulate: user.WebhookNotifyOvulation}
	if err := ctx.database.Where("user_id = ?", ctx.user.ID).Order("id").Find(&stored.Rules).Error; err != nil {
		t.Fatalf("load rules: %v", err)
	}
	return stored
}

func requireShownRefusal(t *testing.T, body string, before, after storedNotifications) {
	t.Helper()
	if !strings.Contains(body, "status-error") || !strings.Contains(body, `id="settings-egress"`) {
		t.Errorf("an outdated form must be answered with the card and its refusal")
	}
	if !strings.Contains(body, "changed elsewhere") {
		t.Errorf("the refusal must say why")
	}
	if before.URL != after.URL || before.Enabled != after.Enabled || before.Period != after.Period || before.Ovulate != after.Ovulate || len(before.Rules) != len(after.Rules) {
		t.Fatalf("an outdated form wrote the settings")
	}
	for i := range before.Rules {
		b, a := before.Rules[i], after.Rules[i]
		if b.CycleDay != a.CycleDay || b.RemindAtHour != a.RemindAtHour || b.Label != a.Label || b.SendLabel != a.SendLabel {
			t.Fatalf("an outdated form rewrote a rule")
		}
	}
}

func saveWebhookForm(shown, address string, enabled, period, ovulation bool) url.Values {
	form := url.Values{"webhook_url": {address}}
	if shown != "" {
		form.Set("shown_webhook", shown)
	}
	for name, on := range map[string]bool{"webhook_enabled": enabled, "webhook_notify_period": period, "webhook_notify_ovulation": ovulation} {
		if on {
			form.Set(name, "true")
		}
	}
	return form
}

func TestAnOutdatedWebhookFormWritesNothing(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "shown-webhook@example.com")
	status, seedBody := shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm("", "https://old.example.test/a", true, true, true), true)
	if status != http.StatusOK {
		t.Fatalf("seed save: %d %s", status, seedBody)
	}
	old := shownValue(t, shownPage(t, ctx), "shown_webhook")

	// Another tab turns delivery off, then points it elsewhere.
	current := shownValue(t, shownPage(t, ctx), "shown_webhook")
	_, body := shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm(current, "https://new.example.test/b", false, false, true), true)
	if strings.Contains(body, "status-error") {
		t.Fatalf("a current page must not be refused")
	}
	before := readNotifications(t, ctx)

	_, body = shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm(old, "", true, true, true), true)
	requireShownRefusal(t, body, before, readNotifications(t, ctx))
	if !strings.Contains(body, "new.example.test") {
		t.Errorf("the refusal must show the current address")
	}

	// The card a save answers with, and one opened before a lead-days save, are
	// both current.
	current = shownValue(t, shownPage(t, ctx), "shown_webhook")
	status, _ = shownFormRequest(t, ctx, http.MethodPatch, "/api/v1/users/current/reminders", url.Values{"reminder_lead_days": {"5"}}, true)
	if status != http.StatusOK {
		t.Fatalf("lead days save: %d", status)
	}
	_, body = shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm(current, "", false, false, true), true)
	if strings.Contains(body, "status-error") {
		t.Fatalf("a lead days save must not outdate the webhook form")
	}
	_, body = shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm(shownValue(t, body, "shown_webhook"), "", false, false, true), true)
	if strings.Contains(body, "status-error") {
		t.Fatalf("the card a save answered with must be current")
	}

	// A caller that rendered no page saves over whatever is stored.
	status, body = shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm("", "https://new.example.test/b", false, false, true), true)
	if status != http.StatusOK || strings.Contains(body, "status-error") {
		t.Fatalf("a save without the field must be accepted, got %d", status)
	}
	before = readNotifications(t, ctx)

	_, body = shownFormRequest(t, ctx, http.MethodDelete, shownWebhookPath, url.Values{"shown_webhook": {old}}, true)
	requireShownRefusal(t, body, before, readNotifications(t, ctx))

	// The same two without JavaScript redirect to the page.
	for _, form := range []url.Values{saveWebhookForm(old, "", true, true, true), {"shown_webhook": {old}, "_method": {"DELETE"}}} {
		status, _ = shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, form, false)
		if status != http.StatusSeeOther {
			t.Errorf("a refusal without JavaScript answers %d, want a redirect", status)
		}
		if after := readNotifications(t, ctx); after.URL != before.URL || after.Enabled != before.Enabled || after.Period != before.Period {
			t.Fatalf("an outdated form without JavaScript wrote the settings")
		}
	}

	// A caller that rendered no page is judged as before.
	status, _ = shownFormRequest(t, ctx, http.MethodDelete, shownWebhookPath, url.Values{}, true)
	if status != http.StatusOK || readNotifications(t, ctx).URL != "" {
		t.Fatalf("a removal without the field must still remove, got %d", status)
	}
}

// The Remove form as the page renders it, posted without JavaScript.
func TestRemoveEndpointWithoutJavaScriptKeepsTheNotificationKinds(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "shown-remove@example.com")
	shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm("", "https://old.example.test/a", true, true, true), true)

	page := shownPage(t, ctx)
	start := strings.Index(page, "data-settings-webhook-remove")
	if start < 0 {
		t.Fatalf("no remove form rendered")
	}
	rendered := page[start : start+strings.Index(page[start:], "</form>")]
	form := url.Values{}
	for _, field := range regexp.MustCompile(`name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(rendered, -1) {
		form.Set(field[1], field[2])
	}

	status, _ := shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, form, false)
	after := readNotifications(t, ctx)
	if status != http.StatusSeeOther || after.URL != "" || after.Enabled {
		t.Fatalf("the endpoint must be removed, got %d", status)
	}
	if !after.Period || !after.Ovulate {
		t.Fatalf("removal turned the notification types off: period=%t ovulation=%t", after.Period, after.Ovulate)
	}
}

func TestAnOutdatedReminderFormWritesNothing(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "shown-rule@example.com")
	const rules = "/api/v1/users/current/cycle-day-reminders"
	rule := func(label string, send bool, extra url.Values) url.Values {
		form := url.Values{"cycle_day": {"5"}, "remind_at_hour": {"9"}, "label": {label}}
		if send {
			form.Set("send_label", "true")
		}
		for name, values := range extra {
			form[name] = values
		}
		return form
	}
	shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm("", "https://old.example.test/a", true, true, true), true)
	shownFormRequest(t, ctx, http.MethodPost, rules, rule("old label", true, nil), true)
	stored := readNotifications(t, ctx)
	if len(stored.Rules) != 1 {
		t.Fatalf("seed rule: %d", len(stored.Rules))
	}
	path := rules + "/" + strconv.FormatUint(uint64(stored.Rules[0].ID), 10)
	page := shownPage(t, ctx)
	old := url.Values{"shown_rule": {shownValue(t, page, "shown_rule")}, "shown_webhook_address": {shownValue(t, page, "shown_webhook_address")}}

	// Another tab stops sending the label.
	_, body := shownFormRequest(t, ctx, http.MethodPatch, path, rule("new label", false, old), true)
	if strings.Contains(body, "status-error") {
		t.Fatalf("a current page must not be refused")
	}
	before := readNotifications(t, ctx)

	_, body = shownFormRequest(t, ctx, http.MethodPatch, path, rule("old label", true, old), true)
	requireShownRefusal(t, body, before, readNotifications(t, ctx))
	_, body = shownFormRequest(t, ctx, http.MethodDelete, path, url.Values{"shown_rule": old["shown_rule"]}, true)
	requireShownRefusal(t, body, before, readNotifications(t, ctx))
	for _, method := range []string{"PATCH", "DELETE"} {
		form := rule("old label", true, old)
		form.Set("_method", method)
		status, _ := shownFormRequest(t, ctx, http.MethodPost, path, form, false)
		if status != http.StatusSeeOther {
			t.Errorf("%s without JavaScript answers %d, want a redirect", method, status)
		}
		if after := readNotifications(t, ctx); len(after.Rules) != 1 || after.Rules[0].Label != "new label" || after.Rules[0].SendLabel {
			t.Fatalf("an outdated %s without JavaScript wrote the rule", method)
		}
	}

	// The refused card shows the stored rule.
	_, body = shownFormRequest(t, ctx, http.MethodPatch, path, rule("old label", true, old), true)
	if !strings.Contains(body, `value="new label"`) {
		t.Errorf("the refusal must show the current rule")
	}

	// A caller that rendered no page edits over whatever is stored.
	status, body := shownFormRequest(t, ctx, http.MethodPatch, path, rule("new label", false, nil), true)
	if status != http.StatusOK || strings.Contains(body, "status-error") {
		t.Fatalf("an edit without the fields must be accepted, got %d", status)
	}

	// The address changes: a label warning that named the old host sends nothing.
	page = shownPage(t, ctx)
	address := shownValue(t, page, "shown_webhook_address")
	shownFormRequest(t, ctx, http.MethodPost, shownWebhookPath, saveWebhookForm("", "https://new.example.test/b", true, true, true), true)
	before = readNotifications(t, ctx)
	fresh := url.Values{"shown_rule": {shownValue(t, page, "shown_rule")}, "shown_webhook_address": {address}}
	_, body = shownFormRequest(t, ctx, http.MethodPatch, path, rule("new label", true, fresh), true)
	requireShownRefusal(t, body, before, readNotifications(t, ctx))
	add := rule("added", true, url.Values{"shown_webhook_address": {address}})
	add.Set("cycle_day", "7")
	_, body = shownFormRequest(t, ctx, http.MethodPost, rules, add, true)
	requireShownRefusal(t, body, before, readNotifications(t, ctx))

	// Without the label the same outdated address changes nothing that is sent.
	add.Del("send_label")
	_, body = shownFormRequest(t, ctx, http.MethodPost, rules, add, true)
	if strings.Contains(body, "status-error") || len(readNotifications(t, ctx).Rules) != 2 {
		t.Fatalf("a reminder that sends no label must be added")
	}

	// A caller that rendered no page is judged as before.
	shownFormRequest(t, ctx, http.MethodDelete, path, url.Values{}, true)
	if len(readNotifications(t, ctx).Rules) != 1 {
		t.Fatalf("a removal without the field must still remove")
	}
}
