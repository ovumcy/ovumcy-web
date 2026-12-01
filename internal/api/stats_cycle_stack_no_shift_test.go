package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// WEB-578: the service flags a completed cycle whose dense temperature record
// shows no shift; this pins that the render path carries the flag to exactly
// that row and explains it once.
func TestStatsCycleStackTagsTheCycleWithoutATemperatureShift(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "stats-cycle-stack-no-shift@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	starts := []time.Time{today.AddDate(0, 0, -98), today.AddDate(0, 0, -68), today.AddDate(0, 0, -38), today.AddDate(0, 0, -8)}

	logs := make([]models.DailyLog, 0, 32)
	for _, start := range starts {
		logs = append(logs, models.DailyLog{UserID: user.ID, Date: start, IsPeriod: true, CycleStart: true})
	}
	for offset := 1; offset < 26; offset++ {
		logs = append(logs, models.DailyLog{UserID: user.ID, Date: starts[1].AddDate(0, 0, offset), BBT: new(36.30)})
	}
	if err := database.Create(&logs).Error; err != nil {
		t.Fatalf("seed logs: %v", err)
	}
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"last_period_start": starts[len(starts)-1],
		"track_bbt":         true,
	}).Error; err != nil {
		t.Fatalf("update user: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/stats", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	body := mustReadBodyString(t, response.Body)

	if !strings.Contains(body, "data-stats-cycle-stack") {
		t.Fatal("expected the cycle stack to render for three completed cycles")
	}
	if tags := strings.Count(body, "data-cycle-stack-no-shift>"); tags != 1 {
		t.Fatalf("expected exactly one row tagged as without a shift, got %d", tags)
	}
	if !strings.Contains(body, "data-cycle-stack-no-shift-note") {
		t.Fatal("expected the stack to explain the tag")
	}
	if !strings.Contains(body, "show no confirmed shift") {
		t.Fatal("expected the row summary for assistive tech to state it")
	}
}
