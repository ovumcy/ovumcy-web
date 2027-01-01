package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/net/html"
)

// TestStatsPageBBTOverlayCarriesThePreviousCycleUpToToday pins the page half
// of the previous-cycle overlay: the payload carries the previous cycle's
// readings aligned to the current axis and no further, the table twin gains a
// column with the same readings, the note says it is no forecast, and the
// toggle ships hidden for the script to reveal.
func TestStatsPageBBTOverlayCarriesThePreviousCycleUpToToday(t *testing.T) {
	document := renderStatsBBTOverlayPage(t, services.TemperatureUnitFahrenheit, true)

	chart := htmlElementByID(document, "bbt-chart")
	if chart == nil {
		t.Fatal("expected the BBT chart container")
	}
	var payload struct {
		Labels   []string   `json:"labels"`
		Previous []*float64 `json:"previous"`
	}
	if err := json.Unmarshal([]byte(htmlAttr(chart, "data-chart")), &payload); err != nil {
		t.Fatalf("decode BBT chart payload: %v", err)
	}
	if len(payload.Previous) != len(payload.Labels) || len(payload.Labels) != 9 {
		t.Fatalf("overlay spans %d days for %d labels, want both 9", len(payload.Previous), len(payload.Labels))
	}
	// Previous cycle day 1 is 36.10 °C = 96.98 °F.
	if payload.Previous[0] == nil || *payload.Previous[0] != 96.98 {
		t.Fatalf("overlay day 1 = %v, want 96.98", payload.Previous[0])
	}
	if got := htmlAttr(chart, "data-value-decimals"); got != "2" {
		t.Fatalf("°F data-value-decimals = %q, want 2", got)
	}
	if got := htmlAttr(chart, "aria-describedby"); !strings.Contains(got, "stats-bbt-overlay-note") {
		t.Fatalf("aria-describedby = %q, want the overlay note among the chart's descriptions", got)
	}
	if got := htmlAttr(chart, "data-tick-decimals"); got != "1" {
		t.Fatalf("data-tick-decimals = %q, want 1", got)
	}

	control := htmlElementWithAttr(document, "data-chart-overlay-control")
	if control == nil || !htmlHasAttr(control, "hidden") {
		t.Fatal("expected the overlay toggle to ship hidden until the chart script binds it")
	}
	if toggle := htmlElementWithAttr(control, "data-chart-overlay-toggle"); toggle == nil || htmlAttr(toggle, "data-chart-overlay-toggle") != "bbt-chart" {
		t.Fatal("expected the overlay toggle to name the BBT chart")
	}
	if note := htmlElementWithAttr(document, "data-bbt-overlay-note"); note == nil || !strings.Contains(htmlNodeText(note), "not a forecast") {
		t.Fatal("expected the overlay note to say it is not a forecast for this cycle")
	}

	if htmlElementWithAttr(document, "data-bbt-table-previous-header") == nil {
		t.Fatal("expected a previous-cycle column in the readings table")
	}
	row := htmlFindElement(document, htmlNodeAttrEquals("data-cycle-day", "1"))
	if row == nil {
		t.Fatal("expected a table row for cycle day 1")
	}
	if cell := htmlElementWithAttr(row, "data-bbt-table-previous"); cell == nil || strings.TrimSpace(htmlNodeText(cell)) != "96.98\xc2\xa0°F" {
		t.Fatal("expected the previous-cycle cell for day 1 to read 96.98 °F")
	}
	// Current day 5 is 36.45 °C = 97.61 °F: the hundredth survives.
	row = htmlFindElement(document, htmlNodeAttrEquals("data-cycle-day", "5"))
	if cell := htmlElementWithAttr(row, "data-bbt-table-value"); cell == nil || strings.TrimSpace(htmlNodeText(cell)) != "97.61\xc2\xa0°F" {
		t.Fatal("expected the day 5 reading to keep its hundredth in °F")
	}
}

// TestStatsPageBBTWithoutAPreviousCycleShowsNoOverlayControls keeps the toggle,
// the note and the extra column off a page with nothing to overlay, and the
// Celsius chart at the tenth.
func TestStatsPageBBTWithoutAPreviousCycleShowsNoOverlayControls(t *testing.T) {
	document := renderStatsBBTOverlayPage(t, services.TemperatureUnitCelsius, false)

	chart := htmlElementByID(document, "bbt-chart")
	if chart == nil {
		t.Fatal("expected the BBT chart container")
	}
	if strings.Contains(htmlAttr(chart, "data-chart"), `"previous"`) {
		t.Fatal("expected no overlay in the payload without previous readings")
	}
	if got := htmlAttr(chart, "data-value-decimals"); got != "1" {
		t.Fatalf("°C data-value-decimals = %q, want 1", got)
	}
	for _, attr := range []string{"data-chart-overlay-control", "data-bbt-overlay-note", "data-bbt-table-previous-header", "data-bbt-table-previous"} {
		if htmlElementWithAttr(document, attr) != nil {
			t.Fatalf("expected no %s without a previous cycle to overlay", attr)
		}
	}
}

// TestStatsPageBBTOverlayMarksThePreviousCyclesExcludedReadings pins the
// brackets on the dotted line: a reading the shift check set aside in the
// previous cycle is named to the chart script with its reason, is bracketed in
// the table, and brings the note that explains the brackets, although the
// current cycle has no such reading.
func TestStatsPageBBTOverlayMarksThePreviousCyclesExcludedReadings(t *testing.T) {
	document := renderStatsBBTOverlayPage(t, services.TemperatureUnitCelsius, true, func(logs []models.DailyLog, previousStart time.Time) {
		for index := range logs {
			switch {
			case logs[index].Date.Equal(previousStart.AddDate(0, 0, 2)):
				logs[index].BBT = new(39.40)
			case logs[index].Date.Equal(previousStart.AddDate(0, 0, 3)):
				logs[index].BBTExcluded = true
			}
		}
	})

	chart := htmlElementByID(document, "bbt-chart")
	if chart == nil {
		t.Fatal("expected the BBT chart container")
	}
	var payload struct {
		Excluded         []string   `json:"excluded"`
		Previous         []*float64 `json:"previous"`
		PreviousExcluded []string   `json:"previousExcluded"`
	}
	if err := json.Unmarshal([]byte(htmlAttr(chart, "data-chart")), &payload); err != nil {
		t.Fatalf("decode BBT chart payload: %v", err)
	}
	if len(payload.Previous) != 9 || payload.Previous[2] == nil || *payload.Previous[2] != 39.40 {
		t.Fatalf("previous readings = %v, want nine days with the recorded 39.4 on day 3", payload.Previous)
	}
	want := []string{"", "", "outside the detection range", "excluded by you", "", "", "", "", ""}
	if !slices.Equal(payload.PreviousExcluded, want) {
		t.Fatalf("previousExcluded = %q, want %q", payload.PreviousExcluded, want)
	}
	if payload.Excluded != nil {
		t.Fatalf("excluded = %q, want nothing for a current cycle without one", payload.Excluded)
	}

	for day, reason := range map[string]string{
		"2": "",
		"3": "(outside the detection range)",
		"4": "(excluded by you)",
	} {
		row := htmlFindElement(document, htmlNodeAttrEquals("data-cycle-day", day))
		if row == nil {
			t.Fatalf("expected a table row for cycle day %s", day)
		}
		cell := htmlElementWithAttr(row, "data-bbt-table-previous")
		if cell == nil {
			t.Fatalf("expected a previous-cycle cell on cycle day %s", day)
		}
		if bracketed := strings.HasPrefix(strings.TrimSpace(htmlNodeText(cell)), "["); bracketed != (reason != "") {
			t.Fatalf("cycle day %s reads %q, want brackets only on a reading left out", day, htmlNodeText(cell))
		}
		marker := htmlElementWithAttr(cell, "data-bbt-previous-excluded-reason")
		if (marker != nil) != (reason != "") || (marker != nil && strings.TrimSpace(htmlNodeText(marker)) != reason) {
			t.Fatalf("cycle day %s does not name the reason %q", day, reason)
		}
		if htmlHasAttr(row, "data-bbt-excluded-row") {
			t.Fatalf("cycle day %s is marked excluded for the current cycle, whose reading counts", day)
		}
	}
	if htmlElementWithAttr(document, "data-bbt-excluded-note") == nil {
		t.Fatal("expected the note that explains the brackets")
	}
}

func renderStatsBBTOverlayPage(t *testing.T, unit string, withPrevious bool, edits ...func(logs []models.DailyLog, previousStart time.Time)) *html.Node {
	t.Helper()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "stats-bbt-overlay-"+unit+"@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	now := time.Now().UTC()
	cycleStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -11)
	previousStart := cycleStart.AddDate(0, 0, -28)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"last_period_start": cycleStart,
		"track_bbt":         true,
		"temperature_unit":  unit,
	}).Error; err != nil {
		t.Fatalf("update user settings: %v", err)
	}

	logs := []models.DailyLog{
		{UserID: user.ID, Date: cycleStart.AddDate(0, 0, -84), IsPeriod: true, CycleStart: true},
		{UserID: user.ID, Date: cycleStart.AddDate(0, 0, -56), IsPeriod: true, CycleStart: true},
	}
	if withPrevious {
		// Readings on the previous cycle's first 20 days, 36.10 °C upward.
		for offset := range 20 {
			logs = append(logs, models.DailyLog{UserID: user.ID, Date: previousStart.AddDate(0, 0, offset), IsPeriod: offset == 0, CycleStart: offset == 0, BBT: new(36.10 + float64(offset)/100)})
		}
	} else {
		logs = append(logs, models.DailyLog{UserID: user.ID, Date: previousStart, IsPeriod: true, CycleStart: true})
	}
	readings := map[int]float64{0: 36.30, 1: 36.40, 2: 36.50, 3: 36.35, 4: 36.45, 5: 36.40, 6: 36.70, 7: 36.75, 8: 36.80}
	for offset, reading := range readings {
		logs = append(logs, models.DailyLog{UserID: user.ID, Date: cycleStart.AddDate(0, 0, offset), IsPeriod: offset == 0, CycleStart: offset == 0, BBT: new(reading)})
	}
	for _, edit := range edits {
		edit(logs, previousStart)
	}
	if err := database.Create(&logs).Error; err != nil {
		t.Fatalf("create BBT logs: %v", err)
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
	return mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
}
