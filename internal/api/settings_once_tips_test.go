package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const onceTipsRoute = "/api/v1/users/current/once-tips"

func loadOnceTipColumns(t *testing.T, ctx settingsSecurityTestContext, userID uint) models.User {
	t.Helper()
	stored := models.User{}
	if err := ctx.database.Select("shown_dashboard_tour_tip", "shown_sex_settings_tip", "shown_cervical_mucus_tip").First(&stored, userID).Error; err != nil {
		t.Fatalf("load once-tip columns of user %d: %v", userID, err)
	}
	return stored
}

// TestOnceTipEndpointRecordsTheTipOnTheSessionAccountOnly marks a tip twice
// (idempotent, 204 both times) and checks a second account on the same
// instance is untouched.
func TestOnceTipEndpointRecordsTheTipOnTheSessionAccountOnly(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "once-tip-owner@example.com")
	other := createOnboardingTestUser(t, ctx.database, "once-tip-other@example.com", "StrongPass1", true)

	for range 2 {
		response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, onceTipsRoute, url.Values{"tip": {"sex-section-settings"}}, nil)
		assertStatusCode(t, response, http.StatusNoContent)
	}

	stored := loadOnceTipColumns(t, ctx, ctx.user.ID)
	if !stored.ShownSexSettingsTip || stored.ShownDashboardTourTip || stored.ShownCervicalMucusTip {
		t.Fatalf("expected only the sex-section tip recorded, got %+v", stored)
	}
	if untouched := loadOnceTipColumns(t, ctx, other.ID); untouched.ShownSexSettingsTip || untouched.ShownDashboardTourTip || untouched.ShownCervicalMucusTip {
		t.Fatalf("another account's tips changed: %+v", untouched)
	}
}

func TestOnceTipEndpointRefusesAnUnknownTipAndWritesNothing(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "once-tip-unknown@example.com")

	for _, tip := range []string{"", "shown_period_tip", "dashboard-first-tour; DROP", "DASHBOARD-FIRST-TOUR"} {
		response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, onceTipsRoute, url.Values{"tip": {tip}}, map[string]string{"Accept": "application/json"})
		assertStatusCode(t, response, http.StatusBadRequest)
	}
	if stored := loadOnceTipColumns(t, ctx, ctx.user.ID); stored.ShownSexSettingsTip || stored.ShownDashboardTourTip || stored.ShownCervicalMucusTip {
		t.Fatalf("a refused tip id wrote a column: %+v", stored)
	}
}

func TestOnceTipEndpointMissingCSRFRejectedByMiddleware(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "once-tip-csrf@example.com")

	response := settingsRequestWithoutCSRF(t, ctx, http.MethodPost, onceTipsRoute, url.Values{"tip": {"dashboard-first-tour"}}, nil)
	assertStatusCode(t, response, http.StatusForbidden)
	if stored := loadOnceTipColumns(t, ctx, ctx.user.ID); stored.ShownDashboardTourTip {
		t.Fatal("a request without the CSRF token recorded the tip")
	}
}

func TestOnceTipEndpointRejectsUnauthenticated(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "once-tip-anon@example.com")
	ctx.authCookie = ""

	response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, onceTipsRoute, url.Values{"tip": {"dashboard-first-tour"}}, map[string]string{"Accept": "application/json"})
	if response.StatusCode != http.StatusUnauthorized && response.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected an unauthenticated mark to be refused, got %d", response.StatusCode)
	}
}

// TestOnceTipEndpointRefusesAnUnreadableBody: a JSON body that does not parse is
// invalid input, answered 400 with nothing recorded.
func TestOnceTipEndpointRefusesAnUnreadableBody(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "once-tip-bad-body@example.com")

	request := httptest.NewRequest(http.MethodPost, onceTipsRoute, strings.NewReader(`{"tip":`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-CSRF-Token", ctx.csrfToken)
	request.Header.Set("Cookie", settingsCookieHeader(ctx.authCookie, ctx.csrfCookie))
	bindDayWriteForTest(t, request, ctx.user.ID)
	response := mustAppResponse(t, ctx.app, request)

	assertStatusCode(t, response, http.StatusBadRequest)
	if stored := loadOnceTipColumns(t, ctx, ctx.user.ID); stored.ShownDashboardTourTip || stored.ShownSexSettingsTip || stored.ShownCervicalMucusTip {
		t.Fatalf("an unreadable body recorded a tip: %+v", stored)
	}
}

// TestOnceTipEndpointAnswersAStoreFailureAsAServerError: a write the store
// refuses is a 5xx, never a 204 that would tell the page the tip is recorded.
func TestOnceTipEndpointAnswersAStoreFailureAsAServerError(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "once-tip-store-fault@example.com")
	if err := ctx.database.Exec("ALTER TABLE users DROP COLUMN shown_cervical_mucus_tip").Error; err != nil {
		t.Fatalf("drop the column the write targets: %v", err)
	}

	response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, onceTipsRoute, url.Values{"tip": {"cervical-mucus-explainer"}}, map[string]string{"Accept": "application/json"})
	if response.StatusCode < http.StatusInternalServerError {
		t.Fatalf("expected a store failure to answer 5xx, got %d", response.StatusCode)
	}
}

// TestDashboardRendersOnlyTheOnceTipsStillPending: a tip the account has been
// shown is not in the markup at all, so no script can reveal it again.
func TestDashboardRendersOnlyTheOnceTipsStillPending(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "once-tip-render@example.com")
	marker := `data-once-tip="dashboard-first-tour"`

	render := func() string {
		request, _ := http.NewRequest(http.MethodGet, "/dashboard", nil)
		request.Header.Set("Cookie", ctx.authCookie)
		response, err := ctx.app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("dashboard request failed: %v", err)
		}
		assertStatusCode(t, response, http.StatusOK)
		return mustReadBodyString(t, response.Body)
	}

	if !strings.Contains(render(), marker) {
		t.Fatalf("expected the dashboard to render the pending tip %s", marker)
	}
	response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, onceTipsRoute, url.Values{"tip": {"dashboard-first-tour"}}, nil)
	assertStatusCode(t, response, http.StatusNoContent)
	if strings.Contains(render(), marker) {
		t.Fatalf("expected the dashboard to omit %s once it was shown", marker)
	}
}
