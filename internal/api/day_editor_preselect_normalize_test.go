package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func checkedRadioValues(rendered, name string) []string {
	var checked []string
	for _, tag := range regexp.MustCompile(`(?s)<input[^>]*name="`+regexp.QuoteMeta(name)+`"[^>]*>`).FindAllString(rendered, -1) {
		if !regexp.MustCompile(`\schecked[\s>]`).MatchString(tag) {
			continue
		}
		if match := regexp.MustCompile(`value="([^"]*)"`).FindStringSubmatch(tag); match != nil {
			checked = append(checked, match[1])
		}
	}
	return checked
}

// The day editors preselect from the normalised value, like the read-only
// summary: a stored ' Protected ' still checks "protected".
func TestDayEditorsPreselectFromTheNormalisedStoredValue(t *testing.T) {
	cases := []struct {
		name                          string
		sex, pregnancy, lh            string
		wantSex, wantPregnancy, wantL string
	}{
		{"padded and mixed case", " Protected ", " Positive ", " NEGATIVE ", "protected", "positive", "negative"},
		{"canonical", "unprotected", "negative", "positive", "unprotected", "negative", "positive"},
	}

	check := func(t *testing.T, rendered string, c struct {
		name                          string
		sex, pregnancy, lh            string
		wantSex, wantPregnancy, wantL string
	}) {
		t.Helper()
		for field, want := range map[string]string{
			"sex_activity":   c.wantSex,
			"pregnancy_test": c.wantPregnancy,
			"lh_test":        c.wantL,
		} {
			got := checkedRadioValues(rendered, field)
			if len(got) != 1 || got[0] != want {
				t.Fatalf("%s: checked %v, want exactly [%s]", field, got, want)
			}
		}
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			app, database := newOnboardingTestApp(t)
			user := createOnboardingTestUser(t, database, "preselect-normalize@example.com", "StrongPass1", true)
			if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("track_lh_test", true).Error; err != nil {
				t.Fatalf("enable LH tracking: %v", err)
			}
			authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

			today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
			for _, day := range []time.Time{today, time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)} {
				if err := database.Create(&models.DailyLog{
					UserID: user.ID, Date: day,
					SexActivity: c.sex, PregnancyTest: c.pregnancy, LHTest: c.lh,
				}).Error; err != nil {
					t.Fatalf("create daily log: %v", err)
				}
			}

			request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17?mode=edit", nil)
			request.Header.Set("Cookie", authCookie)
			response := mustAppResponse(t, app, request)
			assertStatusCode(t, response, http.StatusOK)
			check(t, mustReadBodyString(t, response.Body), c)

			request = httptest.NewRequest(http.MethodGet, "/dashboard", nil)
			request.Header.Set("Cookie", authCookie)
			sendRequestTimezoneForTest(request, testRequestTimezone)
			response = mustAppResponse(t, app, request)
			assertStatusCode(t, response, http.StatusOK)
			check(t, mustReadBodyString(t, response.Body), c)
		})
	}
}
