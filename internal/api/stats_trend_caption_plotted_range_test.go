package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestStatsCycleCardStatesOneAverageAndOneRange pins the four places of the
// cycle-length card to one window: the reference line, the legend, the subtitle
// and the summary all read the last six completed cycles, the window the
// prediction uses. The chart still plots up to twelve, so a card whose numbers
// leave a plotted cycle out names how many cycles they cover: without it the
// range "15 to 128" stood under a plotted 365-day cycle (WEB-250), and the
// average of twelve stood beside the average of six (WEB-662).
func TestStatsCycleCardStatesOneAverageAndOneRange(t *testing.T) {
	const nbsp = "\u00a0"
	cases := []struct {
		name string
		// lengths are the completed cycles, oldest first; startedDaysAgo is how
		// long the running cycle has been open.
		lengths        []int
		startedDaysAgo int
		plotted        int
		average        float64
		rangeMin       string
		rangeMax       string
		legend         string
		window         string
		summary        string
	}{
		{
			name:    "six older cycles of 35 days before six of 28",
			lengths: []int{35, 35, 35, 35, 35, 35, 28, 28, 28, 28, 28, 28}, startedDaysAgo: 8,
			plotted: 12, average: 28, rangeMin: "28", rangeMax: "28",
			legend: "28" + nbsp + "d", window: "last 6 cycles",
			summary: "12 completed cycles shown. The last 6 cycles are all 28 d long.",
		},
		{
			name:    "a plotted cycle outside the range of the last six",
			lengths: []int{28, 365, 28, 15, 128, 28, 28, 28, 28}, startedDaysAgo: 8,
			plotted: 9, average: 42.5, rangeMin: "15", rangeMax: "128",
			legend: "42.5" + nbsp + "d", window: "last 6 cycles",
			summary: "9 completed cycles shown. Latest cycle 28 d. Over the last 6 cycles: average 42.5 d, range 15 to 128 d.",
		},
		{
			name:    "every plotted cycle counted",
			lengths: []int{28, 30, 28, 32, 28}, startedDaysAgo: 8,
			plotted: 5, average: 29.2, rangeMin: "28", rangeMax: "32",
			legend:  "29.2" + nbsp + "d",
			summary: "5 completed cycles shown. Latest cycle 28 d. Average 29.2 d. Range 28 to 32 d.",
		},
		{
			// The chart plots a cycle from the day after it ends; the average
			// counts it from the day it ends.
			name:    "a cycle that ended yesterday is counted before it is plotted",
			lengths: []int{28, 28, 34}, startedDaysAgo: 0,
			plotted: 2, average: 30, rangeMin: "28", rangeMax: "34",
			legend: "30" + nbsp + "d", window: "last 3 cycles",
			summary: "2 completed cycles shown. Latest cycle 28 d. Over the last 3 cycles: average 30 d, range 28 to 34 d.",
		},
	}
	for index, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			app, database := newOnboardingTestApp(t)
			user := createOnboardingTestUser(t, database, "stats-cycle-card-"+string(rune('a'+index))+"@example.com", "StrongPass1", true)
			authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

			today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
			currentCycleStart := today.AddDate(0, 0, -testCase.startedDaysAgo)
			starts := make([]time.Time, len(testCase.lengths)+1)
			starts[len(testCase.lengths)] = currentCycleStart
			for cycle := len(testCase.lengths) - 1; cycle >= 0; cycle-- {
				starts[cycle] = starts[cycle+1].AddDate(0, 0, -testCase.lengths[cycle])
			}
			logs := make([]models.DailyLog, 0, len(starts))
			for _, start := range starts {
				logs = append(logs, models.DailyLog{UserID: user.ID, Date: start, IsPeriod: true, CycleStart: true, Flow: models.FlowMedium})
			}
			if err := database.Create(&logs).Error; err != nil {
				t.Fatalf("create period logs: %v", err)
			}
			if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
				"last_period_start": currentCycleStart,
			}).Error; err != nil {
				t.Fatalf("update user settings: %v", err)
			}

			request := httptest.NewRequest(http.MethodGet, "/stats", nil)
			request.Header.Set("Accept-Language", "en")
			request.Header.Set("Cookie", authCookie)
			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("stats request failed: %v", err)
			}
			defer func() { _ = response.Body.Close() }()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("expected status 200, got %d", response.StatusCode)
			}
			document := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))

			chart := htmlElementByID(document, "cycle-chart")
			if chart == nil {
				t.Fatal("expected the cycle-length chart")
			}
			var payload struct {
				Values   []int   `json:"values"`
				Baseline float64 `json:"baseline"`
			}
			if err := json.Unmarshal([]byte(htmlAttr(chart, "data-chart")), &payload); err != nil {
				t.Fatalf("decode cycle chart payload: %v", err)
			}
			if len(payload.Values) != testCase.plotted {
				t.Fatalf("plotted cycles = %v, want %d of them", payload.Values, testCase.plotted)
			}
			if payload.Baseline != testCase.average {
				t.Errorf("reference line = %v, want %v", payload.Baseline, testCase.average)
			}

			legend := htmlElementWithAttr(document, "data-cycle-legend-average")
			if legend == nil || !strings.Contains(htmlNodeText(legend), testCase.legend) {
				t.Errorf("legend %q does not state the average %q", htmlNodeText(legend), testCase.legend)
			}
			subtitle := htmlFindElement(document, htmlNodeAttrEquals("data-stat-card", "cycle-range"))
			if subtitle == nil {
				t.Fatal("expected the card's subtitle")
			}
			if low, high := htmlAttr(subtitle, "data-cycle-range-min"), htmlAttr(subtitle, "data-cycle-range-max"); low != testCase.rangeMin || high != testCase.rangeMax {
				t.Errorf("subtitle range %s..%s, want %s..%s", low, high, testCase.rangeMin, testCase.rangeMax)
			}
			for place, node := range map[string]string{"subtitle": htmlNodeText(subtitle), "legend": htmlNodeText(legend)} {
				if testCase.window == "" && strings.Contains(node, "last ") {
					t.Errorf("%s %q names a window although every plotted cycle counts", place, node)
				}
				if !strings.Contains(node, testCase.window) {
					t.Errorf("%s %q does not say it covers the %s", place, node, testCase.window)
				}
			}

			summaryNode := htmlElementByID(document, "stats-cycle-trend-summary")
			if summaryNode == nil {
				t.Fatal("expected the cycle chart summary node")
			}
			if summary := strings.TrimSpace(htmlNodeText(summaryNode)); summary != testCase.summary {
				t.Errorf("summary = %q, want %q", summary, testCase.summary)
			}
		})
	}
}
