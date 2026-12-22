package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

// ASVS V14.2.1: while the operator keeps the feed off, a stored link answers the
// ordinary 404, no link can be minted or rotated, and withdrawing still works.
func TestASVS_V14_2_1_SwitchedOffFeedServesAndMintsNothing(t *testing.T) {
	ctx := newSettingsSecurityTestContextWithOptions(t, "feed-switched-off@example.com", onboardingTestAppOptions{
		enableCSRF:              true,
		calendarFeedSwitchedOff: true,
	})
	const feedPath = "/api/v1/users/current/calendar-feed"
	settingsPage := func() string {
		request := httptest.NewRequest(http.MethodGet, "/settings", nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", ctx.authCookie)
		return mustReadBodyString(t, mustAppResponse(t, ctx.app, request).Body)
	}
	assertMintRefused := func(path string) {
		t.Helper()
		response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, path, url.Values{}, map[string]string{"Accept": "application/json"})
		if response.StatusCode != http.StatusConflict {
			t.Fatalf("%s: status %d, want 409", path, response.StatusCode)
		}
		if body := mustReadBodyString(t, response.Body); !strings.Contains(body, `"calendar feed switched off"`) {
			t.Fatalf("%s: the refusal does not name its reason: %s", path, body)
		}
		if cookie := responseCookie(response.Cookies(), calendarFeedRevealCookieName); cookie != nil {
			t.Fatalf("%s: a refused mint sealed a reveal cookie", path)
		}
	}

	assertMintRefused(feedPath)
	if stored := reloadUserForCalendarFeedAPI(t, ctx, ctx.user.ID); stored.CalendarFeedSelector != "" {
		t.Fatal("a refused mint stored a link")
	}
	page := settingsPage()
	assertAttributeValue(t, page, "data-egress-feed-state", string(services.EgressFeedServerOff))
	for _, hook := range []string{"data-settings-calendar-feed-generate", "data-settings-calendar-feed-rotate", "data-settings-calendar-feed-revoke"} {
		if strings.Contains(page, hook) {
			t.Errorf("no link stored: the card offers %s", hook)
		}
	}

	token := armCalendarFeedForUser(t, ctx.database, ctx.user.ID)
	before := reloadUserForCalendarFeedAPI(t, ctx, ctx.user.ID).CalendarFeedSelector
	real := mustAppResponse(t, ctx.app, httptest.NewRequest(http.MethodGet, calendarFeedURL(token), nil))
	unknown := mustAppResponse(t, ctx.app, httptest.NewRequest(http.MethodGet, calendarFeedURL(strings.Repeat("Z", len(token))), nil))
	if real.StatusCode != http.StatusNotFound || unknown.StatusCode != http.StatusNotFound {
		t.Fatalf("stored link = %d, unknown link = %d; want 404 for both", real.StatusCode, unknown.StatusCode)
	}
	if realBody, unknownBody := mustReadBodyString(t, real.Body), mustReadBodyString(t, unknown.Body); realBody != unknownBody {
		t.Fatalf("a stored link answers %q, an unknown one %q", realBody, unknownBody)
	}
	assertMintRefused(feedPath + "/rotate")
	if after := reloadUserForCalendarFeedAPI(t, ctx, ctx.user.ID).CalendarFeedSelector; after != before {
		t.Fatal("a refused rotation changed the stored link")
	}

	page = settingsPage()
	assertAttributeValue(t, page, "data-egress-feed-state", string(services.EgressFeedServerOffStored))
	if strings.Contains(page, "data-settings-calendar-feed-rotate") || !strings.Contains(page, "data-settings-calendar-feed-revoke") {
		t.Fatal("a stored link must offer withdrawing and nothing else")
	}

	revoked := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, feedPath, url.Values{}, map[string]string{"Accept": "application/json"})
	if revoked.StatusCode != http.StatusOK {
		t.Fatalf("revoke status = %d, want 200", revoked.StatusCode)
	}
	if stored := reloadUserForCalendarFeedAPI(t, ctx, ctx.user.ID); stored.CalendarFeedSelector != "" {
		t.Fatal("the stored link survived its revocation")
	}
}
