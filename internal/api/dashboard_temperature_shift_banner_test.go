package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestDashboardRendersTheTemperatureShiftBannerBesideItsQualifier: the late
// shift cohort's elevated streak is today-2..today, so the banner dates the
// rise today-2 and counts three readings above the coverline, with its
// after-the-fact qualifier and the page's disclaimer. It names no fertility
// status.
func TestDashboardRendersTheTemperatureShiftBannerBesideItsQualifier(t *testing.T) {
	app, database, _ := newOnboardingTestAppWithLocation(t, time.UTC)
	user := createOnboardingTestUser(t, database, "dashboard-shift-banner@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	updateStatsOverviewUser(t, database, user, map[string]any{"track_bbt": true, "usage_goal": models.UsageGoalTrying})
	seedLateThermalShiftCycle(t, database, user, today, 0)

	_, document := dashboardOvulationSlotText(t, app, authCookie)
	banner := dashboardElementByDataAttr(document, "data-dashboard-temperature-shift")
	if banner == nil {
		t.Fatal("expected the temperature-shift banner for a confirmed shift")
	}
	text := normalizeHTMLText(htmlNodeText(banner))
	since := services.LocalizedDateDisplay("en", services.AddCalendarDays(today, -2, time.UTC))
	for _, want := range []string{"Temperature shift confirmed", since, "3 readings above the coverline"} {
		if !strings.Contains(text, want) {
			t.Fatalf("banner = %q, want it to contain %q", text, want)
		}
	}
	qualifier := dashboardElementByDataAttr(banner, "data-dashboard-temperature-shift-qualifier")
	if qualifier == nil || !strings.Contains(normalizeHTMLText(htmlNodeText(qualifier)), "not a fertility status") {
		t.Fatalf("banner = %q, want its after-the-fact qualifier inside it", text)
	}
	if strings.Contains(strings.ToLower(text), "not fertile") || strings.Contains(strings.ToLower(text), "safe") {
		t.Fatalf("banner = %q reads as a fertility status", text)
	}
	if dashboardElementByDataAttr(document, "data-dashboard-prediction-disclaimer") == nil {
		t.Fatal("the banner rendered without the medical disclaimer")
	}
}

func TestDashboardShowsNoTemperatureShiftBannerWithBBTTrackingOff(t *testing.T) {
	app, database, _ := newOnboardingTestAppWithLocation(t, time.UTC)
	user := createOnboardingTestUser(t, database, "dashboard-shift-banner-off@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	updateStatsOverviewUser(t, database, user, map[string]any{"track_bbt": false, "usage_goal": models.UsageGoalTrying})
	seedLateThermalShiftCycle(t, database, user, today, 0)

	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", joinCookieHeader(authCookie, timezoneCookieName+"=UTC"))
	request.Header.Set(timezoneHeaderName, "UTC")
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	document := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
	if dashboardElementByDataAttr(document, "data-dashboard-status-header") == nil {
		t.Fatal("fixture anchor: expected the dashboard status header")
	}
	if dashboardElementByDataAttr(document, "data-dashboard-temperature-shift") != nil {
		t.Fatal("the banner rendered with BBT tracking off")
	}
}
