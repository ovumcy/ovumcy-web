package api

import (
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Replacing a cycle start clears every start of the period it joins. The
// question names all of them, the form sends them back, and the write happens
// only while they are still the ones it would clear.

const cycleStartFormType = "application/x-www-form-urlencoded"

var renderedReplaceDates = regexp.MustCompile(`name="replace_dates" value="([^"]*)"`)

var renderedReplaceShown = regexp.MustCompile(`name="replace_shown" value="([^"]*)"`)

func (journey cycleStartJourney) markStart(t *testing.T, date string, uncertain bool) {
	t.Helper()
	body := ""
	if uncertain {
		body = "mark_uncertain=true"
	}
	journey.send(t, http.MethodPost, "/api/v1/days/"+date+"/cycle-start", cycleStartFormType, body)
}

func (journey cycleStartJourney) recordPeriodDay(t *testing.T, date string) {
	t.Helper()
	journey.send(t, http.MethodPut, "/api/v1/days/"+date, "application/json", `{"is_period":true,"flow":"medium"}`)
}

func (journey cycleStartJourney) deleteDay(t *testing.T, date string) {
	t.Helper()
	if status, _, raw := journey.answer(t, http.MethodDelete, "/api/v1/days/"+date, "", "", nil); status >= http.StatusBadRequest {
		t.Fatalf("delete %s = %d: %s", date, status, raw)
	}
}

// openedConsent is what the day's form sends once every question is confirmed.
func (journey cycleStartJourney) openedConsent(t *testing.T, date string) url.Values {
	t.Helper()
	values := url.Values{"replace_existing": {"true"}, "mark_uncertain": {"true"}}
	page := journey.send(t, http.MethodGet, "/calendar/day/"+date, "", "")
	for name, field := range map[string]*regexp.Regexp{"replace_dates": renderedReplaceDates, "day_form_account": dayFormAccountInputPattern, "replace_shown": renderedReplaceShown} {
		if match := field.FindStringSubmatch(page); match != nil {
			values.Set(name, match[1])
		}
	}
	return values
}

func (journey cycleStartJourney) confirmReplace(t *testing.T, date string, consent url.Values) (int, string) {
	t.Helper()
	status, _, raw := journey.answer(t, http.MethodPost, "/api/v1/days/"+date+"/cycle-start", cycleStartFormType, consent.Encode(), nil)
	return status, raw
}

func (journey cycleStartJourney) assertMarks(t *testing.T, want string) {
	t.Helper()
	if marks := cycleStartMarks(t, journey.export(t)); marks != want {
		t.Errorf("starts = %q, want %q", marks, want)
	}
}

func TestAReplaceClearsOnlyTheStartsTheOwnerWasAskedAbout(t *testing.T) {
	t.Parallel()
	replaceClearsOnlyTheStartsAskedAbout(t, false)
}

func TestAReplaceClearsOnlyTheStartsTheOwnerWasAskedAboutPostgres(t *testing.T) {
	replaceClearsOnlyTheStartsAskedAbout(t, true)
}

func replaceClearsOnlyTheStartsAskedAbout(t *testing.T, postgres bool) {
	t.Helper()
	newJourney := newCycleStartJourneys(t, postgres)

	// March 1 and an uncertain March 11 stand apart. A mark on March 4 replaces
	// March 1 alone, until a period day on March 7 joins all three.
	apart := func(t *testing.T, email string) cycleStartJourney {
		t.Helper()
		journey := newJourney(t, email, "UTC")
		journey.markStart(t, "2026-03-01", false)
		journey.markStart(t, "2026-03-11", true)
		return journey
	}
	refused := func(t *testing.T, journey cycleStartJourney, consent url.Values) {
		t.Helper()
		before := decodeCycleStartJSON(t, journey.export(t))
		status, raw := journey.confirmReplace(t, "2026-03-04", consent)
		if status != http.StatusConflict || !strings.Contains(raw, `"error":"cycle start replace required"`) {
			t.Errorf("answer = %d %s, want 409 and the replace question", status, raw)
		}
		if after := decodeCycleStartJSON(t, journey.export(t)); !reflect.DeepEqual(after, before) {
			t.Errorf("a refused replace changed the account\nbefore: %v\nafter:  %v", before, after)
		}
	}
	accepted := func(t *testing.T, journey cycleStartJourney, consent url.Values, marks string) {
		t.Helper()
		if status, raw := journey.confirmReplace(t, "2026-03-04", consent); status != http.StatusOK {
			t.Errorf("answer = %d %s, want 200", status, raw)
		}
		journey.assertMarks(t, marks)
	}

	t.Run("a start joins the period after the question", func(t *testing.T) {
		journey := apart(t, "consent-joined@example.com")
		consent := journey.openedConsent(t, "2026-03-04")
		journey.recordPeriodDay(t, "2026-03-07")
		refused(t, journey, consent)
		accepted(t, journey, journey.openedConsent(t, "2026-03-04"), "2026-03-04?")
	})
	t.Run("the start is another one by then", func(t *testing.T) {
		journey := apart(t, "consent-moved@example.com")
		consent := journey.openedConsent(t, "2026-03-04")
		journey.send(t, http.MethodPost, "/api/v1/days/2026-02-28/cycle-start", cycleStartFormType, "replace_existing=true")
		refused(t, journey, consent)
	})
	t.Run("one of two starts is gone", func(t *testing.T) {
		journey := apart(t, "consent-one-gone@example.com")
		journey.recordPeriodDay(t, "2026-03-07")
		consent := journey.openedConsent(t, "2026-03-04")
		journey.deleteDay(t, "2026-03-11")
		refused(t, journey, consent)
	})
	t.Run("the only start is gone", func(t *testing.T) {
		journey := newJourney(t, "consent-none-left@example.com", "UTC")
		journey.markStart(t, "2026-03-01", false)
		consent := journey.openedConsent(t, "2026-03-04")
		journey.deleteDay(t, "2026-03-01")
		refused(t, journey, consent)
	})
	t.Run("two certain starts", func(t *testing.T) {
		journey := newJourney(t, "consent-two-certain@example.com", "UTC")
		journey.markStart(t, "2026-03-07", false)
		journey.markStart(t, "2026-03-01", false)
		consent := journey.openedConsent(t, "2026-03-04")
		if got := consent.Get("replace_dates"); got != "2026-03-01,2026-03-07" {
			t.Errorf("the form names %q, want both starts", got)
		}
		accepted(t, journey, consent, "2026-03-04?")
	})

	// A caller that names no dates agrees to one replaced start, not to more.
	t.Run("no dates over two starts", func(t *testing.T) {
		journey := apart(t, "consent-undated-two@example.com")
		journey.recordPeriodDay(t, "2026-03-07")
		refused(t, journey, url.Values{"replace_existing": {"true"}, "mark_uncertain": {"true"}})
	})
	t.Run("no dates over one start", func(t *testing.T) {
		journey := apart(t, "consent-undated-one@example.com")
		accepted(t, journey, url.Values{"replace_existing": {"true"}, "mark_uncertain": {"true"}}, "2026-03-04? 2026-03-11?")
	})
	t.Run("dates without the confirmation", func(t *testing.T) {
		journey := apart(t, "consent-unconfirmed@example.com")
		consent := journey.openedConsent(t, "2026-03-04")
		consent.Set("replace_existing", "false")
		refused(t, journey, consent)
	})
	t.Run("dates that are not dates", func(t *testing.T) {
		journey := apart(t, "consent-garbled@example.com")
		consent := journey.openedConsent(t, "2026-03-04")
		consent.Set("replace_dates", "yesterday")
		refused(t, journey, consent)
	})
}

// Every page that offers the mark names both starts, the uncertain one as such,
// in the dialog's text and in the box a browser without JavaScript shows.
func TestTheReplaceQuestionNamesEveryStartOnEverySurface(t *testing.T) {
	t.Parallel()
	journey := newCycleStartJourneys(t, false)(t, "consent-surfaces@example.com", "UTC")
	journey.markStart(t, "2026-03-06", false)
	journey.markStart(t, "2026-03-12", true)
	journey.recordPeriodDay(t, "2026-03-09")

	day := func(date int) time.Time { return time.Date(2026, time.March, date, 0, 0, 0, 0, time.UTC) }
	for language, word := range map[string]string{
		"en": "uncertain", "ru": "под вопросом", "de": "unsicher", "da": "usikker",
		"es": "dudoso", "fr": "incertain", "it": "incerto", "ms": "tidak pasti",
	} {
		for name, path := range map[string]string{
			"dashboard":      "/dashboard",
			"day":            "/calendar/day/2026-03-15",
			"day, edit":      "/calendar/day/2026-03-15?mode=edit",
			"day with a row": "/calendar/day/2026-03-09",
		} {
			t.Run(language+"/"+name, func(t *testing.T) {
				status, _, raw := journey.answer(t, http.MethodGet, path, "", "", map[string]string{"Accept-Language": language, "Accept": "text/html"})
				if status != http.StatusOK {
					t.Fatalf("%s = %d", path, status)
				}
				if match := renderedReplaceDates.FindStringSubmatch(raw); match == nil || match[1] != "2026-03-06,2026-03-12" {
					t.Errorf("the form sends back %v, want both dates", match)
				}
				list := services.LocalizedDateDisplay(language, day(6)) + "; " + services.LocalizedDateDisplay(language, day(12)) + " (" + word + ")"
				page := html.UnescapeString(raw)
				if !strings.Contains(page, `data-cycle-start-conflict-date="`+list+`"`) {
					t.Errorf("the dialog does not name %q", list)
				}
				_, box, _ := strings.Cut(page, `name="replace_existing" value="true" required>`)
				if box, _, _ = strings.Cut(box, "</label>"); !strings.Contains(box, list) || strings.Contains(box, "%") {
					t.Errorf("the box without JavaScript reads %q, want %q in it", box, list)
				}
			})
		}
	}
}

// A refusal brings the owner back to the current dates: htmx reloads the page
// and says why, and the page a plain form lands on links to the day.
func TestAStaleReplaceLeadsBackToTheCurrentQuestion(t *testing.T) {
	t.Parallel()
	journey := newCycleStartJourneys(t, false)(t, "consent-way-back@example.com", "UTC")
	journey.markStart(t, "2026-03-01", false)
	journey.markStart(t, "2026-03-11", true)
	consent := journey.openedConsent(t, "2026-03-04").Encode()
	journey.recordPeriodDay(t, "2026-03-07")
	const path = "/api/v1/days/2026-03-04/cycle-start?source=calendar"

	status, header, _ := journey.answer(t, http.MethodPost, path, cycleStartFormType, consent, map[string]string{"HX-Request": "true", "Accept": "text/html"})
	if status != http.StatusConflict || header.Get("HX-Refresh") != "true" || header.Get("X-Ovumcy-Notice-Key") != "cycle start replace required" || header.Get("X-Ovumcy-Notice") == "" {
		t.Errorf("htmx answer = %d %v, want 409, a reload and its reason", status, header)
	}
	status, _, raw := journey.answer(t, http.MethodPost, path, cycleStartFormType, consent, map[string]string{"Accept": "text/html"})
	if status != http.StatusConflict || !strings.Contains(raw, `data-flash-key="cycle start replace required"`) || !strings.Contains(raw, "day=2026-03-04") {
		t.Errorf("plain form answer = %d, want 409 and a page that links back to the day", status)
	}
	journey.assertMarks(t, "2026-03-01 2026-03-11?")
}
