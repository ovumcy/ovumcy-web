package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

var onboardingShownStartInput = regexp.MustCompile(`name="shown_start" value="([^"]*)"`)

type onboardingStartPage struct {
	app    *fiber.App
	db     *gorm.DB
	cookie string
	// account is the form binding the rendered onboarding page carries.
	account string
	userID  uint
}

func newOnboardingStartPage(t *testing.T, app *fiber.App, database *gorm.DB, email string) onboardingStartPage {
	t.Helper()
	user := createOnboardingTestUser(t, database, email, passwordFormSharedPassword, false)
	cookie := loginAndExtractAuthCookie(t, app, email, passwordFormSharedPassword)
	return onboardingStartPage{app: app, db: database, userID: user.ID, cookie: cookie, account: renderedDayFormAccount(t, app, cookie, "/onboarding")}
}

// step1 sends step 1 the way the page does (htmx) or as a form without
// JavaScript does, and returns the status.
func (p onboardingStartPage) step1(t *testing.T, form url.Values, htmx bool) int {
	t.Helper()
	request := boundFormRequest(http.MethodPost, "/api/v1/onboarding/steps/1", form, p.cookie, p.account, true)
	if !htmx {
		request.Header.Del("HX-Request")
		request.Header.Set("Accept", "text/html")
	}
	return mustAppResponse(t, p.app, request).StatusCode
}

func (p onboardingStartPage) step1JSON(t *testing.T, body string) int {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/onboarding/steps/1", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", p.cookie)
	return mustAppResponse(t, p.app, request).StatusCode
}

func (p onboardingStartPage) stored(t *testing.T) string {
	t.Helper()
	var user models.User
	if err := p.db.First(&user, p.userID).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	if user.LastPeriodStart == nil {
		return ""
	}
	return user.LastPeriodStart.UTC().Format(time.DateOnly)
}

func (p onboardingStartPage) shown(t *testing.T, timezone string) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/onboarding?step=1", nil)
	request.Header.Set("Cookie", p.cookie)
	if timezone != "" {
		request.Header.Set(timezoneHeaderName, timezone)
	}
	response := mustAppResponse(t, p.app, request)
	assertStatusCode(t, response, http.StatusOK)
	match := onboardingShownStartInput.FindStringSubmatch(mustReadBodyString(t, response.Body))
	if match == nil {
		t.Fatal("the step-1 form carries no shown_start field")
	}
	return match[1]
}

func TestAnOutdatedOnboardingStepKeepsTheStartSavedSince(t *testing.T) {
	assertAnOutdatedOnboardingStepKeepsTheStartSavedSince(t, false)
}

func TestAnOutdatedOnboardingStepKeepsTheStartSavedSincePostgres(t *testing.T) {
	assertAnOutdatedOnboardingStepKeepsTheStartSavedSince(t, true)
}

func assertAnOutdatedOnboardingStepKeepsTheStartSavedSince(t *testing.T, postgres bool) {
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{postgres: postgres})
	today := time.Now().UTC()
	first := today.AddDate(0, 0, -12).Format(time.DateOnly)
	other := today.AddDate(0, 0, -19).Format(time.DateOnly)

	page := newOnboardingStartPage(t, app, database, "stale-step1@example.com")
	if got := page.shown(t, ""); got != "" {
		t.Fatalf("a new account's page shows the start %q", got)
	}
	// Another tab, opened on the same empty state, answers first.
	if status := page.step1(t, url.Values{"last_period_start": {first}, "shown_start": {""}}, true); status != http.StatusNoContent {
		t.Fatalf("the first answer: status %d", status)
	}
	if got := page.shown(t, ""); got != first {
		t.Fatalf("shown_start = %q, want %q", got, first)
	}

	refused := func(name string, status int) {
		t.Helper()
		if status != http.StatusConflict {
			t.Errorf("%s: status %d, want 409", name, status)
		}
		if got := page.stored(t); got != first {
			t.Fatalf("%s: stored start %q, want %q", name, got, first)
		}
	}
	refused("htmx date", page.step1(t, url.Values{"last_period_start": {other}, "shown_start": {""}}, true))
	refused("htmx later", page.step1(t, url.Values{"skip_last_period": {"1"}, "shown_start": {""}}, true))
	refused("form without JavaScript", page.step1(t, url.Values{"last_period_start": {other}, "shown_start": {""}}, false))
	refused("form later without JavaScript", page.step1(t, url.Values{"skip_last_period": {"1"}, "shown_start": {other}}, false))
	refused("JSON", page.step1JSON(t, `{"last_period_start":"`+other+`","shown_start":""}`))
	refused("JSON later", page.step1JSON(t, `{"skip_last_period":true,"shown_start":""}`))
	refused("damaged value on the stored date", page.step1(t, url.Values{"last_period_start": {first}, "shown_start": {"yesterday"}}, true))

	// A double click or a retry: the store already holds what this one writes.
	if status := page.step1(t, url.Values{"last_period_start": {first}, "shown_start": {""}}, true); status != http.StatusNoContent {
		t.Fatalf("a repeated answer: status %d", status)
	}
	// An up-to-date page changes the date, then answers "later", twice.
	if status := page.step1(t, url.Values{"last_period_start": {other}, "shown_start": {first}}, true); status != http.StatusNoContent || page.stored(t) != other {
		t.Fatalf("an up-to-date change: status %d, stored %q", status, page.stored(t))
	}
	for _, shown := range []string{other, other} {
		if status := page.step1(t, url.Values{"skip_last_period": {"1"}, "shown_start": {shown}}, true); status != http.StatusNoContent || page.stored(t) != "" {
			t.Fatalf("later: status %d, stored %q", status, page.stored(t))
		}
	}
	// A caller that sends no field is served as before.
	if status := page.step1JSON(t, `{"last_period_start":"`+first+`"}`); status != http.StatusOK || page.stored(t) != first {
		t.Fatalf("JSON without the field: status %d, stored %q", status, page.stored(t))
	}
	if status := page.step1(t, url.Values{"last_period_start": {other}}, true); status != http.StatusNoContent || page.stored(t) != other {
		t.Fatalf("a form without the field: status %d, stored %q", status, page.stored(t))
	}

	// A completed account is answered as before, however old the page is.
	if err := database.Model(&models.User{}).Where("id = ?", page.userID).Update("onboarding_completed", true).Error; err != nil {
		t.Fatalf("complete onboarding: %v", err)
	}
	if status := page.step1JSON(t, `{"last_period_start":"`+first+`","shown_start":""}`); status != http.StatusOK || page.stored(t) != other {
		t.Fatalf("a completed account: status %d, stored %q", status, page.stored(t))
	}
}

// The value is the stored calendar date itself: Pacific/Apia skipped
// 2011-12-30, and passing that date through the zone would name it 12-31.
func TestOnboardingShownStartIsTheStoredDateInAZoneThatSkippedIt(t *testing.T) {
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
	page := newOnboardingStartPage(t, app, database, "apia-step1@example.com")
	start := time.Date(2011, time.December, 30, 0, 0, 0, 0, time.UTC)
	if err := database.Model(&models.User{}).Where("id = ?", page.userID).Update("last_period_start", start).Error; err != nil {
		t.Fatalf("seed start: %v", err)
	}
	if got := page.shown(t, "Pacific/Apia"); got != "2011-12-30" {
		t.Fatalf("shown_start = %q, want the stored date", got)
	}
}

// A step-1 write that failed for any other reason stays the save failure.
func TestMapOnboardingStep1SaveError(t *testing.T) {
	changed := mapOnboardingStep1SaveError(fmt.Errorf("step 1: %w", services.ErrOnboardingStartChanged))
	if changed.Status != fiber.StatusConflict || changed.Key != "onboarding start changed elsewhere" {
		t.Errorf("changed start: %d %q", changed.Status, changed.Key)
	}
	fault := mapOnboardingStep1SaveError(errors.New("database is locked"))
	if fault.Status != fiber.StatusInternalServerError || fault.Key != "failed to save onboarding step" {
		t.Errorf("storage fault: %d %q", fault.Status, fault.Key)
	}
}
