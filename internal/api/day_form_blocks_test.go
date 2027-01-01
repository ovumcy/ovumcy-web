package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/net/html"
)

// dayFormFieldOrder lists the day fields of a form in the order a keyboard or a
// screen reader meets them. The parts of one reading count as the temperature,
// and the cycle-start question is left out: it is asked on some days only.
func dayFormFieldOrder(form *html.Node) []string {
	names := make([]string, 0, 12)
	for _, control := range htmlFindElements(form, func(node *html.Node) bool {
		return node.Type == html.ElementNode && slices.Contains([]string{"input", "select", "textarea"}, node.Data)
	}) {
		name := htmlAttr(control, "name")
		if htmlAttr(control, "type") == "hidden" || name == "" || name == "cycle_start" {
			continue
		}
		if strings.HasPrefix(name, "bbt") || name == "new_thermometer" {
			name = "bbt"
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// Both forms are made of the same blocks (components/day_form.html). Each keeps
// its own order and ids, and neither offers a field the other lacks.
func TestDayFormsShowTheSameFieldsEachInItsOwnOrder(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "day-form-blocks@example.com", "StrongPass1", true)
	enableDashboardMeasurementTracking(t, database, user.ID)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("track_bbt_details", true).Error; err != nil {
		t.Fatalf("enable reading details: %v", err)
	}
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC).Format("2006-01-02")

	journal := []string{"is_period", "flow", "mood", "symptom_ids", "sex_activity", "mucus_sensation", "mucus_appearance", "lh_test", "pregnancy_test", "bbt", "cycle_factor_keys", "notes"}
	journalTryingToConceive := []string{"is_period", "flow", "mood", "symptom_ids", "bbt", "sex_activity", "mucus_sensation", "mucus_appearance", "lh_test", "pregnancy_test", "cycle_factor_keys", "notes"}
	editor := []string{"is_period", "symptom_ids", "mood", "cycle_factor_keys", "flow", "sex_activity", "bbt", "mucus_sensation", "mucus_appearance", "lh_test", "pregnancy_test", "notes"}

	for _, tc := range []struct {
		name, goal, path, hook string
		order, ids             []string
	}{
		{"journal", models.UsageGoalHealth, "/dashboard", "data-dashboard-save-form", journal, []string{"dashboard-symptoms", "dashboard-pregnancy-test", "dashboard-bbt", "today-notes", "save-status"}},
		{"journal, trying to conceive", models.UsageGoalTrying, "/dashboard", "data-dashboard-save-form", journalTryingToConceive, []string{"dashboard-bbt"}},
		{"calendar editor", models.UsageGoalHealth, "/calendar/day/" + today + "?mode=edit", "data-day-editor-form", editor, []string{"calendar-bbt", "calendar-notes", "calendar-save-status"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("usage_goal", tc.goal).Error; err != nil {
				t.Fatalf("set the goal: %v", err)
			}
			document := mustParseHTMLDocument(t, fetchPageBody(t, app, tc.path, authCookie))
			form := htmlFindElement(document, htmlNodeHasAttr(tc.hook))
			if form == nil {
				t.Fatalf("no form with %s on %s", tc.hook, tc.path)
			}
			if got := dayFormFieldOrder(form); !slices.Equal(got, tc.order) {
				t.Errorf("fields in order %v, want %v", got, tc.order)
			}
			for _, id := range tc.ids {
				if htmlFindElement(form, htmlNodeAttrEquals("id", id)) == nil {
					t.Errorf("no element with id %q in the form", id)
				}
			}
		})
	}

	sortedJournal, sortedEditor := slices.Sorted(slices.Values(journal)), slices.Sorted(slices.Values(editor))
	if !slices.Equal(sortedJournal, sortedEditor) {
		t.Errorf("the journal offers %v, the calendar editor %v: one of them lacks a field", sortedJournal, sortedEditor)
	}
}
