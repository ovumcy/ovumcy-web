package api

import (
	"io"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A page is told "Saved" only when everything it asked for was done.

const (
	dayStartAnswerKey = `data-flash-key="daylog.cycle_start_answer_outdated"`
	symptomStaleText  = "This symptom was changed elsewhere"
)

// newCycleStartQuestionPage is today's day form of an owner whose last cycle
// start is 28 days back, so it asks whether a new cycle begins. Today is not a
// period day yet.
func newCycleStartQuestionPage(t *testing.T, postgres bool, email string) dayShownPage {
	t.Helper()
	page := newDayShownPageOn(t, postgres, email, models.DailyLog{Notes: "before"})
	page.setAccount(t, map[string]any{"last_period_start": nil, "auto_period_fill": true})
	page.day = time.Now().UTC().Truncate(24 * time.Hour)
	page.date = page.day.Format("2006-01-02")
	if err := page.db.Model(&models.DailyLog{}).Where("user_id = ?", page.user.ID).Update("date", page.day).Error; err != nil {
		t.Fatalf("move the day to today: %v", err)
	}
	seedCycleStartAnchorForDayEditor(t, page.db, page.user.ID, 28)
	return page
}

func (page dayShownPage) today(t *testing.T) models.DailyLog {
	t.Helper()
	var row models.DailyLog
	if err := page.db.Where("user_id = ? AND date >= ?", page.user.ID, page.day).First(&row).Error; err != nil {
		t.Fatalf("read today: %v", err)
	}
	return row
}

func aCycleStartAnswerIsCarriedOutOrRefused(t *testing.T, postgres bool) {
	answer := func(extra url.Values) url.Values {
		form := url.Values{"is_period": {"true"}, "cycle_start": {"true"}, "notes": {"typed"}}
		for key, values := range extra {
			form[key] = values
		}
		return form
	}
	for name, send := range map[string]struct {
		method string
		page   func(shown string) url.Values
	}{
		"partial write":                 {http.MethodPatch, func(shown string) url.Values { return answer(url.Values{"shown_day": {shown}}) }},
		"partial write with bases only": {http.MethodPatch, func(string) url.Values { return answer(url.Values{"base_notes": {"before"}}) }},
		"whole day":                     {http.MethodPut, func(shown string) url.Values { return answer(url.Values{"shown_day": {shown}}) }},
	} {
		t.Run(name, func(t *testing.T) {
			page := newCycleStartQuestionPage(t, postgres, "answer-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			form := send.page(page.shown(t))
			seedCycleStartAnchorForDayEditor(t, page.db, page.user.ID, 4)

			assertDayRefusal(t, page.send(t, send.method, form), http.StatusConflict, dayStartAnswerKey)
			if row := page.today(t); row.IsPeriod || row.CycleStart || row.Notes != "before" {
				t.Fatalf("a refused write changed the day: %+v", row)
			}

			// A script that sends none of the page's fields: saved, unmarked.
			assertStatusCode(t, page.send(t, send.method, answer(nil)), http.StatusOK)
			if row := page.today(t); !row.IsPeriod || row.CycleStart || row.Notes != "typed" {
				t.Fatalf("a script's write: %+v", row)
			}
		})
	}

	t.Run("the answer that landed before is a success", func(t *testing.T) {
		page := newCycleStartQuestionPage(t, postgres, "answer-twice@example.com")
		form := answer(url.Values{"shown_day": {page.shown(t)}})
		for range 2 {
			assertStatusCode(t, page.send(t, http.MethodPatch, form), http.StatusOK)
			if row := page.today(t); !row.IsPeriod || !row.CycleStart {
				t.Fatalf("the answer was not carried out: %+v", row)
			}
		}
	})
}

func TestACycleStartAnswerIsCarriedOutOrRefused(t *testing.T) {
	aCycleStartAnswerIsCarriedOutOrRefused(t, false)
}

func TestACycleStartAnswerIsCarriedOutOrRefusedOnPostgres(t *testing.T) {
	aCycleStartAnswerIsCarriedOutOrRefused(t, true)
}

// The field is hidden after the request was read and before the write's
// transaction, at the clock reading between the two.
func aFieldHiddenWhileTheSaveRunsIsRefused(t *testing.T, postgres bool) {
	cases := hiddenDayFieldCases()
	whole := map[string]url.Values{
		// A full write states an unticked checkbox by leaving it out.
		"exclusion": {}, "thermometer": {}, "cycle-factors": {},
		"notes": {"notes": {"typed"}},
	}
	for name, test := range cases {
		for _, method := range []string{http.MethodPatch, http.MethodPut} {
			form := url.Values{test.field: test.sent, "base_" + test.field: test.base}
			if method == http.MethodPut {
				var ok bool
				if form, ok = whole[name]; !ok {
					continue
				}
			}
			t.Run(method+" "+name, func(t *testing.T) {
				var handler *Handler
				app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{postgres: postgres, onHandler: func(built *Handler) { handler = built }})
				user := createOnboardingTestUser(t, database, "racing-"+strings.ToLower(method)+"-"+name+"@example.com", "StrongPass1", true)
				day := time.Now().UTC().AddDate(0, 0, -60).Truncate(24 * time.Hour)
				row := hiddenDaySeed()
				row.UserID, row.Date, row.Flow = user.ID, day, models.FlowNone
				if err := database.Create(&row).Error; err != nil {
					t.Fatalf("seed day: %v", err)
				}
				page := dayShownPage{app: app, db: database, user: user, cookie: loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1"), day: day, date: day.Format("2006-01-02")}
				page.setAccount(t, map[string]any{"track_bbt": true, "track_bbt_details": true, "track_cervical_mucus": true, "track_lh_test": true})
				form.Set("shown_day", page.shown(t))
				before := page.stored(t)

				var hidden atomic.Bool
				handler.now = func() time.Time {
					stack := string(debug.Stack())
					writing := strings.Contains(stack, "(*Handler).PatchDay(") || strings.Contains(stack, "(*Handler).UpsertDay(")
					if writing && !strings.Contains(stack, "resolveUpsertDayRequest(") && hidden.CompareAndSwap(false, true) {
						if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(test.hide).Error; err != nil {
							t.Errorf("hide the field: %v", err)
						}
					}
					return time.Now()
				}
				response := page.send(t, method, form)
				if !hidden.Load() {
					t.Fatal("the field was not hidden during the save")
				}
				assertDayRefusal(t, response, http.StatusConflict, dayHiddenFieldKey)
				if after := page.stored(t); !after.UpdatedAt.Equal(before.UpdatedAt) {
					t.Fatal("a refused write touched the day")
				}
			})
		}
	}
}

func TestAFieldHiddenWhileTheSaveRunsIsRefused(t *testing.T) {
	aFieldHiddenWhileTheSaveRunsIsRefused(t, false)
}

func (page dayShownPage) sendSettings(t *testing.T, method string, path string, form url.Values, accept string) (int, string) {
	t.Helper()
	form.Set(dayFormAccountField, page.account(t))
	request, _ := http.NewRequest(method, path, strings.NewReader(form.Encode()))
	request.Header.Set("Cookie", page.cookie)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set(dayFormAccountHeader, page.account(t))
	if accept == "" {
		request.Header.Set("HX-Request", "true")
	} else {
		request.Header.Set("Accept", accept)
	}
	response, err := page.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

func TestAnOldPageDoesNotHideOrShowARenamedSymptom(t *testing.T) {
	page := newDayShownPage(t, "renamed-symptom@example.com", models.DailyLog{})
	symptom := models.SymptomType{UserID: page.user.ID, Name: "Beta", Icon: "🔥", Color: "#FF0000"}
	if err := page.db.Create(&symptom).Error; err != nil {
		t.Fatalf("create symptom: %v", err)
	}
	path := "/api/v1/symptoms/" + strconv.FormatUint(uint64(symptom.ID), 10)
	hidden := func() bool {
		var stored models.SymptomType
		if err := page.db.First(&stored, symptom.ID).Error; err != nil {
			t.Fatalf("read symptom: %v", err)
		}
		return stored.ArchivedAt != nil
	}
	const asJSON = "application/json"
	for _, step := range []struct {
		method, path string
		hides        bool
	}{
		{http.MethodDelete, path, true},
		{http.MethodPost, path + "/restore", false},
	} {
		// The page was rendered while the symptom was called Alpha.
		status, body := page.sendSettings(t, step.method, step.path, url.Values{"base_name": {"Alpha"}}, asJSON)
		if status != http.StatusConflict || !strings.Contains(body, "symptom changed elsewhere") || hidden() == step.hides {
			t.Fatalf("%s from an old page: status %d, hidden %t, body %s", step.method, status, hidden(), body)
		}
		status, body = page.sendSettings(t, step.method, step.path, url.Values{"base_name": {"Alpha"}}, "")
		if status != http.StatusOK || !strings.Contains(body, symptomStaleText) || hidden() == step.hides {
			t.Fatalf("%s from an old htmx page: status %d, hidden %t", step.method, status, hidden())
		}
		// The redrawn card holds the current name, for the edit and for this action.
		if strings.Count(body, `name="base_name" value="Beta"`) != 2 {
			t.Fatalf("%s: the redrawn card does not carry the current name twice", step.method)
		}
		if status, _ = page.sendSettings(t, step.method, step.path, url.Values{"base_name": {"Beta"}}, ""); status != http.StatusOK || hidden() != step.hides {
			t.Fatalf("%s from a current page: status %d, hidden %t", step.method, status, hidden())
		}
	}
	// A caller that names nothing works as before.
	if status, _ := page.sendSettings(t, http.MethodDelete, path, url.Values{}, asJSON); status != http.StatusOK || !hidden() {
		t.Fatalf("hide without a shown name: status %d", status)
	}
}

func anOldPageLeavesANewerZoneAlone(t *testing.T, postgres bool) {
	page := newDayShownPageOn(t, postgres, "old-zone@example.com", models.DailyLog{})
	const path = "/api/v1/users/current/timezone"
	page.setAccount(t, map[string]any{"timezone": "Asia/Tokyo"})
	zone := func() string {
		var stored models.User
		if err := page.db.First(&stored, page.user.ID).Error; err != nil {
			t.Fatalf("read zone: %v", err)
		}
		return stored.Timezone
	}
	for _, step := range []struct {
		name   string
		form   url.Values
		status int
		want   string
	}{
		{"rendered before any zone was stored", url.Values{"timezone": {"Europe/Berlin"}, "base_timezone": {""}}, http.StatusConflict, "Asia/Tokyo"},
		{"rendered with an older zone", url.Values{"timezone": {"Europe/Berlin"}, "base_timezone": {"Europe/Paris"}}, http.StatusConflict, "Asia/Tokyo"},
		{"the stored zone sent again", url.Values{"timezone": {"Asia/Tokyo"}, "base_timezone": {"Europe/Paris"}}, http.StatusOK, "Asia/Tokyo"},
		{"rendered with the stored zone", url.Values{"timezone": {"Europe/Berlin"}, "base_timezone": {"Asia/Tokyo"}}, http.StatusOK, "Europe/Berlin"},
		{"a caller that names none", url.Values{"timezone": {"Europe/Madrid"}}, http.StatusOK, "Europe/Madrid"},
	} {
		status, body := page.sendSettings(t, http.MethodPost, path, step.form, "application/json")
		if status != step.status || zone() != step.want {
			t.Fatalf("%s: status %d, zone %s, want %d and %s; body %s", step.name, status, zone(), step.status, step.want, body)
		}
	}
	for name, none := range map[string]any{"never stored": nil, "cleared": ""} {
		page.setAccount(t, map[string]any{"timezone": none})
		status, body := page.sendSettings(t, http.MethodPost, path, url.Values{"timezone": {"Europe/Berlin"}, "base_timezone": {""}}, "application/json")
		if status != http.StatusOK || zone() != "Europe/Berlin" {
			t.Fatalf("a zone %s: status %d, zone %q; body %s", name, status, zone(), body)
		}
	}
}

func TestAnOldPageLeavesANewerZoneAlone(t *testing.T) { anOldPageLeavesANewerZoneAlone(t, false) }

func TestAnOldPageLeavesANewerZoneAloneOnPostgres(t *testing.T) {
	anOldPageLeavesANewerZoneAlone(t, true)
}
