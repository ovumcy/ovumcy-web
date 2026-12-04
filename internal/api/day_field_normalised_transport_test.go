package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A stored day whose flow and BBT site are padded or mixed-case reads
// normalised on the API and preselects in the day editor, and a write naming
// cervical_mucus, pregnancy_test, sex_activity or lh_test with a value outside
// its vocabulary is refused with 400 instead of erasing the stored value — a
// recorded positive pregnancy test among them.
func TestDayFieldsReadNormalisedAndAnInvalidEnumIsRefused(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "normalised-transport@example.com", "StrongPass1", true)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"track_bbt": true, "track_bbt_details": true,
	}).Error; err != nil {
		t.Fatalf("enable BBT details: %v", err)
	}
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	bbt := 36.55
	if err := database.Create(&models.DailyLog{
		UserID: user.ID, Date: day, IsPeriod: true, BBT: &bbt,
		MucusSensation: models.MucusSensationDry, MucusAppearance: models.MucusAppearanceCreamy,
		CervicalMucus: models.CervicalMucusCreamy, PregnancyTest: models.PregnancyTestPositive,
		SexActivity: models.SexActivityProtected, LHTest: models.LHTestPositive,
	}).Error; err != nil {
		t.Fatalf("create day: %v", err)
	}
	if err := database.Exec("UPDATE daily_logs SET flow = ?, bbt_site = ? WHERE user_id = ? AND date = ?", " Medium ", "ORAL ", user.ID, day).Error; err != nil {
		t.Fatalf("pad stored values: %v", err)
	}
	path := "/api/v1/days/2026-02-17"

	status, raw := sendDayRequest(t, app, http.MethodGet, path, authCookie, "", "")
	if status != http.StatusOK {
		t.Fatalf("GET day answered %d: %s", status, raw)
	}
	var read struct {
		Flow    string `json:"flow"`
		BBTSite string `json:"bbt_site"`
	}
	if err := json.Unmarshal(raw, &read); err != nil {
		t.Fatalf("decode day: %v (%s)", err, raw)
	}
	if read.Flow != models.FlowMedium || read.BBTSite != models.BBTSiteOral {
		t.Fatalf("expected flow medium and bbt_site oral, got %q %q", read.Flow, read.BBTSite)
	}

	request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17?mode=edit", nil)
	request.Header.Set("Cookie", authCookie)
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	rendered := mustReadBodyString(t, response.Body)
	if got := checkedRadioValues(rendered, "flow"); len(got) != 1 || got[0] != models.FlowMedium {
		t.Errorf("flow: checked %v, want [medium]", got)
	}
	if !regexp.MustCompile(`<option value="oral"\s+selected`).MatchString(rendered) {
		t.Error("bbt_site: the stored 'ORAL ' does not preselect oral")
	}

	for _, body := range []string{
		`{"cervical_mucus":"foo"}`,
		`{"pregnancy_test":"maybe"}`,
		`{"sex_activity":"x"}`,
		`{"lh_test":"x"}`,
	} {
		status, raw = sendDayRequest(t, app, http.MethodPatch, path, authCookie, "", body)
		if status != http.StatusBadRequest {
			t.Errorf("PATCH %s answered %d, want 400: %s", body, status, raw)
		}
	}
	var kept models.DailyLog
	if err := database.Where("user_id = ? AND date = ?", user.ID, day).First(&kept).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if kept.MucusSensation != models.MucusSensationDry || kept.MucusAppearance != models.MucusAppearanceCreamy ||
		kept.PregnancyTest != models.PregnancyTestPositive || kept.SexActivity != models.SexActivityProtected ||
		kept.LHTest != models.LHTestPositive {
		t.Fatalf("a refused PATCH changed the day: %q %q %q %q %q",
			kept.MucusSensation, kept.MucusAppearance, kept.PregnancyTest, kept.SexActivity, kept.LHTest)
	}
}
