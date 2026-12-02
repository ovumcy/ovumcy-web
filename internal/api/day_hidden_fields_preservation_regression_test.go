package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestDayAPIPersistsTheOwnersBBTExclusion drives the flag through the JSON
// save and the partial write: a full save stores it beside a reading, a patch
// that does not name it keeps it, a patch naming it changes it, and a day left
// without a reading stores it false whichever write removed the reading.
func TestDayAPIPersistsTheOwnersBBTExclusion(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "day-bbt-excluded@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	const path = "/api/v1/days/2026-03-05"

	steps := []struct {
		method string
		body   string
		want   bool
	}{
		{http.MethodPut, `{"bbt":36.6,"bbt_excluded":true}`, true},
		{http.MethodPatch, `{"notes":"unrelated"}`, true},
		{http.MethodPatch, `{"bbt_excluded":false}`, false},
		{http.MethodPatch, `{"bbt_excluded":true}`, true},
		{http.MethodPatch, `{"bbt":null}`, false},
		{http.MethodPut, `{"bbt_excluded":true}`, false},
	}
	for index, step := range steps {
		status, raw := sendDayRequest(t, app, step.method, path, authCookie, "", step.body)
		if status != http.StatusOK {
			t.Fatalf("step %d %s %s: status %d (%s)", index, step.method, step.body, status, raw)
		}
		day := getDayForTest(t, app, path, authCookie, "")
		if day.ID == 0 {
			t.Fatalf("step %d: the day was not stored", index)
		}
		if day.BBTExcluded != step.want {
			t.Fatalf("step %d %s %s: bbt_excluded = %v, want %v", index, step.method, step.body, day.BBTExcluded, step.want)
		}
	}
}

func TestDashboardFormSavePreservesHiddenOwnerOnlyFields(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "hidden-fields-preserve@example.com", "StrongPass1", true)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"hide_sex_chip":        true,
		"hide_cycle_factors":   true,
		"hide_notes_field":     true,
		"track_bbt":            false,
		"track_cervical_mucus": false,
		"track_lh_test":        false,
	}).Error; err != nil {
		t.Fatalf("configure hidden tracking fields: %v", err)
	}

	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	entry := models.DailyLog{
		UserID:          user.ID,
		Date:            today,
		Mood:            2,
		SexActivity:     models.SexActivityProtected,
		BBT:             new(36.65),
		CervicalMucus:   models.CervicalMucusEggWhite,
		LHTest:          models.LHTestPositive,
		CycleFactorKeys: []string{models.CycleFactorStress},
		Notes:           "keep me",
	}
	if err := database.Create(&entry).Error; err != nil {
		t.Fatalf("create hidden-field log: %v", err)
	}

	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	todayRaw := today.Format("2006-01-02")
	request := httptest.NewRequest(http.MethodPut, "/api/v1/days/"+todayRaw, strings.NewReader("mood=4"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)
	bindDayWriteForTest(t, request, user.ID)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	saved, err := fetchLogByDateForTest(database, user.ID, today, time.UTC)
	if err != nil {
		t.Fatalf("load saved log: %v", err)
	}
	if saved.Mood != 4 {
		t.Fatalf("expected updated mood 4, got %d", saved.Mood)
	}
	if saved.SexActivity != models.SexActivityProtected {
		t.Fatalf("expected hidden sex activity to be preserved, got %q", saved.SexActivity)
	}
	if saved.BBT == nil || *saved.BBT != 36.65 {
		t.Fatalf("expected hidden BBT to be preserved, got %v", saved.BBT)
	}
	if saved.CervicalMucus != models.CervicalMucusEggWhite {
		t.Fatalf("expected hidden cervical mucus to be preserved, got %q", saved.CervicalMucus)
	}
	if saved.LHTest != models.LHTestPositive {
		t.Fatalf("expected hidden LH test to be preserved, got %q", saved.LHTest)
	}
	if len(saved.CycleFactorKeys) != 1 || saved.CycleFactorKeys[0] != models.CycleFactorStress {
		t.Fatalf("expected hidden cycle factors to be preserved, got %#v", saved.CycleFactorKeys)
	}
	if saved.Notes != "keep me" {
		t.Fatalf("expected hidden notes to be preserved, got %q", saved.Notes)
	}
}

// TestDashboardFormSaveClearsEveryTrackedFieldToItsRawStoredZeroValue is the
// complement of TestDashboardFormSavePreservesHiddenOwnerOnlyFields: with every
// field TRACKED (not hidden, so no Preserve* flag applies) and a save that omits
// them, the owner's explicit "nothing here" must reach the raw stored row, not
// just the rendered page or the export payload. export_regressions_test.go
// checks these fields on the export DTO and the preservation test above checks
// the DB only for the hidden/preserved path — neither proves the tracked/cleared
// path ever reaches the raw column, so a clear that only updates the HTML
// response (or a Preserve flag wrongly defaulting true) would ship undetected.
// This reads every field back with fetchLogByDateForTest, the same raw-row
// helper the preservation test uses, so presentation and export stay out of the
// loop entirely.
func TestDashboardFormSaveClearsEveryTrackedFieldToItsRawStoredZeroValue(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "clearable-fields-raw@example.com", "StrongPass1", true)
	// Explicit tracked=true (the zero value already means "not hidden", but
	// state it so a future default flip cannot silently turn this into the
	// preserved path the sibling test already covers).
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"hide_sex_chip":        false,
		"hide_cycle_factors":   false,
		"hide_notes_field":     false,
		"track_bbt":            true,
		"track_cervical_mucus": true,
		"track_lh_test":        true,
	}).Error; err != nil {
		t.Fatalf("configure tracked fields: %v", err)
	}

	symptom := models.SymptomType{UserID: user.ID, Name: "Cramps", Icon: "🩸", Color: "#FF4444", IsBuiltin: true}
	if err := database.Create(&symptom).Error; err != nil {
		t.Fatalf("create symptom: %v", err)
	}

	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	entry := models.DailyLog{
		UserID:          user.ID,
		Date:            today,
		IsPeriod:        false,
		Flow:            models.FlowLight,
		Mood:            3,
		SexActivity:     models.SexActivityProtected,
		BBT:             new(36.65),
		CervicalMucus:   models.CervicalMucusEggWhite,
		PregnancyTest:   models.PregnancyTestPositive,
		LHTest:          models.LHTestPositive,
		CycleFactorKeys: []string{models.CycleFactorStress},
		Notes:           "clear me",
		SymptomIDs:      []uint{symptom.ID},
	}
	if err := database.Create(&entry).Error; err != nil {
		t.Fatalf("create day log to be cleared: %v", err)
	}

	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	todayRaw := today.Format("2006-01-02")
	// The full day form, submitted with every clearable field left at its
	// empty/zero wire value and no Preserve* flag set — the "owner cleared
	// everything" shape, not a partial PATCH.
	form := url.Values{
		"is_period":      {"false"},
		"flow":           {models.FlowNone},
		"mood":           {"0"},
		"sex_activity":   {""},
		"cervical_mucus": {""},
		"pregnancy_test": {models.PregnancyTestNone},
		"lh_test":        {models.LHTestNone},
		"notes":          {""},
	}
	request := httptest.NewRequest(http.MethodPut, "/api/v1/days/"+todayRaw, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)
	bindDayWriteForTest(t, request, user.ID)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	saved, err := fetchLogByDateForTest(database, user.ID, today, time.UTC)
	if err != nil {
		t.Fatalf("load saved log: %v", err)
	}
	if saved.Flow != models.FlowNone {
		t.Fatalf("expected stored flow cleared to %q, got %q", models.FlowNone, saved.Flow)
	}
	if saved.Mood != 0 {
		t.Fatalf("expected stored mood cleared to 0, got %d", saved.Mood)
	}
	if saved.SexActivity != models.SexActivityNone {
		t.Fatalf("expected stored sex activity cleared to %q, got %q", models.SexActivityNone, saved.SexActivity)
	}
	if saved.BBT != nil {
		t.Fatalf("expected stored BBT cleared to nil (not measured), got %v", *saved.BBT)
	}
	if saved.CervicalMucus != models.CervicalMucusNone {
		t.Fatalf("expected stored cervical mucus cleared to %q, got %q", models.CervicalMucusNone, saved.CervicalMucus)
	}
	if saved.PregnancyTest != models.PregnancyTestNone {
		t.Fatalf("expected stored pregnancy test cleared to %q, got %q", models.PregnancyTestNone, saved.PregnancyTest)
	}
	if saved.LHTest != models.LHTestNone {
		t.Fatalf("expected stored LH test cleared to %q, got %q", models.LHTestNone, saved.LHTest)
	}
	if len(saved.CycleFactorKeys) != 0 {
		t.Fatalf("expected stored cycle factors cleared, got %#v", saved.CycleFactorKeys)
	}
	if saved.Notes != "" {
		t.Fatalf("expected stored notes cleared, got %q", saved.Notes)
	}
	if len(saved.SymptomIDs) != 0 {
		t.Fatalf("expected stored symptom IDs cleared, got %#v", saved.SymptomIDs)
	}
}

// TestDayAPIPersistsTheBBTMeasurementDetails drives the time, the site and the
// new-thermometer marker through the JSON save and the partial write: a full
// save stores them beside a reading, a patch that does not name them keeps
// them, a patch naming one changes that one alone, an empty value clears it,
// and a day left without a reading stores none of them.
func TestDayAPIPersistsTheBBTMeasurementDetails(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "day-bbt-details@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	const path = "/api/v1/days/2026-03-05"

	steps := []struct {
		method  string
		body    string
		time    string
		site    string
		newTher bool
	}{
		{http.MethodPut, `{"bbt":36.6,"bbt_time":"06:30","bbt_site":"oral","new_thermometer":true}`, "06:30", "oral", true},
		{http.MethodPatch, `{"notes":"unrelated"}`, "06:30", "oral", true},
		{http.MethodPatch, `{"bbt_time":"23:59","bbt_site":"axillary"}`, "23:59", "axillary", true},
		{http.MethodPatch, `{"new_thermometer":false,"bbt_time":""}`, "", "axillary", false},
		{http.MethodPatch, `{"bbt_site":""}`, "", "", false},
		{http.MethodPatch, `{"bbt_time":"00:00","bbt_site":"rectal","new_thermometer":true}`, "00:00", "rectal", true},
		{http.MethodPatch, `{"bbt":null}`, "", "", false},
		{http.MethodPut, `{"bbt_time":"06:00","bbt_site":"vaginal","new_thermometer":true}`, "", "", false},
	}
	for index, step := range steps {
		status, raw := sendDayRequest(t, app, step.method, path, authCookie, "", step.body)
		if status != http.StatusOK {
			t.Fatalf("step %d %s %s: status %d (%s)", index, step.method, step.body, status, raw)
		}
		day := getDayForTest(t, app, path, authCookie, "")
		if day.ID == 0 {
			t.Fatalf("step %d: the day was not stored", index)
		}
		if day.BBTTime != step.time || day.BBTSite != step.site || day.NewThermometer != step.newTher {
			t.Fatalf("step %d %s %s: details = (%q, %q, %v), want (%q, %q, %v)",
				index, step.method, step.body, day.BBTTime, day.BBTSite, day.NewThermometer, step.time, step.site, step.newTher)
		}
	}
}

// TestDayAPIRefusesAMalformedBBTMeasurementDetail pins the strict spelling: a
// time is HH:MM within one day and a site is one of the four named places. A
// refused write stores nothing, so the row seeded first is read back as it was.
func TestDayAPIRefusesAMalformedBBTMeasurementDetail(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "day-bbt-details-refused@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	const path = "/api/v1/days/2026-03-05"

	if status, raw := sendDayRequest(t, app, http.MethodPut, path, authCookie, "", `{"bbt":36.6,"bbt_time":"06:30","bbt_site":"oral"}`); status != http.StatusOK {
		t.Fatalf("seed: status %d (%s)", status, raw)
	}

	for _, testCase := range []struct {
		method string
		body   string
		reason string
	}{
		// The payload parser refuses a malformed detail before the service
		// sees it, as it does every malformed day field: the envelope names
		// the payload, and the seed above proves the rest of each body parses.
		{http.MethodPut, `{"bbt":36.6,"bbt_time":"24:00"}`, "invalid payload"},
		{http.MethodPut, `{"bbt":36.6,"bbt_time":"6:30"}`, "invalid payload"},
		{http.MethodPatch, `{"bbt_time":"24:00"}`, "invalid payload"},
		{http.MethodPatch, `{"bbt_time":"6:30"}`, "invalid payload"},
		{http.MethodPut, `{"bbt":36.6,"bbt_site":"ear"}`, "invalid payload"},
		{http.MethodPatch, `{"bbt_site":"ear"}`, "invalid payload"},
	} {
		status, raw := sendDayRequest(t, app, testCase.method, path, authCookie, "", testCase.body)
		if status != http.StatusBadRequest {
			t.Fatalf("%s %s: status %d, want 400 (%s)", testCase.method, testCase.body, status, raw)
		}
		if !strings.Contains(string(raw), testCase.reason) {
			t.Fatalf("%s %s: refusal %s does not name %q", testCase.method, testCase.body, raw, testCase.reason)
		}
		day := getDayForTest(t, app, path, authCookie, "")
		if day.BBTTime != "06:30" || day.BBTSite != "oral" {
			t.Fatalf("%s %s: a refused write changed the details to (%q, %q)", testCase.method, testCase.body, day.BBTTime, day.BBTSite)
		}
	}
}

// TestDashboardFormSaveKeepsTheBBTDetailsOnlyWhileTheFormHidesThem: a form
// rendered without the details (the setting off) does not speak for them, so
// a save keeps what is stored; the same form with the setting on shows them,
// and leaving them empty clears them. The second case is the control: without
// it a save that never wrote the details at all would pass the first.
func TestDashboardFormSaveKeepsTheBBTDetailsOnlyWhileTheFormHidesThem(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name     string
		details  bool
		wantTime *int
		wantSite string
		wantNew  bool
	}{
		{name: "details off keeps them", details: false, wantTime: new(390), wantSite: models.BBTSiteOral, wantNew: true},
		{name: "details on clears them", details: true, wantTime: nil, wantSite: models.BBTSiteNone, wantNew: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			app, database := newOnboardingTestApp(t)
			user := createOnboardingTestUser(t, database, "day-bbt-details-form@example.com", "StrongPass1", true)
			if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
				"track_bbt":         true,
				"track_bbt_details": testCase.details,
				"temperature_unit":  services.TemperatureUnitCelsius,
			}).Error; err != nil {
				t.Fatalf("configure tracking: %v", err)
			}
			day, err := services.ParseDayDate("2026-02-10", time.UTC)
			if err != nil {
				t.Fatalf("parse day: %v", err)
			}
			if err := database.Create(&models.DailyLog{
				UserID:         user.ID,
				Date:           day,
				BBT:            new(36.6),
				BBTTimeMinutes: new(390),
				BBTSite:        models.BBTSiteOral,
				NewThermometer: true,
			}).Error; err != nil {
				t.Fatalf("seed day: %v", err)
			}

			cookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
			response := sendDayWriteForConflictTest(t, app, http.MethodPut, cookie, "application/x-www-form-urlencoded", url.Values{"bbt": {"36.7"}}.Encode(), func(request *http.Request) {
				request.Header.Set("HX-Request", "true")
				bindDayWriteForTest(t, request, user.ID)
			})
			assertStatusCode(t, response, http.StatusOK)

			saved, err := fetchLogByDateForTest(database, user.ID, day, time.UTC)
			if err != nil {
				t.Fatalf("load saved log: %v", err)
			}
			if saved.BBT == nil || *saved.BBT != 36.7 {
				t.Fatalf("the reading itself was not saved: %v", saved.BBT)
			}
			gotTime, wantTime := -1, -1
			if saved.BBTTimeMinutes != nil {
				gotTime = *saved.BBTTimeMinutes
			}
			if testCase.wantTime != nil {
				wantTime = *testCase.wantTime
			}
			if gotTime != wantTime || saved.BBTSite != testCase.wantSite || saved.NewThermometer != testCase.wantNew {
				t.Fatalf("stored details = (%d, %q, %v), want (%d, %q, %v)",
					gotTime, saved.BBTSite, saved.NewThermometer, wantTime, testCase.wantSite, testCase.wantNew)
			}
		})
	}
}

// TestPatchDayFormUnticksTheNewThermometerAndClearsTheTime: the day form's
// partial write sends an unticked marker and an emptied time as the field with
// no value and its base; each clears its own column alone and neither answers
// 409, because the base is compared with the stored raw value.
func TestPatchDayFormUnticksTheNewThermometerAndClearsTheTime(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "patch-day-bbt-details-form@example.com", "StrongPass1", true)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"track_bbt":         true,
		"track_bbt_details": true,
	}).Error; err != nil {
		t.Fatalf("track bbt details: %v", err)
	}
	cookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	day, err := services.ParseDayDate("2026-02-10", time.UTC)
	if err != nil {
		t.Fatalf("parse day: %v", err)
	}
	stored := func() models.DailyLog {
		t.Helper()
		entry, err := fetchLogByDateForTest(database, user.ID, day, time.UTC)
		if err != nil {
			t.Fatalf("fetch day: %v", err)
		}
		return entry
	}
	patchForm := func(form url.Values) {
		t.Helper()
		response := sendDayWriteForConflictTest(t, app, http.MethodPatch, cookie, "application/x-www-form-urlencoded", form.Encode(), func(request *http.Request) {
			request.Header.Set("HX-Request", "true")
			bindDayWriteForTest(t, request, user.ID)
		})
		if response.StatusCode != http.StatusOK {
			t.Fatalf("form patch %v: expected 200, got %d", form, response.StatusCode)
		}
	}

	if response := sendDayWriteForConflictTest(t, app, http.MethodPut, cookie, "application/json", `{"bbt":36.6,"bbt_time":"06:30","bbt_site":"oral","new_thermometer":true}`, nil); response.StatusCode != http.StatusOK {
		t.Fatalf("seed: expected 200, got %d", response.StatusCode)
	}

	patchForm(url.Values{"new_thermometer": {""}, "base_new_thermometer": {"true"}})
	if entry := stored(); entry.NewThermometer || entry.BBTTimeMinutes == nil || *entry.BBTTimeMinutes != 390 || entry.BBTSite != models.BBTSiteOral {
		t.Fatalf("an unticked marker stored (%v, %v, %q), want (false, 390, oral)", entry.NewThermometer, entry.BBTTimeMinutes, entry.BBTSite)
	}

	patchForm(url.Values{"bbt_time": {""}, "base_bbt_time": {"06:30"}})
	if entry := stored(); entry.BBTTimeMinutes != nil || entry.BBTSite != models.BBTSiteOral {
		t.Fatalf("an emptied time stored (%v, %q), want (none, oral)", entry.BBTTimeMinutes, entry.BBTSite)
	}
}

// TestDayEditorRendersTheBBTDetailsOnlyWhileTheSettingIsOn pins both editor
// surfaces — the dashboard journal and the calendar day editor — on the
// visibility rule: the details show beside the temperature, so they need the
// temperature tracked AND the details setting on.
func TestDayEditorRendersTheBBTDetailsOnlyWhileTheSettingIsOn(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name     string
		trackBBT bool
		details  bool
		want     bool
	}{
		{name: "both on", trackBBT: true, details: true, want: true},
		{name: "details off", trackBBT: true, details: false, want: false},
		{name: "temperature off", trackBBT: false, details: true, want: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			app, database := newOnboardingTestApp(t)
			user := createOnboardingTestUser(t, database, "day-editor-bbt-details@example.com", "StrongPass1", true)
			if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
				"track_bbt":         testCase.trackBBT,
				"track_bbt_details": testCase.details,
			}).Error; err != nil {
				t.Fatalf("configure tracking: %v", err)
			}
			cookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

			for surface, body := range map[string]string{
				"dashboard":       mustRenderDashboard(t, app, cookie, "en"),
				"calendar editor": fetchPageBody(t, app, "/calendar/day/2026-02-17?mode=edit", cookie),
			} {
				document := mustParseHTMLDocument(t, body)
				block := htmlFindElement(document, htmlNodeHasAttr("data-bbt-details"))
				if (block != nil) != testCase.want {
					t.Fatalf("%s: details block rendered = %v, want %v", surface, block != nil, testCase.want)
				}
				if !testCase.want {
					continue
				}
				for _, name := range []string{"bbt_time", "bbt_site", "new_thermometer"} {
					if htmlFindElement(block, htmlNodeAttrEquals("name", name)) == nil {
						t.Fatalf("%s: the details block carries no %q field", surface, name)
					}
				}
			}
		})
	}
}
