package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const calendarFeedAPIPath = "/api/v1/users/current/calendar-feed"

var shownFeedFieldPattern = regexp.MustCompile(`name="shown_feed" value="([^"]*)"`)

func TestAnOutdatedSettingsPageLeavesTheCalendarLinkAlone(t *testing.T) {
	t.Parallel()
	outdatedPageLeavesTheCalendarLinkAlone(t, false)
}

func TestAnOutdatedSettingsPageLeavesTheCalendarLinkAlonePostgres(t *testing.T) {
	outdatedPageLeavesTheCalendarLinkAlone(t, true)
}

func outdatedPageLeavesTheCalendarLinkAlone(t *testing.T, postgres bool) {
	ctx := newSettingsSecurityTestContextWithOptions(t, "feed-shown@example.com", onboardingTestAppOptions{
		enableCSRF: true,
		postgres:   postgres,
	})

	// openedCard is the link state the Settings card showed when it was opened.
	openedCard := func(t *testing.T) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/settings", nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", ctx.authCookie)
		found := shownFeedFieldPattern.FindStringSubmatch(mustReadBodyString(t, mustAppResponse(t, ctx.app, request).Body))
		if found == nil || found[1] == "" {
			t.Fatal("the card's mint form does not say what it shows")
		}
		return found[1]
	}
	mint := func(t *testing.T, path string, form url.Values, headers map[string]string) *http.Response {
		t.Helper()
		return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, path, form, headers)
	}
	asJSON := map[string]string{"Accept": "application/json"}
	mustMint := func(t *testing.T, path string, form url.Values) {
		t.Helper()
		response := mint(t, path, form, asJSON)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d, want 200: %s", path, response.StatusCode, mustReadBodyString(t, response.Body))
		}
	}
	stored := func(t *testing.T) models.User {
		t.Helper()
		return reloadUserForCalendarFeedAPI(t, ctx, ctx.user.ID)
	}
	assertRefused := func(t *testing.T, path string, shown string) {
		t.Helper()
		before := stored(t)
		// The outdated form asks for every detail the current link may not send.
		form := url.Values{"shown_feed": {shown}, "calendar_feed_detailed_titles": {"true"}, "calendar_feed_period_span": {"true"}}
		assertUntouched := func(t *testing.T, response *http.Response) {
			t.Helper()
			after := stored(t)
			if after.CalendarFeedSelector != before.CalendarFeedSelector || after.CalendarFeedVerifierMAC != before.CalendarFeedVerifierMAC ||
				after.CalendarFeedDetailedTitles != before.CalendarFeedDetailedTitles || after.CalendarFeedPeriodSpan != before.CalendarFeedPeriodSpan {
				t.Fatalf("%s: an outdated page changed the stored link", path)
			}
			if cookie := responseCookie(response.Cookies(), calendarFeedRevealCookieName); cookie != nil && cookie.Value != "" {
				t.Fatalf("%s: a refused mint sealed a reveal cookie", path)
			}
		}

		refused := mint(t, path, form, asJSON)
		assertUntouched(t, refused)
		if body := mustReadBodyString(t, refused.Body); refused.StatusCode != http.StatusConflict || !strings.Contains(body, `"calendar feed changed elsewhere"`) {
			t.Fatalf("%s: status %d, body %s; want 409 naming the reason", path, refused.StatusCode, body)
		}

		swapped := mint(t, path, form, map[string]string{"HX-Request": "true", "Accept-Language": "en"})
		assertUntouched(t, swapped)
		card := mustReadBodyString(t, swapped.Body)
		if swapped.StatusCode != http.StatusOK || !strings.Contains(card, "was changed elsewhere") || !strings.Contains(card, `id="settings-egress"`) {
			t.Fatalf("%s: status %d; want the rebuilt card saying why: %s", path, swapped.StatusCode, card)
		}
		if found := shownFeedFieldPattern.FindStringSubmatch(card); found == nil || found[1] == shown {
			t.Fatalf("%s: the rebuilt card still shows the outdated state", path)
		}

		plain := mint(t, path, form, map[string]string{"Accept": "text/html"})
		assertUntouched(t, plain)
		if location := plain.Header.Get("Location"); plain.StatusCode != http.StatusSeeOther || location != "/settings" {
			t.Fatalf("%s: a form without script got %d to %q, want 303 to /settings", path, plain.StatusCode, location)
		}
	}

	noLinkPage := openedCard(t)
	mustMint(t, calendarFeedAPIPath, url.Values{"shown_feed": {noLinkPage}, "calendar_feed_detailed_titles": {"true"}})
	if stored(t).CalendarFeedSelector == "" {
		t.Fatal("a current page's Generate stored no link")
	}

	// Case 6: an old Generate, the link created since.
	assertRefused(t, calendarFeedAPIPath, noLinkPage)

	// Case 7: an old Rotate, the link rotated since with other detail options.
	oldLinkPage := openedCard(t)
	mustMint(t, calendarFeedAPIPath+"/rotate", url.Values{"shown_feed": {oldLinkPage}})
	assertRefused(t, calendarFeedAPIPath+"/rotate", oldLinkPage)

	// Case 7: an old Rotate, the feed removed since.
	removedPage := openedCard(t)
	if revoked := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, calendarFeedAPIPath, url.Values{}, asJSON); revoked.StatusCode != http.StatusOK {
		t.Fatalf("revoke status = %d, want 200", revoked.StatusCode)
	}
	assertRefused(t, calendarFeedAPIPath+"/rotate", removedPage)

	// A caller that names no page replaces whatever is stored, as before.
	mustMint(t, calendarFeedAPIPath, url.Values{})
	before := stored(t).CalendarFeedSelector
	mustMint(t, calendarFeedAPIPath+"/rotate", url.Values{})
	if after := stored(t).CalendarFeedSelector; after == "" || after == before {
		t.Fatal("a mint without the field did not rotate the link")
	}
}
