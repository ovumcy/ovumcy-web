package api

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Deleting a day takes data its page does not show. The question names the
// kinds, never a value, and a delete that did not name them is refused.

var (
	deleteFormPattern   = regexp.MustCompile(`(?s)<form[^>]*data-day-delete-form.*?</form>`)
	hiddenInputPattern  = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)
	deleteQuestionInput = regexp.MustCompile(`(?s)data-day-delete-nojs-confirm>(.*?)</label>`)
	shownSymptomInput   = regexp.MustCompile(`name="shown_symptom" value="([^"]*)"`)
)

func (page dayShownPage) editor(t *testing.T) string {
	t.Helper()
	request, _ := http.NewRequest(http.MethodGet, "/calendar/day/"+page.date+"?mode=edit", nil)
	request.Header.Set("Cookie", page.cookie)
	request.Header.Set("HX-Request", "true")
	request.Header.Set(dayFormAccountHeader, page.account(t))
	response, err := page.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("render editor: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return string(body)
}

// deleteForm is what the editor's delete form sends without a script, and the
// question it asks there.
func (page dayShownPage) deleteForm(t *testing.T) (url.Values, string) {
	t.Helper()
	form := deleteFormPattern.FindString(page.editor(t))
	if form == "" {
		t.Fatal("the editor has no delete form")
	}
	values := url.Values{}
	for _, input := range hiddenInputPattern.FindAllStringSubmatch(form, -1) {
		values.Set(input[1], html.UnescapeString(input[2]))
	}
	question := html.UnescapeString(strings.TrimSpace(deleteQuestionInput.FindStringSubmatch(form)[1]))
	if !strings.Contains(html.UnescapeString(form), `hx-confirm="`+question+`"`) {
		t.Fatalf("the script's question is not the one without a script: %q", question)
	}
	return values, question
}

func (page dayShownPage) set(t *testing.T, values map[string]any) {
	t.Helper()
	if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Updates(values).Error; err != nil {
		t.Fatalf("change the account: %v", err)
	}
}

// hiddenDayCases are the fields an account can hide, by the kind the question
// names them as.
func hiddenDayCases() map[string]struct {
	kind   string
	row    models.DailyLog
	hide   map[string]any
	label  string
	values []string
} {
	reading, clock := 36.61, 6*60+42
	return map[string]struct {
		kind   string
		row    models.DailyLog
		hide   map[string]any
		label  string
		values []string
	}{
		"note":          {"notes", models.DailyLog{Notes: "secret words"}, map[string]any{"hide_notes_field": true}, "dashboard.notes", []string{"secret words"}},
		"sex":           {"sex_activity", models.DailyLog{SexActivity: models.SexActivityProtected}, map[string]any{"hide_sex_chip": true}, "dashboard.intimacy", []string{"rotected"}},
		"factors":       {"cycle_factors", models.DailyLog{CycleFactorKeys: []string{models.CycleFactorIllness}}, map[string]any{"hide_cycle_factors": true}, "dashboard.cycle_factors", []string{"llness"}},
		"temperature":   {"bbt", models.DailyLog{BBT: &reading}, map[string]any{"track_bbt": false}, "dashboard.bbt", []string{"36.61"}},
		"bbt details":   {"bbt_details", models.DailyLog{BBT: &reading, BBTTimeMinutes: &clock}, map[string]any{"track_bbt": true, "track_bbt_details": false}, "settings.tracking.track_bbt_details", []string{"06:42"}},
		"mucus":         {"cervical_mucus", models.DailyLog{CervicalMucus: models.CervicalMucusCreamy}, map[string]any{"track_cervical_mucus": false}, "dashboard.cervical_mucus", []string{"reamy"}},
		"ovulation kit": {"lh_test", models.DailyLog{LHTest: models.LHTestPositive}, map[string]any{"track_lh_test": false}, "dashboard.lh_test", []string{"ositive"}},
	}
}

func TestDeletingADayNamesWhatItHides(t *testing.T) { assertDeleteNamesHidden(t, false) }

func TestDeletingADayNamesWhatItHidesOnPostgres(t *testing.T) { assertDeleteNamesHidden(t, true) }

func assertDeleteNamesHidden(t *testing.T, postgres bool) {
	page := newClosingPage(t, postgres)
	manager, err := i18n.NewManager(i18n.LangEN)
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	english := manager.Messages("en")
	for name, item := range hiddenDayCases() {
		t.Run(name, func(t *testing.T) {
			page.set(t, map[string]any{
				"hide_notes_field": false, "hide_sex_chip": false, "hide_cycle_factors": false, "track_bbt": true,
				"track_bbt_details": true, "track_cervical_mucus": true, "track_lh_test": true,
			})
			item.row.Mood = 3
			page.reset(t, &item.row, false)
			form, question := page.deleteForm(t)
			if form.Get("delete_hidden") != "" || strings.Contains(question, "hidden in Settings") {
				t.Fatalf("a day that hides nothing asks %q", question)
			}

			// The page that asked nothing about it is refused once the field is hidden.
			page.set(t, item.hide)
			if response := page.send(t, http.MethodDelete, form); response.StatusCode != http.StatusConflict || page.stored(t).ID == 0 {
				t.Fatalf("a delete that named nothing: status %d, row %d", response.StatusCode, page.stored(t).ID)
			}

			form, question = page.deleteForm(t)
			if form.Get("delete_hidden") != item.kind || !strings.Contains(question, translateMessage(english, item.label)) {
				t.Fatalf("kinds %q, question %q", form.Get("delete_hidden"), question)
			}
			for _, value := range item.values {
				if strings.Contains(question, value) {
					t.Fatalf("the question gives the value away: %q", question)
				}
			}
			unnamed := url.Values{"shown_day": form["shown_day"], "delete_hidden": {"other"}}
			if response := page.send(t, http.MethodDelete, unnamed); response.StatusCode != http.StatusConflict || page.stored(t).ID == 0 {
				t.Fatalf("a delete that named another kind: status %d", response.StatusCode)
			}
			// The form as it goes out without a script.
			if response := page.send(t, http.MethodPost, form); response.StatusCode >= 400 || page.stored(t).ID != 0 {
				t.Fatalf("the delete that named it: status %d, row %d", response.StatusCode, page.stored(t).ID)
			}
		})
	}
	t.Run("a caller without a page deletes as before", func(t *testing.T) {
		page.set(t, map[string]any{"hide_notes_field": true})
		page.reset(t, &models.DailyLog{Notes: "words"}, false)
		if response := page.send(t, http.MethodDelete, url.Values{}); response.StatusCode >= 400 || page.stored(t).ID != 0 {
			t.Fatalf("status %d", response.StatusCode)
		}
	})
}

func TestTheDeleteQuestionNamesHiddenDataInEveryLanguage(t *testing.T) {
	manager, err := i18n.NewManager(i18n.LangEN)
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	var kinds []string
	for _, item := range hiddenDayCases() {
		kinds = append(kinds, item.kind)
	}
	slices.Sort(kinds)
	for _, language := range manager.SupportedLanguages() {
		messages := manager.Messages(language)
		sentence := translateMessage(messages, "confirm.delete_entry_hidden")
		if strings.Count(sentence, "%s") != 1 {
			t.Errorf("%s: %q does not take the list", language, sentence)
		}
		labels := strings.Split(hiddenDayKindLabels(messages, kinds), ", ")
		for index, label := range labels {
			if label == "" || strings.Contains(label, ".") {
				t.Errorf("%s: no name for %q", language, kinds[index])
			}
		}
		if len(labels) != len(kinds) {
			t.Errorf("%s: %d names for %d kinds", language, len(labels), len(kinds))
		}
	}
}

func TestASavedDaySendsTheDeleteQuestionOfWhatItHides(t *testing.T) {
	page := newClosingPage(t, false)
	page.set(t, map[string]any{"hide_notes_field": true})
	page.reset(t, &models.DailyLog{Notes: "words"}, false)
	response := page.send(t, http.MethodPatch, url.Values{"mood": {"4"}, "base_mood": {"0"}, "shown_day": {page.shown(t)}})
	question, _ := url.QueryUnescape(response.Header.Get(deleteDayConfirmHeader))
	if response.StatusCode != http.StatusOK || response.Header.Get(deleteDayHiddenHeader) != "notes" || !strings.Contains(question, "hidden in Settings") {
		t.Fatalf("status %d, kinds %q, question %q", response.StatusCode, response.Header.Get(deleteDayHiddenHeader), question)
	}
	if strings.Contains(question, "&#") {
		t.Fatalf("the question carries markup: %q", question)
	}
	page.reset(t, &models.DailyLog{Mood: 3}, false)
	response = page.send(t, http.MethodPatch, url.Values{"mood": {"4"}, "base_mood": {"3"}, "shown_day": {page.shown(t)}})
	if question, _ = url.QueryUnescape(response.Header.Get(deleteDayConfirmHeader)); question == "" || response.Header.Get(deleteDayHiddenHeader) != "" || strings.Contains(question, "hidden in Settings") {
		t.Fatalf("a day that hides nothing: kinds %q, question %q", response.Header.Get(deleteDayHiddenHeader), question)
	}
}

func TestADeleteThatNamedAnotherNumberOfDaysIsRefused(t *testing.T) { assertDeleteReach(t, false) }

func TestADeleteThatNamedAnotherNumberOfDaysIsRefusedOnPostgres(t *testing.T) {
	assertDeleteReach(t, true)
}

func assertDeleteReach(t *testing.T, postgres bool) {
	ticked := newTickPage(t, postgres, "delete-reach@example.com")
	ticked.tick(t, 0)
	page := dayShownPage{app: ticked.app, db: ticked.db, user: ticked.user, cookie: ticked.cookie, day: ticked.today, date: ticked.today.Format("2006-01-02")}
	form, question := page.deleteForm(t)
	if !strings.Contains(question, "removed from 2 earlier days") {
		t.Fatalf("the question does not name two days: %q", question)
	}
	// A note on the day between makes the fill keep both days.
	ticked.send(t, http.MethodPatch, -1, url.Values{"notes": {"kept"}})
	_, before := ticked.stored(t)
	if response := page.send(t, http.MethodDelete, form); response.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", response.StatusCode)
	}
	ticked.requireRows(t, before)
	form, _ = page.deleteForm(t)
	if response := page.send(t, http.MethodDelete, form); response.StatusCode >= 400 || page.stored(t).ID != 0 {
		t.Fatalf("the question asked again: status %d", response.StatusCode)
	}
}

func TestADeleteCountsTheDaysItsOwnOpenTickFilled(t *testing.T) { assertDeleteCountsOwnTick(t, false) }

func TestADeleteCountsTheDaysItsOwnOpenTickFilledOnPostgres(t *testing.T) {
	assertDeleteCountsOwnTick(t, true)
}

// A tick whose answer is lost fills two days its page never heard of. The
// page's delete asked about none, so it takes none, its own save or not.
func assertDeleteCountsOwnTick(t *testing.T, postgres bool) {
	ticked := newTickPage(t, postgres, "delete-own-tick@example.com")
	ticked.send(t, http.MethodPatch, 0, url.Values{"notes": {"seen"}})
	page := dayShownPage{app: ticked.app, db: ticked.db, user: ticked.user, cookie: ticked.cookie, day: ticked.today, date: ticked.today.Format("2006-01-02")}
	form, question := page.deleteForm(t)
	if strings.Contains(question, "earlier day") {
		t.Fatalf("the question names earlier days before the tick: %q", question)
	}
	ticked.send(t, http.MethodPatch, 0, url.Values{"is_period": {"true"}, "base_is_period": {"false"}, "shown_day": {page.shown(t)}, "save_order": {saveOrder(1, 1, 1, 1)}})
	ticked.requireRows(t, "-3 -2 -1 0")

	form.Set("save_order", saveOrder(1, 0, 2, 1))
	if response := page.send(t, http.MethodDelete, form); response.StatusCode != http.StatusConflict {
		t.Fatalf("a delete that counted no filled day: status %d", response.StatusCode)
	}
	ticked.requireRows(t, "-3 -2 -1 0")

	form, question = page.deleteForm(t)
	if !strings.Contains(question, "removed from 2 earlier days") {
		t.Fatalf("the question asked again does not name two days: %q", question)
	}
	form.Set("save_order", saveOrder(1, 0, 3, 3))
	if response := page.send(t, http.MethodDelete, form); response.StatusCode >= http.StatusBadRequest {
		t.Fatalf("the question asked again: status %d", response.StatusCode)
	}
	ticked.requireRows(t, "-3")
}

func TestASymptomRenamedSinceThePageIsNotRecorded(t *testing.T) { assertRenamedSymptom(t, false) }

func TestASymptomRenamedSinceThePageIsNotRecordedOnPostgres(t *testing.T) {
	assertRenamedSymptom(t, true)
}

func assertRenamedSymptom(t *testing.T, postgres bool) {
	page := newClosingPage(t, postgres)
	names := func(t *testing.T) []string {
		t.Helper()
		var shown []string
		for _, input := range shownSymptomInput.FindAllStringSubmatch(page.editor(t), -1) {
			shown = append(shown, input[1])
		}
		if len(shown) < 3 {
			t.Fatalf("the editor names %d symptoms", len(shown))
		}
		return shown
	}
	rename := func(t *testing.T, index int, name string) {
		t.Helper()
		if err := page.db.Model(&models.SymptomType{}).Where("id = ?", page.symptoms[index].ID).Update("name", name).Error; err != nil {
			t.Fatalf("rename: %v", err)
		}
	}
	one, two := page.symptom(0), page.symptom(1)
	for name, item := range map[string]struct {
		stored  []uint
		method  string
		form    url.Values
		renamed int
		status  int
		after   []uint
		want    string
	}{
		"ticked":              {nil, http.MethodPatch, url.Values{"symptom_ids": {one}, "base_symptom_ids": {""}, "notes": {"typed"}, "base_notes": {""}}, 0, 409, nil, ""},
		"taken off":           {[]uint{page.symptoms[0].ID}, http.MethodPatch, url.Values{"symptom_ids": {""}, "base_symptom_ids": {one}}, 0, 409, []uint{page.symptoms[0].ID}, ""},
		"ticked, whole day":   {nil, http.MethodPut, url.Values{"symptom_ids": {one}, "notes": {"typed"}}, 0, 409, nil, ""},
		"another one ticked":  {[]uint{page.symptoms[0].ID}, http.MethodPatch, url.Values{"symptom_ids": {one, two}, "base_symptom_ids": {one}}, 0, 200, []uint{page.symptoms[0].ID, page.symptoms[1].ID}, ""},
		"not touched":         {[]uint{page.symptoms[0].ID}, http.MethodPatch, url.Values{"notes": {"typed"}, "base_notes": {""}}, 0, 200, []uint{page.symptoms[0].ID}, "typed"},
		"ticked, not renamed": {nil, http.MethodPatch, url.Values{"symptom_ids": {two}, "base_symptom_ids": {""}}, 0, 200, []uint{page.symptoms[1].ID}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			rename(t, item.renamed, "one")
			page.reset(t, &models.DailyLog{SymptomIDs: item.stored, Mood: 3}, false)
			item.form.Set("shown_day", page.shown(t))
			item.form["shown_symptom"] = names(t)
			rename(t, item.renamed, "Migraine")
			response := page.send(t, item.method, item.form)
			row := page.stored(t)
			if response.StatusCode != item.status || !slices.Equal(row.SymptomIDs, item.after) || row.Notes != item.want {
				t.Fatalf("status %d, stored %v %q", response.StatusCode, row.SymptomIDs, row.Notes)
			}
			if item.status == http.StatusConflict {
				if body, _ := io.ReadAll(response.Body); !strings.Contains(string(body), "has been renamed since") {
					t.Fatalf("the refusal does not say why: %q", body)
				}
				if named := response.Header.Get(symptomsRenamedHeader); named != page.symptom(item.renamed) {
					t.Fatalf("the refusal names %q, want %q", named, page.symptom(item.renamed))
				}
				// The page that shows the new name writes it.
				item.form.Set("shown_day", page.shown(t))
				item.form["shown_symptom"] = names(t)
				if response := page.send(t, item.method, item.form); response.StatusCode != http.StatusOK {
					t.Fatalf("after reading the new name: status %d", response.StatusCode)
				}
			}
		})
	}
	t.Run("damaged names", func(t *testing.T) {
		page.reset(t, &models.DailyLog{Mood: 3}, false)
		for _, damaged := range [][]string{{one}, {"x." + services.SymptomNameShown("Migraine")}, {fmt.Sprintf("%s.zzz", one)}} {
			response := page.send(t, http.MethodPatch, url.Values{"symptom_ids": {one}, "base_symptom_ids": {""}, "shown_day": {page.shown(t)}, "shown_symptom": damaged})
			if response.StatusCode != http.StatusConflict || len(page.stored(t).SymptomIDs) != 0 {
				t.Fatalf("%q: status %d", damaged, response.StatusCode)
			}
		}
	})
	t.Run("a caller without a page writes as before", func(t *testing.T) {
		page.reset(t, &models.DailyLog{Mood: 3}, false)
		if response := page.send(t, http.MethodPatch, url.Values{"symptom_ids": {one}}); response.StatusCode != http.StatusOK || len(page.stored(t).SymptomIDs) != 1 {
			t.Fatalf("status %d", response.StatusCode)
		}
	})
	t.Run("the refusal names every renamed one and no archived one", func(t *testing.T) {
		three := page.symptom(2)
		page.reset(t, &models.DailyLog{Mood: 3}, false)
		tick := url.Values{"symptom_ids": {one, two, three}, "base_symptom_ids": {""}, "shown_day": {page.shown(t)}, "shown_symptom": names(t)}
		rename(t, 0, "Amber")
		rename(t, 2, "Coral")
		if err := page.db.Model(&models.SymptomType{}).Where("id IN ?", []uint{page.symptoms[1].ID, page.symptoms[2].ID}).Update("archived_at", time.Now().UTC()).Error; err != nil {
			t.Fatalf("archive: %v", err)
		}
		response := page.send(t, http.MethodPatch, tick)
		if named := response.Header.Get(symptomsRenamedHeader); response.StatusCode != http.StatusConflict || named != one+","+three {
			t.Fatalf("status %d, named %q, want %q", response.StatusCode, named, one+","+three)
		}
		tick["symptom_ids"] = []string{two}
		response = page.send(t, http.MethodPatch, tick)
		stored := page.stored(t).SymptomIDs
		if named := response.Header.Get(symptomsRenamedHeader); response.StatusCode != http.StatusOK || named != "" || !slices.Equal(stored, []uint{page.symptoms[1].ID}) {
			t.Fatalf("the archived one alone: status %d, named %q, stored %v", response.StatusCode, named, stored)
		}
	})
}
