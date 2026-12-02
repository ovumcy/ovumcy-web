package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/net/html"
)

func statsBBTPanelPage(t *testing.T, bbtOffsets []int) string {
	t.Helper()
	return statsBBTPanelPageWithValues(t, bbtOffsets, []float64{36.30, 36.40, 36.50, 36.35, 36.45, 36.40, 36.70, 36.75, 36.80})
}

// WEB-578: a reading the detector skips is bracketed in the table with its
// reason, the note names the range, and the chart payload carries the column.
func TestStatsPageBracketsAnOutOfRangeReading(t *testing.T) {
	rendered := statsBBTPanelPageWithValues(t, []int{0, 1, 2, 3, 4, 5}, []float64{36.30, 36.40, 38.20, 36.35, 36.45, 36.40})
	document := mustParseHTMLDocument(t, rendered)

	rows := htmlFindElements(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-bbt-excluded-row") })
	if len(rows) != 1 || htmlAttr(rows[0], "data-cycle-day") != "3" {
		t.Fatalf("expected cycle day 3 alone bracketed, got %d rows", len(rows))
	}
	if text := htmlNodeText(rows[0]); !strings.Contains(text, "[38.2\xc2\xa0°C]") {
		t.Fatalf("expected the bracketed value, got %q", text)
	}
	reason := htmlFindElement(rows[0], func(node *html.Node) bool { return htmlHasAttr(node, "data-bbt-excluded-reason") })
	if reason == nil || !strings.Contains(htmlNodeText(reason), "outside the detection range") {
		t.Fatalf("expected the row to name its reason in data-bbt-excluded-reason, got %v", reason != nil)
	}
	note := htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-bbt-excluded-note") })
	if note == nil || !strings.Contains(htmlNodeText(note), "below 35\xc2\xa0°C or above 37.8\xc2\xa0°C") {
		t.Fatalf("expected the note to name the range")
	}
	chart := htmlAttr(htmlElementByID(document, "bbt-chart"), "data-chart")
	if !strings.Contains(chart, `"excluded":["","","outside the detection range","","",""]`) {
		t.Fatalf("expected the payload's excluded column aligned to the labels, got %s", chart)
	}
}

func TestStatsPageWithoutExcludedReadingsCarriesNoBracketNote(t *testing.T) {
	rendered := statsBBTPanelPage(t, []int{0, 1, 2, 3, 4, 5})
	chart := htmlAttr(htmlElementByID(mustParseHTMLDocument(t, rendered), "bbt-chart"), "data-chart")
	if chart == "" || strings.Contains(rendered, "data-bbt-excluded-note") || strings.Contains(rendered, "data-bbt-excluded-row") || strings.Contains(chart, `"excluded"`) {
		t.Fatal("expected no bracket note, row or payload column when every reading was read")
	}
}

// WEB-578: a shift confirmed by an exception says which one; no shift, no line.
func TestStatsPageNamesTheExceptionThatConfirmedTheShift(t *testing.T) {
	rendered := statsBBTPanelPageWithValues(t, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
		[]float64{36.20, 36.20, 36.20, 36.20, 36.20, 36.20, 36.30, 36.30, 36.30, 36.25})
	if !strings.Contains(rendered, `data-bbt-shift-rule="fourth_reading"`) || !strings.Contains(rendered, "fourth-reading exception") {
		t.Fatal("expected the chart to name the fourth-reading exception")
	}

	unconfirmed := statsBBTPanelPageWithValues(t, []int{0, 1, 2, 3, 4, 5, 6, 7, 8},
		[]float64{36.20, 36.20, 36.20, 36.20, 36.20, 36.20, 36.30, 36.30, 36.30})
	if strings.Contains(unconfirmed, "data-bbt-shift-rule") {
		t.Fatal("expected no rule line while the rise is unconfirmed")
	}
}

func statsBBTPanelPageWithValues(t *testing.T, bbtOffsets []int, values []float64) string {
	t.Helper()
	return statsBBTPanelPageWithDetails(t, bbtOffsets, values, nil)
}

// statsBBTPanelPageWithDetails turns the measurement-details setting on when
// details is set, and lets it fill each charted day's details.
func statsBBTPanelPageWithDetails(t *testing.T, bbtOffsets []int, values []float64, details func(offset int, entry *models.DailyLog)) string {
	t.Helper()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "stats-bbt-panel@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	cycleStart := today.AddDate(0, 0, -11)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"last_period_start": cycleStart,
		"track_bbt":         true,
		"track_bbt_details": details != nil,
	}).Error; err != nil {
		t.Fatalf("update user settings: %v", err)
	}
	// Three completed cycles take the page past its empty state and the
	// first-cycle floor that withholds the marker.
	logs := []models.DailyLog{
		{UserID: user.ID, Date: cycleStart.AddDate(0, 0, -84), IsPeriod: true, CycleStart: true},
		{UserID: user.ID, Date: cycleStart.AddDate(0, 0, -56), IsPeriod: true, CycleStart: true},
		{UserID: user.ID, Date: cycleStart.AddDate(0, 0, -28), IsPeriod: true, CycleStart: true},
		{UserID: user.ID, Date: cycleStart, IsPeriod: true, CycleStart: true, BBT: &values[0]},
	}
	if details != nil {
		details(0, &logs[3])
	}
	for _, offset := range bbtOffsets {
		if offset == 0 {
			continue
		}
		entry := models.DailyLog{UserID: user.ID, Date: cycleStart.AddDate(0, 0, offset), BBT: &values[offset]}
		if details != nil {
			details(offset, &entry)
		}
		logs = append(logs, entry)
	}
	if err := database.Create(&logs).Error; err != nil {
		t.Fatalf("create logs: %v", err)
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
	return mustReadBodyString(t, response.Body)
}

// WEB-578 unit 9: a reading an hour or more from the usual time and a new
// thermometer are noted in the table, only while the details setting is on.
func TestStatsPageNotesAReadingFarFromTheUsualTimeAndANewThermometer(t *testing.T) {
	offsets := []int{0, 1, 2, 3, 4, 5}
	values := []float64{36.30, 36.40, 36.50, 36.35, 36.45, 36.40}
	rendered := statsBBTPanelPageWithDetails(t, offsets, values, func(offset int, entry *models.DailyLog) {
		minutes := 360
		if offset == 4 {
			minutes = 480
		}
		entry.BBTTimeMinutes = &minutes
		entry.NewThermometer = offset == 2
	})
	document := mustParseHTMLDocument(t, rendered)

	far := htmlFindElements(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-bbt-far-from-usual") })
	if len(far) != 1 || !strings.Contains(htmlNodeText(far[0]), "08:00") || !strings.Contains(htmlNodeText(far[0]), "06:00") {
		t.Fatalf("expected one far-from-usual note naming 08:00 against 06:00, got %d", len(far))
	}
	marked := htmlFindElements(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-bbt-new-thermometer") })
	if len(marked) != 1 {
		t.Fatalf("expected the new-thermometer marker on one reading, got %d", len(marked))
	}

	plain := statsBBTPanelPageWithValues(t, offsets, values)
	if strings.Contains(plain, "data-bbt-far-from-usual") || strings.Contains(plain, "data-bbt-new-thermometer") {
		t.Fatal("expected no detail notes while the setting is off")
	}
}

func TestStatsPageHintsAtTheReadingsAFewerThanFiveCycleStillNeeds(t *testing.T) {
	rendered := statsBBTPanelPage(t, []int{0, 1, 2})
	document := mustParseHTMLDocument(t, rendered)

	if htmlElementByID(document, "bbt-chart") != nil {
		t.Fatal("expected no chart below five readings")
	}
	hint := htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-stats-bbt-hint") })
	if hint == nil {
		t.Fatal("expected a data-stats-bbt-hint panel below five readings")
	}
	text := htmlNodeText(hint)
	if !strings.Contains(text, "5") || !strings.Contains(text, "3") {
		t.Fatalf("expected the hint to name the required and recorded counts, got %q", text)
	}
}

func TestStatsPageDatesTheMarkerAndFlagsItsTableRow(t *testing.T) {
	rendered := statsBBTPanelPage(t, []int{0, 1, 2, 3, 4, 5, 6, 7, 8})
	document := mustParseHTMLDocument(t, rendered)

	if htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-stats-bbt-hint") }) != nil {
		t.Fatal("expected no hint once the chart is drawn")
	}
	rows := htmlFindElements(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-bbt-marker-row") })
	if len(rows) != 1 {
		t.Fatalf("expected exactly one marked table row, got %d", len(rows))
	}
	summary := htmlNodeText(htmlElementByID(document, "stats-bbt-summary"))
	if !strings.Contains(summary, "Coverline 36.5\xc2\xa0°C") || strings.Contains(summary, "36.50") {
		t.Fatalf("expected the coverline at the table's precision and spacing, got %q", summary)
	}
	if !strings.Contains(summary, "Probable ovulation, ") {
		t.Fatalf("expected the marker to carry its date, got %q", summary)
	}
	if !strings.Contains(rendered, "data-bbt-coverline-hint") {
		t.Fatal("expected the coverline explanation beside a drawn coverline")
	}
	if !strings.Contains(rendered, `data-bbt-shift-rule="standard"`) {
		t.Fatal("expected the chart to name the standard rule for this shift")
	}
	if !strings.Contains(rendered, `aria-describedby="stats-bbt-summary stats-bbt-caption stats-bbt-table-toggle"`) {
		t.Fatal("expected the chart to point at its table toggle")
	}
}
