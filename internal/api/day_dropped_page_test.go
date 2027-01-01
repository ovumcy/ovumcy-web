package api

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A page write whose value the save would drop is refused: the parent of a
// dependent value was removed elsewhere, or the field was hidden in Settings
// elsewhere. Each request carries what the older page would post.

const (
	dayConflictKey    = `data-flash-key="daylog.save_conflict"`
	dayHiddenFieldKey = `data-flash-key="daylog.save_field_hidden"`
)

func (page dayShownPage) setAccount(t *testing.T, columns map[string]any) {
	t.Helper()
	if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Updates(columns).Error; err != nil {
		t.Fatalf("change settings elsewhere: %v", err)
	}
}

func assertDayRefusal(t *testing.T, response *http.Response, status int, marker string) {
	t.Helper()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != status || !strings.Contains(string(body), marker) {
		t.Fatalf("status = %d, want %d with %q; body: %s", response.StatusCode, status, marker, body)
	}
}

func trackedDayPage(t *testing.T, postgres bool, email string, row models.DailyLog) dayShownPage {
	t.Helper()
	page := newDayShownPageOn(t, postgres, email, row)
	page.setAccount(t, map[string]any{
		"track_bbt": true, "track_bbt_details": true,
		"track_cervical_mucus": true, "track_lh_test": true,
	})
	return page
}

func aDependentValueWithoutItsParentIsRefused(t *testing.T, postgres bool) {
	reading := 36.6
	period := models.DailyLog{IsPeriod: true, Flow: models.FlowMedium}
	measured := models.DailyLog{BBT: &reading}
	unticked := map[string]any{"is_period": false, "flow": models.FlowNone}
	cleared := map[string]any{"bbt": nil}
	cases := map[string]struct {
		seed    models.DailyLog
		removed map[string]any
		form    url.Values
		noShown bool
	}{
		"flow":             {period, unticked, url.Values{"flow": {"heavy"}, "base_flow": {"medium"}}, false},
		"flow-base-only":   {period, unticked, url.Values{"flow": {"heavy"}, "base_flow": {"medium"}}, true},
		"flow-shown-only":  {period, unticked, url.Values{"flow": {"heavy"}}, false},
		"flow-day-deleted": {period, nil, url.Values{"flow": {"heavy"}, "base_flow": {"medium"}}, false},
		"cycle-start":      {period, unticked, url.Values{"cycle_start": {"true"}}, false},
		"site":             {measured, cleared, url.Values{"bbt_site": {"oral"}, "base_bbt_site": {""}}, false},
		"time":             {measured, cleared, url.Values{"bbt_time": {"07:00"}, "base_bbt_time": {""}}, false},
		"thermometer":      {measured, cleared, url.Values{"new_thermometer": {"true"}, "base_new_thermometer": {""}}, false},
		"exclusion":        {measured, cleared, url.Values{"bbt_excluded": {"true"}, "base_bbt_excluded": {""}}, false},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			page := trackedDayPage(t, postgres, "dropped-"+name+"@example.com", test.seed)
			if !test.noShown {
				test.form.Set("shown_day", page.shown(t))
			}
			if test.removed == nil {
				if err := page.db.Where("user_id = ?", page.user.ID).Delete(&models.DailyLog{}).Error; err != nil {
					t.Fatalf("delete elsewhere: %v", err)
				}
			} else if err := page.db.Model(&models.DailyLog{}).Where("user_id = ?", page.user.ID).Updates(test.removed).Error; err != nil {
				t.Fatalf("remove the parent elsewhere: %v", err)
			}
			before := page.stored(t)

			assertDayRefusal(t, page.send(t, http.MethodPatch, test.form), http.StatusConflict, dayConflictKey)
			if after := page.stored(t); !after.UpdatedAt.Equal(before.UpdatedAt) || after.ID != before.ID {
				t.Fatalf("a refused write touched the day")
			}

			// A script, with neither a base nor shown_day, is served as before.
			test.form.Del("shown_day")
			for key := range test.form {
				if strings.HasPrefix(key, "base_") {
					test.form.Del(key)
				}
			}
			assertStatusCode(t, page.send(t, http.MethodPatch, test.form), http.StatusOK)
		})
	}
}

func TestADependentValueWithoutItsParentIsRefused(t *testing.T) {
	aDependentValueWithoutItsParentIsRefused(t, false)
}

func TestADependentValueWithoutItsParentIsRefusedPostgres(t *testing.T) {
	aDependentValueWithoutItsParentIsRefused(t, true)
}

func thePagesOwnDependentSequencesStaySaved(t *testing.T, postgres bool) {
	reading := 36.6
	cases := map[string]struct {
		seed models.DailyLog
		form url.Values
		want string
	}{
		"untick-with-flow-disabled": {models.DailyLog{IsPeriod: true, Flow: models.FlowMedium},
			url.Values{"is_period": {"false"}, "base_is_period": {"true"}, "flow": {""}, "base_flow": {"medium"}},
			"period=false flow=none bbt=none site= thermometer=false excluded=false"},
		"untick-with-flow-picked": {models.DailyLog{IsPeriod: true, Flow: models.FlowMedium},
			url.Values{"is_period": {"false"}, "base_is_period": {"true"}, "flow": {"heavy"}, "base_flow": {"medium"}},
			"period=false flow=none bbt=none site= thermometer=false excluded=false"},
		"clear-a-detailed-reading": {models.DailyLog{BBT: &reading, BBTSite: "oral", NewThermometer: true, BBTExcluded: true},
			url.Values{"bbt": {""}, "base_bbt": {"36.6"}, "bbt_site": {""}, "base_bbt_site": {"oral"},
				"new_thermometer": {""}, "base_new_thermometer": {"true"}, "bbt_excluded": {""}, "base_bbt_excluded": {"true"}},
			"period=false flow=none bbt=none site= thermometer=false excluded=false"},
		"first-tick-with-flow": {models.DailyLog{},
			url.Values{"is_period": {"true"}, "base_is_period": {"false"}, "flow": {"light"}, "base_flow": {"none"}},
			"period=true flow=light bbt=none site= thermometer=false excluded=false"},
		"detail-beside-a-stored-reading": {models.DailyLog{BBT: &reading},
			url.Values{"bbt_site": {"oral"}, "base_bbt_site": {""}},
			"period=false flow=none bbt=36.60 site=oral thermometer=false excluded=false"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			page := trackedDayPage(t, postgres, "kept-"+name+"@example.com", test.seed)
			test.form.Set("shown_day", page.shown(t))
			assertStatusCode(t, page.send(t, http.MethodPatch, test.form), http.StatusOK)
			if got := dependentFieldsOf(page.stored(t)); got != test.want {
				t.Fatalf("the day holds\n%s\nwant\n%s", got, test.want)
			}
		})
	}
}

// dependentFieldsOf spells the fields of a stored day that depend on another
// one, and the two they depend on.
func dependentFieldsOf(day models.DailyLog) string {
	temperature := "none"
	if day.BBT != nil {
		temperature = fmt.Sprintf("%.2f", *day.BBT)
	}
	return fmt.Sprintf("period=%t flow=%s bbt=%s site=%s thermometer=%t excluded=%t",
		day.IsPeriod, day.Flow, temperature, day.BBTSite, day.NewThermometer, day.BBTExcluded)
}

func TestThePagesOwnDependentSequencesStaySaved(t *testing.T) {
	thePagesOwnDependentSequencesStaySaved(t, false)
}

func TestThePagesOwnDependentSequencesStaySavedPostgres(t *testing.T) {
	thePagesOwnDependentSequencesStaySaved(t, true)
}

type hiddenDayFieldCase struct {
	hide        map[string]any
	field       string
	sent, base  []string
	storedValue []string
}

func hiddenDayFieldCases() map[string]hiddenDayFieldCase {
	noBBT := map[string]any{"track_bbt": false}
	noDetails := map[string]any{"track_bbt_details": false}
	noMucus := map[string]any{"track_cervical_mucus": false}
	return map[string]hiddenDayFieldCase{
		"notes":            {map[string]any{"hide_notes_field": true}, "notes", []string{"typed"}, []string{"kept"}, []string{"kept"}},
		"temperature":      {noBBT, "bbt", []string{"36.9"}, []string{"36.6"}, []string{"36.6"}},
		"exclusion":        {noBBT, "bbt_excluded", []string{""}, []string{"true"}, []string{"true"}},
		"site-without-bbt": {noBBT, "bbt_site", []string{"vaginal"}, []string{"oral"}, []string{"oral"}},
		"time":             {noDetails, "bbt_time", []string{"08:00"}, []string{"07:00"}, []string{"07:00"}},
		"site":             {noDetails, "bbt_site", []string{"vaginal"}, []string{"oral"}, []string{"oral"}},
		"thermometer":      {noDetails, "new_thermometer", []string{""}, []string{"true"}, []string{"true"}},
		"mucus-sensation":  {noMucus, "mucus_sensation", []string{"dry"}, []string{"wet"}, []string{"wet"}},
		"mucus-appearance": {noMucus, "mucus_appearance", []string{"stretchy"}, []string{"creamy"}, []string{"creamy"}},
		"mucus-one-field":  {noMucus, "cervical_mucus", []string{"dry"}, []string{"eggwhite"}, []string{"eggwhite"}},
		"lh-test":          {map[string]any{"track_lh_test": false}, "lh_test", []string{"positive"}, []string{"negative"}, []string{"negative"}},
		"intimacy":         {map[string]any{"hide_sex_chip": true}, "sex_activity", []string{"unprotected"}, []string{"protected"}, []string{"protected"}},
		"cycle-factors":    {map[string]any{"hide_cycle_factors": true}, "cycle_factor_keys", []string{"travel"}, []string{"stress"}, []string{"stress"}},
	}
}

func hiddenDaySeed() models.DailyLog {
	reading, minutes := 36.6, 7*60
	return models.DailyLog{
		Notes: "kept", BBT: &reading, BBTExcluded: true, BBTSite: "oral", BBTTimeMinutes: &minutes, NewThermometer: true,
		MucusSensation: "wet", MucusAppearance: "creamy", CervicalMucus: models.CervicalMucusCreamy,
		LHTest: models.LHTestNegative, SexActivity: models.SexActivityProtected, CycleFactorKeys: []string{"stress"},
	}
}

func aFieldHiddenSinceThePageRenderedIsRefused(t *testing.T, postgres bool) {
	for name, test := range hiddenDayFieldCases() {
		t.Run(name, func(t *testing.T) {
			page := trackedDayPage(t, postgres, "hidden-"+name+"@example.com", hiddenDaySeed())
			shown := page.shown(t)
			page.setAccount(t, test.hide)
			before := page.stored(t)

			patch := url.Values{test.field: test.sent, "base_" + test.field: test.base}
			assertDayRefusal(t, page.send(t, http.MethodPatch, patch), http.StatusConflict, dayHiddenFieldKey)
			// shown_day alone, on either write shape.
			for _, method := range []string{http.MethodPatch, http.MethodPut} {
				form := url.Values{test.field: test.sent, "shown_day": {shown}}
				assertDayRefusal(t, page.send(t, method, form), http.StatusConflict, dayHiddenFieldKey)
			}
			if after := page.stored(t); !after.UpdatedAt.Equal(before.UpdatedAt) {
				t.Fatalf("a refused write touched the day")
			}

			// The stored value sent back is nothing lost.
			same := url.Values{test.field: test.storedValue, "base_" + test.field: test.storedValue, "mood": {"3"}}
			assertStatusCode(t, page.send(t, http.MethodPatch, same), http.StatusOK)
			// A script, with neither a base nor shown_day, is served as before.
			assertStatusCode(t, page.send(t, http.MethodPatch, url.Values{test.field: test.sent}), http.StatusOK)
			if after := page.stored(t); after.Notes != "kept" || after.BBT == nil || after.BBTSite != "oral" || after.Mood != 3 {
				t.Fatalf("the hidden values did not survive: %+v", after)
			}
		})
	}
}

func TestAFieldHiddenSinceThePageRenderedIsRefused(t *testing.T) {
	aFieldHiddenSinceThePageRenderedIsRefused(t, false)
}

func TestAFieldHiddenSinceThePageRenderedIsRefusedPostgres(t *testing.T) {
	aFieldHiddenSinceThePageRenderedIsRefused(t, true)
}

// A page rendered while a field was hidden posts no such field. Once the field is
// shown again, a full write from that page would read as clearing it.
func aFieldShownAgainSinceThePageRenderedIsKept(t *testing.T, postgres bool) {
	for name, test := range hiddenDayFieldCases() {
		t.Run(name, func(t *testing.T) {
			page := trackedDayPage(t, postgres, "reshown-"+name+"@example.com", hiddenDaySeed())
			page.setAccount(t, test.hide)
			shown := page.shown(t)
			again := map[string]any{}
			for column, value := range test.hide {
				again[column] = !value.(bool)
			}
			page.setAccount(t, again)
			before := page.stored(t)

			for _, method := range []string{http.MethodPut, http.MethodDelete} {
				if response := page.send(t, method, url.Values{"mood": {"3"}, "shown_day": {shown}}); response.StatusCode != http.StatusConflict {
					t.Fatalf("%s from the older page: status %d, want 409", method, response.StatusCode)
				}
			}
			if after := page.stored(t); after.ID != before.ID || !after.UpdatedAt.Equal(before.UpdatedAt) {
				t.Fatal("a refused write touched the day")
			}
			// A partial write leaves out what it does not know.
			assertStatusCode(t, page.send(t, http.MethodPatch, url.Values{"mood": {"3"}, "base_mood": {""}, "shown_day": {shown}}), http.StatusOK)
			if after := page.stored(t); after.Notes != "kept" || after.BBT == nil || after.BBTSite != "oral" || after.Mood != 3 {
				t.Fatalf("a partial write lost a value: %+v", after)
			}
		})
	}
}

func TestAFieldShownAgainSinceThePageRenderedIsKept(t *testing.T) {
	aFieldShownAgainSinceThePageRenderedIsKept(t, false)
}

// A page rendered after the fields were hidden posts none of them, and both of
// its write shapes save over a day that still stores their values.
func anUpToDatePageSavesBesideHiddenValues(t *testing.T, postgres bool) {
	page := trackedDayPage(t, postgres, "hidden-current@example.com", hiddenDaySeed())
	names := map[string]bool{}
	for _, test := range hiddenDayFieldCases() {
		page.setAccount(t, test.hide)
		names[test.field] = true
	}
	for _, path := range []string{"/dashboard", "/calendar/day/" + page.date + "?mode=edit"} {
		request, _ := http.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Cookie", page.cookie)
		request.Header.Set("HX-Request", "true")
		request.Header.Set(dayFormAccountHeader, page.account(t))
		response, err := page.app.Test(request)
		if err != nil {
			t.Fatalf("render %s: %v", path, err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if !strings.Contains(string(body), `name="shown_day"`) {
			t.Fatalf("%s rendered no day form (status %d)", path, response.StatusCode)
		}
		for name := range names {
			if strings.Contains(string(body), `name="`+name+`"`) {
				t.Errorf("%s still posts the hidden field %s", path, name)
			}
		}
	}
	patch := url.Values{"mood": {"4"}, "base_mood": {""}, "shown_day": {page.shown(t)}}
	assertStatusCode(t, page.send(t, http.MethodPatch, patch), http.StatusOK)
	put := url.Values{"mood": {"2"}, "shown_day": {page.shown(t)}}
	assertStatusCode(t, page.send(t, http.MethodPut, put), http.StatusOK)
	if after := page.stored(t); after.Notes != "kept" || after.BBT == nil || after.Mood != 2 {
		t.Fatalf("the hidden values did not survive: %+v", after)
	}
}

func TestAnUpToDatePageSavesBesideHiddenValues(t *testing.T) {
	anUpToDatePageSavesBesideHiddenValues(t, false)
}

func TestAnUpToDatePageSavesBesideHiddenValuesPostgres(t *testing.T) {
	anUpToDatePageSavesBesideHiddenValues(t, true)
}

func TestAPageWriteWithAnUnreadableHiddenTemperatureIsRefused(t *testing.T) {
	page := trackedDayPage(t, false, "hidden-unreadable@example.com", hiddenDaySeed())
	page.setAccount(t, map[string]any{"track_bbt": false})
	response := page.send(t, http.MethodPatch, url.Values{"bbt": {"abc"}, "base_bbt": {"36.6"}})
	assertStatusCode(t, response, http.StatusBadRequest)
}
