package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ASVS V2.3.3 (WEB-657): a sign-up that fails while its recovery-code hand-off
// is stored leaves no account, so the same address signs up again and is shown
// its code. Before, the account stayed and the second attempt was answered as a
// taken address, without a code.
func TestASVS_V2_3_3_AFailedSignUpCanBeRepeatedAndShowsItsRecoveryCode(t *testing.T) {
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
	if err := database.Exec(`CREATE TRIGGER refuse_pickup BEFORE INSERT ON register_pickup_tokens BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}

	const email = "half-signed-up@example.com"
	failed := mustAppResponse(t, app, registerRequest(email))
	if body := mustReadBodyString(t, failed.Body); failed.StatusCode != http.StatusInternalServerError || !strings.Contains(body, registerPickupCookieErrorSpec().Key) {
		t.Fatalf("sign-up under the fault = %d %q, want 500 with its published key", failed.StatusCode, body)
	}
	if cookie := responseCookieValue(failed.Cookies(), registerPickupCookieName); cookie != "" {
		t.Fatal("a failed sign-up handed out a pickup cookie")
	}
	var accounts int64
	if err := database.Model(&models.User{}).Count(&accounts).Error; err != nil || accounts != 0 {
		t.Fatalf("the failed sign-up left %d accounts (err %v), want 0", accounts, err)
	}

	if err := database.Exec(`DROP TRIGGER refuse_pickup`).Error; err != nil {
		t.Fatal(err)
	}
	repeated := mustAppResponse(t, app, registerRequest(email))
	pickup := responseCookieValue(repeated.Cookies(), registerPickupCookieName)
	if repeated.StatusCode != http.StatusSeeOther || pickup == "" {
		t.Fatalf("the repeated sign-up = %d (pickup cookie set: %t), want 303 with one", repeated.StatusCode, pickup != "")
	}
	welcome := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	welcome.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	sameOriginNavigation.applyTo(welcome)
	shown := mustAppResponse(t, app, welcome)
	if location := shown.Header.Get("Location"); location != "/register" || responseCookieValue(shown.Cookies(), recoveryCodeCookieName) == "" {
		t.Fatalf("the repeated sign-up was sent to %q without its recovery code", location)
	}
}

// ASVS V2.3.3 (WEB-657): onboarding step 2 that cannot store the period's days
// changes no setting either.
func TestASVS_V2_3_3_AFailedOnboardingStep2ChangesNoSetting(t *testing.T) {
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
	user := createOnboardingTestUser(t, database, "half-onboarded@example.com", "StrongPass1", false)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("last_period_start", user.CreatedAt.AddDate(0, 0, -5)).Error; err != nil {
		t.Fatal(err)
	}
	load := func() models.User {
		t.Helper()
		var current models.User
		if err := database.First(&current, user.ID).Error; err != nil {
			t.Fatal(err)
		}
		return current
	}
	before := load()
	if err := database.Exec(`CREATE TRIGGER refuse_day BEFORE INSERT ON daily_logs BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}

	form := url.Values{"cycle_length": {"35"}, "period_length": {"7"}, "irregular_cycle": {"true"}, "usage_goal": {models.UsageGoalTrying}}
	response := onboardingHTMXResponse(t, app, user.ID, http.MethodPost, "/api/v1/onboarding/steps/2", authCookie, "", form)
	assertStatusCode(t, response, http.StatusInternalServerError)

	after := load()
	if after.CycleLength != before.CycleLength || after.PeriodLength != before.PeriodLength || after.IrregularCycle != before.IrregularCycle ||
		after.UsageGoal != before.UsageGoal || after.OnboardingCompleted {
		t.Fatalf("the failed step changed the account: cycle %d to %d, period %d to %d, completed %t",
			before.CycleLength, after.CycleLength, before.PeriodLength, after.PeriodLength, after.OnboardingCompleted)
	}

	if err := database.Exec(`DROP TRIGGER refuse_day`).Error; err != nil {
		t.Fatal(err)
	}
	retry := onboardingHTMXResponse(t, app, user.ID, http.MethodPost, "/api/v1/onboarding/steps/2", authCookie, "", form)
	assertStatusCode(t, retry, http.StatusNoContent)
	if saved := load(); saved.CycleLength != 35 || saved.PeriodLength != 7 || !saved.OnboardingCompleted {
		t.Fatalf("the retry saved cycle %d, period %d, completed %t", saved.CycleLength, saved.PeriodLength, saved.OnboardingCompleted)
	}
}
