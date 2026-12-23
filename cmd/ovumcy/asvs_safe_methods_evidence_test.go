package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ASVS V3.5.3: a link on another site can make a signed-in browser send GET with
// its session cookie. No GET or HEAD route changes a stored row for one. The
// single sign-on routes are off in this app; the sealed state cookie and the
// first-party guards that hold them have their own tests.
func TestASVS_V3_5_3_AGetFromAnotherSiteChangesNothing(t *testing.T) {
	test := newFailureTestApp(t)
	day := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	if status, body := test.do(http.MethodPut, "/api/v1/days/"+day, `{"is_period":true,"flow":"medium","notes":"evidence"}`); status != http.StatusOK {
		t.Fatalf("save a day: %d %.200s", status, body)
	}
	var owner models.User
	if err := test.database.First(&owner).Error; err != nil {
		t.Fatalf("read the owner: %v", err)
	}
	parameters := strings.NewReplacer(":date", day, ":token", armCalendarFeedToken(t, test.database, owner.ID))

	// Two reads keep a record of the app's own, taking nothing from the request:
	// a page adds built-in symptoms an account lacks, and the feed notes the day
	// it was last fetched. Both are done here before the comparison starts.
	for _, path := range []string{"/", parameters.Replace("/calendar/feed/:token.ics")} {
		if status, _ := test.do(http.MethodGet, path, ""); status != http.StatusOK {
			t.Fatalf("the first visit is answered %d", status)
		}
	}

	before := test.storedRows()
	if !strings.Contains(before, "daily_logs ") || !strings.Contains(before, "auth_sessions ") {
		t.Fatal("no stored day or session, so nothing could change")
	}
	served := 0
	for _, route := range test.app.GetRoutes(true) {
		if route.Method != http.MethodGet && route.Method != http.MethodHead {
			continue
		}
		path := parameters.Replace(route.Path)
		if strings.ContainsAny(path, ":*") {
			t.Errorf("%s %s: a parameter this test has no value for", route.Method, route.Path)
			continue
		}
		request := httptest.NewRequest(route.Method, path, nil)
		request.Header.Set("Accept", "text/html")
		request.Header.Set("Cookie", test.cookies)
		request.Header.Set("Referer", "https://attacker.example/")
		request.Header.Set("Sec-Fetch-Site", "cross-site")
		request.Header.Set("Sec-Fetch-Mode", "navigate")
		request.Header.Set("Sec-Fetch-Dest", "document")
		response, err := test.app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("%s %s: %v", route.Method, route.Path, err)
		}
		_ = response.Body.Close()
		if response.StatusCode == http.StatusOK && route.Method == http.MethodGet {
			served++
		}
		if after := test.storedRows(); after != before {
			t.Errorf("%s %s answered %d and changed the stored rows", route.Method, route.Path, response.StatusCode)
			for line := range strings.Lines(after) {
				if !strings.Contains(before, line) {
					t.Logf("now stored: %s", line)
				}
			}
			before = after
		}
	}
	if served < 15 {
		t.Fatalf("%d GET routes answered 200, so the sweep was not signed in", served)
	}
}
