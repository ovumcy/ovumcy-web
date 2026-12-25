package api

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// The writes below are made from a page rendered before another device wrote
// the day: each must be refused and leave the newer data in place. Each sends
// what that page holds, read off the rendered form.

var shownDayInput = regexp.MustCompile(`name="shown_day" value="([^"]*)"`)

type dayShownPage struct {
	app    *fiber.App
	db     *gorm.DB
	cookie string
	user   models.User
	day    time.Time
	date   string
}

func newDayShownPage(t *testing.T, email string, row models.DailyLog) dayShownPage {
	t.Helper()
	return newDayShownPageOn(t, false, email, row)
}

// newDayShownPageOn is newDayShownPage on either engine.
func newDayShownPageOn(t *testing.T, postgres bool, email string, row models.DailyLog) dayShownPage {
	t.Helper()
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{postgres: postgres})
	user := createOnboardingTestUser(t, database, email, "StrongPass1", true)
	day := time.Now().UTC().AddDate(0, 0, -60).Truncate(24 * time.Hour)
	row.UserID, row.Date = user.ID, day
	if row.Flow == "" {
		row.Flow = models.FlowNone
	}
	if err := database.Create(&row).Error; err != nil {
		t.Fatalf("seed day: %v", err)
	}
	return dayShownPage{app: app, db: database, cookie: loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1"), user: user, day: day, date: day.Format("2006-01-02")}
}

func (page dayShownPage) account(t *testing.T) string {
	t.Helper()
	return renderedDayFormAccount(t, page.app, page.cookie, "/dashboard")
}

// shown reads the shown_day the calendar editor of the day carries now.
func (page dayShownPage) shown(t *testing.T) string {
	t.Helper()
	request, _ := http.NewRequest(http.MethodGet, "/calendar/day/"+page.date+"?mode=edit", nil)
	request.Header.Set("Cookie", page.cookie)
	request.Header.Set("HX-Request", "true")
	request.Header.Set(dayFormAccountHeader, page.account(t))
	response, err := page.app.Test(request)
	if err != nil {
		t.Fatalf("render editor: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	found := shownDayInput.FindStringSubmatch(string(body))
	if found == nil {
		t.Fatalf("the day editor carries no shown_day (status %d)", response.StatusCode)
	}
	return html.UnescapeString(found[1])
}

func (page dayShownPage) send(t *testing.T, method string, form url.Values) *http.Response {
	t.Helper()
	form.Set(dayFormAccountField, page.account(t))
	request, _ := http.NewRequest(method, "/api/v1/days/"+page.date, strings.NewReader(form.Encode()))
	request.Header.Set("Cookie", page.cookie)
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := page.app.Test(request)
	if err != nil {
		t.Fatalf("%s day: %v", method, err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func (page dayShownPage) stored(t *testing.T) models.DailyLog {
	t.Helper()
	var rows []models.DailyLog
	if err := page.db.Where("user_id = ?", page.user.ID).Find(&rows).Error; err != nil {
		t.Fatalf("read days: %v", err)
	}
	for _, row := range rows {
		if row.Date.Format("2006-01-02") == page.date {
			return row
		}
	}
	return models.DailyLog{}
}

func (page dayShownPage) change(t *testing.T, column string, value any) {
	t.Helper()
	if err := page.db.Model(&models.DailyLog{}).Where("user_id = ?", page.user.ID).Update(column, value).Error; err != nil {
		t.Fatalf("change %s elsewhere: %v", column, err)
	}
}

func TestAnOutdatedPageCannotUntickADayMarkedAsACycleStartSince(t *testing.T) {
	for name, uncertain := range map[string]bool{"certain": false, "uncertain": true} {
		t.Run(name, func(t *testing.T) {
			page := newDayShownPage(t, "shown-untick-"+name+"@example.com", models.DailyLog{IsPeriod: true})
			untick := url.Values{"is_period": {"false"}, "base_is_period": {"true"}, "shown_day": {page.shown(t)}}
			page.change(t, "cycle_start", true)
			page.change(t, "is_uncertain", uncertain)

			response := page.send(t, http.MethodPatch, untick)
			if response.StatusCode != http.StatusConflict {
				t.Fatalf("status = %d, want 409", response.StatusCode)
			}
			if row := page.stored(t); !row.IsPeriod || !row.CycleStart {
				t.Fatalf("a refused un-tick wrote: period=%v start=%v", row.IsPeriod, row.CycleStart)
			}
			// The answer carries what the page asks next; with it the un-tick goes through.
			untick.Set("shown_day", response.Header.Get(dayShownHeader))
			assertStatusCode(t, page.send(t, http.MethodPatch, untick), http.StatusOK)
			if row := page.stored(t); row.IsPeriod {
				t.Fatalf("the un-tick answering the current question did not save")
			}
		})
	}
}

func TestAnOutdatedPageCannotDeleteOrRewriteANewerDay(t *testing.T) {
	writes := map[string]func(t *testing.T, page dayShownPage, shown string) *http.Response{
		"delete": func(t *testing.T, page dayShownPage, shown string) *http.Response {
			return page.send(t, http.MethodDelete, url.Values{"shown_day": {shown}})
		},
		"full write": func(t *testing.T, page dayShownPage, shown string) *http.Response {
			return page.send(t, http.MethodPut, url.Values{"is_period": {"true"}, "notes": {"first"}, "shown_day": {shown}})
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			page := newDayShownPage(t, "shown-"+strings.ReplaceAll(name, " ", "-")+"@example.com", models.DailyLog{Notes: "first"})
			shown := page.shown(t)
			page.change(t, "notes", "newer note")

			assertStatusCode(t, write(t, page, shown), http.StatusConflict)
			if row := page.stored(t); row.Notes != "newer note" {
				t.Fatalf("notes = %q, want the newer note kept", row.Notes)
			}
			// A page that shows the day as it is may.
			response := write(t, page, page.shown(t))
			if response.StatusCode >= http.StatusBadRequest {
				t.Fatalf("a current page was refused: %d", response.StatusCode)
			}
		})
	}
}

// The dashboard's Undo deletes with what the page was last told it holds: a
// save merged over another device's write must not advance that.
func TestASaveOverAnUnseenChangeDoesNotLetItsPageDeleteTheDay(t *testing.T) {
	page := newDayShownPage(t, "shown-undo@example.com", models.DailyLog{})
	shown := page.shown(t)
	own := page.send(t, http.MethodPatch, url.Values{"mood": {"3"}, "base_mood": {""}, "shown_day": {shown}})
	assertStatusCode(t, own, http.StatusOK)
	next := own.Header.Get(dayShownHeader)
	if next == "" || next == shown {
		t.Fatalf("an accepted save over the shown day must answer a new shown_day, got %q", next)
	}

	page.change(t, "notes", "added elsewhere")
	merged := page.send(t, http.MethodPatch, url.Values{"mood": {"4"}, "base_mood": {"3"}, "shown_day": {next}})
	assertStatusCode(t, merged, http.StatusOK)
	if got := merged.Header.Get(dayShownHeader); got != "" {
		t.Fatalf("a save over an unseen note advanced the page's shown_day to %q", got)
	}
	assertStatusCode(t, page.send(t, http.MethodDelete, url.Values{"shown_day": {next}}), http.StatusConflict)
	if row := page.stored(t); row.Notes != "added elsewhere" {
		t.Fatalf("notes = %q, want the other device's note kept", row.Notes)
	}
}

func TestClearingATemperatureDoesNotDropDetailsAddedSince(t *testing.T) {
	reading := 36.6
	page := newDayShownPage(t, "shown-details@example.com", models.DailyLog{BBT: &reading})
	if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Updates(map[string]any{"track_bbt": true, "track_bbt_details": true}).Error; err != nil {
		t.Fatalf("enable temperature: %v", err)
	}
	clear := url.Values{"bbt": {""}, "base_bbt": {"36.6"}, "shown_day": {page.shown(t)}}
	page.change(t, "new_thermometer", true)

	assertStatusCode(t, page.send(t, http.MethodPatch, clear), http.StatusConflict)
	if row := page.stored(t); row.BBT == nil || !row.NewThermometer {
		t.Fatalf("a refused clear wrote: bbt=%v new thermometer=%v", row.BBT, row.NewThermometer)
	}
}

// The question an un-tick answered named what it would reach then. Days
// auto-filled since, or the stored start moved onto the date, widen it.
func TestAnOutdatedPageCannotUntickOverAWiderReach(t *testing.T) {
	changes := map[string]func(t *testing.T, page dayShownPage){
		"auto-filled days": func(t *testing.T, page dayShownPage) {
			filled := true
			for offset := 1; offset <= 2; offset++ {
				row := models.DailyLog{UserID: page.user.ID, Date: page.day.AddDate(0, 0, offset), IsPeriod: true, Flow: models.FlowNone, AutoFilled: &filled}
				if err := page.db.Create(&row).Error; err != nil {
					t.Fatalf("fill a day elsewhere: %v", err)
				}
			}
		},
		"stored start": func(t *testing.T, page dayShownPage) {
			if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Update("last_period_start", page.day).Error; err != nil {
				t.Fatalf("move the stored start: %v", err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			page := newDayShownPage(t, "shown-reach-"+strings.ReplaceAll(name, " ", "-")+"@example.com", models.DailyLog{IsPeriod: true})
			if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Updates(map[string]any{"auto_period_fill": true, "period_length": 5, "last_period_start": nil}).Error; err != nil {
				t.Fatalf("enable auto-fill: %v", err)
			}
			untick := url.Values{"is_period": {"false"}, "base_is_period": {"true"}, "shown_day": {page.shown(t)}}
			change(t, page)

			response := page.send(t, http.MethodPatch, untick)
			assertStatusCode(t, response, http.StatusConflict)
			if row := page.stored(t); !row.IsPeriod {
				t.Fatalf("a refused un-tick wrote")
			}
			var periodDays int64
			if err := page.db.Model(&models.DailyLog{}).Where("user_id = ? AND is_period = ?", page.user.ID, true).Count(&periodDays).Error; err != nil {
				t.Fatalf("count period days: %v", err)
			}
			if want := map[string]int64{"auto-filled days": 3, "stored start": 1}[name]; periodDays != want {
				t.Fatalf("period days = %d, want %d", periodDays, want)
			}
			untick.Set("shown_day", response.Header.Get(dayShownHeader))
			assertStatusCode(t, page.send(t, http.MethodPatch, untick), http.StatusOK)
		})
	}
}

// A day can be ticked by the stored start alone, with no row. The refusal of
// its un-tick still has to carry the question, or the next one passes unasked.
func TestARefusedUntickOfAStoredStartStillAsks(t *testing.T) {
	page := newDayShownPage(t, "shown-start@example.com", models.DailyLog{IsPeriod: true, Flow: models.FlowLight})
	shown := page.shown(t)

	// Elsewhere the day is deleted, then named the period start in Settings.
	if err := page.db.Where("user_id = ?", page.user.ID).Delete(&models.DailyLog{}).Error; err != nil {
		t.Fatalf("delete the day elsewhere: %v", err)
	}
	if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Update("last_period_start", page.day).Error; err != nil {
		t.Fatalf("store the start: %v", err)
	}
	response := page.send(t, http.MethodPatch, url.Values{"is_period": {"false"}, "base_is_period": {"true"}, "shown_day": {shown}})
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("un-tick from the outdated page: status %d, want 409", response.StatusCode)
	}
	if response.Header.Get(periodOffConfirmHeader) == "" {
		t.Fatal("the refusal carries no question for the next un-tick")
	}
}
