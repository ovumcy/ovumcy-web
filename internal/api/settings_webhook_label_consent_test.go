package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestAReminderLabelOptInDoesNotFollowToANewWebhookHost(t *testing.T) {
	reminderLabelOptInStaysWithItsHost(t, false)
}

func TestAReminderLabelOptInDoesNotFollowToANewWebhookHostPostgres(t *testing.T) {
	reminderLabelOptInStaysWithItsHost(t, true)
}

// reminderLabelOptInStaysWithItsHost saves and removes the destination as the
// notifications card does. The label opt-in is made on a form naming the host,
// so it lasts as long as that host, and the card says when it was taken off.
func reminderLabelOptInStaysWithItsHost(t *testing.T, postgres bool) {
	t.Helper()
	fixture := newDayFormAccountFixtureWithOptions(t, "label-host", onboardingTestAppOptions{postgres: postgres})
	ownerID, otherID := fixture.first.ID, fixture.second.ID

	for _, userID := range []uint{ownerID, otherID} {
		rule := models.CycleDayReminder{UserID: userID, CycleDay: 5, RemindAtHour: 9, Label: "check", SendLabel: true}
		if err := fixture.database.Create(&rule).Error; err != nil {
			t.Fatalf("seed a rule: %v", err)
		}
	}
	sends := func(userID uint) bool {
		var rule models.CycleDayReminder
		if err := fixture.database.Where("user_id = ?", userID).First(&rule).Error; err != nil {
			t.Fatalf("load the rule: %v", err)
		}
		return rule.SendLabel
	}
	tick := func() {
		if err := fixture.database.Model(&models.CycleDayReminder{}).Where("user_id = ?", ownerID).Update("send_label", true).Error; err != nil {
			t.Fatalf("tick the label: %v", err)
		}
	}
	const labelsOff = "_labels_off"

	for _, step := range []struct {
		name    string
		method  string
		address string
		kept    bool
	}{
		{"the first host", http.MethodPost, "https://one.example.com/a", false},
		{"the same host, another path", http.MethodPost, "https://one.example.com/b", true},
		{"a save that keeps the address", http.MethodPost, "", true},
		{"another host", http.MethodPost, "https://two.example.com/b", false},
		{"the destination removed", http.MethodDelete, "", false},
	} {
		tick()
		form := url.Values{}
		if step.method == http.MethodPost {
			form.Set("webhook_enabled", "true")
			form.Set("notify_period", "true")
			form.Set("webhook_url", step.address)
		}
		request := boundFormRequest(step.method, "/api/v1/users/current/webhook", form, fixture.firstCookie, fixture.firstBinding, true)
		if step.method == http.MethodDelete {
			request.Header.Set(dayFormAccountWireHeader, fixture.firstBinding)
		}
		response := mustAppResponse(t, fixture.app, request)
		body := mustReadBodyString(t, response.Body)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d %s", step.name, response.StatusCode, body)
		}
		if got := sends(ownerID); got != step.kept {
			t.Errorf("%s: the owner's label opt-in = %t, want %t", step.name, got, step.kept)
		}
		if said := strings.Contains(body, labelsOff); said == step.kept {
			t.Errorf("%s: the card says the labels were turned off = %t, want %t", step.name, said, !step.kept)
		}
		if !sends(otherID) {
			t.Fatalf("%s: another owner's opt-in was touched", step.name)
		}
	}
}
