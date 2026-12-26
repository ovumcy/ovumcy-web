package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Un-ticking a period day clears the days its own tick filled, and no others.

func assertUntickClearsOnlyItsOwnDays(t *testing.T, postgres bool) {
	cases := map[string]struct {
		act    func(*testing.T, tickPage)
		period string
	}{
		"days a later tick filled stay": {func(t *testing.T, page tickPage) {
			page.tick(t, 0)
			page.untick(t, -3)
		}, "-2 -1 0"},
		"days its own tick filled go": {func(t *testing.T, page tickPage) {
			page.tick(t, -12)
			page.untick(t, -12)
		}, "-3"},
		"days it filled again go again": {func(t *testing.T, page tickPage) {
			page.tick(t, -12)
			page.untick(t, -12)
			page.tick(t, -12)
			page.untick(t, -12)
		}, "-3"},
		"a filled day taken over by hand filled nothing before it": {func(t *testing.T, page tickPage) {
			page.tick(t, 0)
			page.send(t, http.MethodPatch, -1, url.Values{"notes": {"mine"}})
			page.untick(t, -1)
		}, "-3 -2 0"},
		"a filled day taken over by hand filled nothing after it": {func(t *testing.T, page tickPage) {
			page.tick(t, -12)
			page.send(t, http.MethodPatch, -11, url.Values{"notes": {"mine"}})
			page.untick(t, -12)
			page.untick(t, -11)
		}, "-10 -9 -8 -3"},
		"a day of unknown origin stays": {func(t *testing.T, page tickPage) {
			page.tick(t, -12)
			page.change(t, -10, map[string]any{"auto_filled": nil})
			page.untick(t, -12)
		}, "-10 -9 -8 -3"},
		"a day of unknown origin beside the un-ticked one stays": {func(t *testing.T, page tickPage) {
			page.tick(t, -12)
			page.change(t, -11, map[string]any{"auto_filled": nil})
			page.untick(t, -12)
		}, "-11 -10 -9 -8 -3"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			page := newTickPage(t, postgres, "own-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			test.act(t, page)
			if period, _ := page.stored(t); period != test.period {
				t.Fatalf("period days = %q, want %q", period, test.period)
			}
		})
	}
}

func TestUntickClearsOnlyItsOwnDays(t *testing.T) { assertUntickClearsOnlyItsOwnDays(t, false) }

func TestUntickClearsOnlyItsOwnDaysOnPostgres(t *testing.T) {
	assertUntickClearsOnlyItsOwnDays(t, true)
}
