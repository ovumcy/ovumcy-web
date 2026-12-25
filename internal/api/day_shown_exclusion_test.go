package api

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Clearing a reading drops the owner's exclusion of it with the other details,
// so a page that did not show the exclusion cannot clear the reading.

func newExclusionPage(t *testing.T, postgres bool, email string) dayShownPage {
	t.Helper()
	reading := 36.6
	page := newDayShownPageOn(t, postgres, email, models.DailyLog{BBT: &reading})
	if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Update("track_bbt", true).Error; err != nil {
		t.Fatalf("enable temperature: %v", err)
	}
	return page
}

func clearingATemperatureDoesNotDropAnExclusionAddedSince(t *testing.T, postgres bool) {
	page := newExclusionPage(t, postgres, "shown-excluded@example.com")
	clear := url.Values{"bbt": {""}, "base_bbt": {"36.6"}, "shown_day": {page.shown(t)}}
	page.change(t, "bbt_excluded", true)

	assertStatusCode(t, page.send(t, http.MethodPatch, clear), http.StatusConflict)
	if row := page.stored(t); row.BBT == nil || !row.BBTExcluded {
		t.Fatalf("a refused clear wrote: bbt=%v excluded=%v", row.BBT, row.BBTExcluded)
	}
}

func TestClearingATemperatureDoesNotDropAnExclusionAddedSince(t *testing.T) {
	clearingATemperatureDoesNotDropAnExclusionAddedSince(t, false)
}

func TestClearingATemperatureDoesNotDropAnExclusionAddedSincePostgres(t *testing.T) {
	clearingATemperatureDoesNotDropAnExclusionAddedSince(t, true)
}

func aPageThatExcludedAReadingCanStillClearIt(t *testing.T, postgres bool) {
	page := newExclusionPage(t, postgres, "own-excluded@example.com")
	exclude := page.send(t, http.MethodPatch, url.Values{"bbt_excluded": {"true"}, "base_bbt_excluded": {""}, "shown_day": {page.shown(t)}})
	assertStatusCode(t, exclude, http.StatusOK)
	next := exclude.Header.Get("X-Ovumcy-Day-Shown")
	if next == "" {
		t.Fatal("the accepted save answered no new shown_day")
	}

	assertStatusCode(t, page.send(t, http.MethodPatch, url.Values{"bbt": {""}, "base_bbt": {"36.6"}, "shown_day": {next}}), http.StatusOK)
	if row := page.stored(t); row.BBT != nil || row.BBTExcluded {
		t.Fatalf("the page's own clear wrote: bbt=%v excluded=%v", row.BBT, row.BBTExcluded)
	}
}

func TestAPageThatExcludedAReadingCanStillClearIt(t *testing.T) {
	aPageThatExcludedAReadingCanStillClearIt(t, false)
}

func TestAPageThatExcludedAReadingCanStillClearItPostgres(t *testing.T) {
	aPageThatExcludedAReadingCanStillClearIt(t, true)
}
