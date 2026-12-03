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

// statsCycleHistoryPage seeds three completed 28-day cycles: the oldest with a
// standard-rule shift on cycle day 16, an excluded reading, times at 06:00
// except an 08:00 first elevated day and a new thermometer on day 3; the
// middle flat on 19 days (no shift); the newest with three readings.
func statsCycleHistoryPage(t *testing.T, trackBBT bool, details bool) string {
	t.Helper()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "stats-cycle-history@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	current := today.AddDate(0, 0, -5)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"last_period_start": current,
		"track_bbt":         trackBBT,
		"track_bbt_details": details,
	}).Error; err != nil {
		t.Fatalf("update user settings: %v", err)
	}

	oldest, middle, newest := current.AddDate(0, 0, -84), current.AddDate(0, 0, -56), current.AddDate(0, 0, -28)
	reading := func(day time.Time, value float64) models.DailyLog {
		return models.DailyLog{UserID: user.ID, Date: day, BBT: &value}
	}
	logs := []models.DailyLog{
		{UserID: user.ID, Date: oldest, IsPeriod: true, CycleStart: true},
		{UserID: user.ID, Date: middle, IsPeriod: true, CycleStart: true},
		{UserID: user.ID, Date: newest, IsPeriod: true, CycleStart: true},
		{UserID: user.ID, Date: current, IsPeriod: true, CycleStart: true},
	}
	for offset := range 6 {
		logs = append(logs, reading(oldest.AddDate(0, 0, offset+1), 36.20))
	}
	for offset := 15; offset < 18; offset++ {
		logs = append(logs, reading(oldest.AddDate(0, 0, offset), 36.50))
	}
	for index := 4; index < len(logs); index++ {
		minutes := 6 * 60
		if logs[index].Date.Equal(oldest.AddDate(0, 0, 15)) {
			minutes = 8 * 60
		}
		logs[index].BBTTimeMinutes = &minutes
		logs[index].NewThermometer = logs[index].Date.Equal(oldest.AddDate(0, 0, 2))
	}
	excluded := reading(oldest.AddDate(0, 0, 10), 37.00)
	excluded.BBTExcluded = true
	logs = append(logs, excluded)
	for offset := range 19 {
		logs = append(logs, reading(middle.AddDate(0, 0, offset+1), 36.20))
	}
	for offset := range 3 {
		logs = append(logs, reading(newest.AddDate(0, 0, offset+1), 36.20))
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

func cycleHistoryCells(document *html.Node, hook string) []*html.Node {
	return htmlFindElements(document, func(node *html.Node) bool { return htmlHasAttr(node, hook) })
}

// GH #1394 part 1: one row per completed cycle, newest first, describing what
// the readings showed and nothing projected.
func TestStatsPageRendersTheCycleHistoryTable(t *testing.T) {
	document := mustParseHTMLDocument(t, statsCycleHistoryPage(t, true, true))

	section := htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-stats-cycle-history") })
	if section == nil || htmlFindElement(section, func(node *html.Node) bool { return htmlHasAttr(node, "data-cycle-history-table") }) == nil {
		t.Fatal("expected the cycle history section with its table")
	}
	if rows := cycleHistoryCells(section, "data-cycle-history-row"); len(rows) != 3 {
		t.Fatalf("expected three completed cycles, got %d rows", len(rows))
	}

	shifts := cycleHistoryCells(section, "data-cycle-history-shift")
	want := []string{services.CycleHistoryShiftNotAssessable, services.CycleHistoryShiftNone, services.CycleHistoryShiftConfirmed}
	if len(shifts) != len(want) {
		t.Fatalf("expected %d shift cells, got %d", len(want), len(shifts))
	}
	for index, cell := range shifts {
		if got := htmlAttr(cell, "data-cycle-history-shift"); got != want[index] {
			t.Fatalf("row %d: expected shift %q, got %q", index, want[index], got)
		}
	}
	if rule := htmlAttr(shifts[2], "data-cycle-history-rule"); rule != services.BBTShiftRuleStandard || !strings.Contains(htmlNodeText(shifts[2]), "standard rule") {
		t.Fatalf("expected the oldest cycle's standard-rule shift, got %q / %q", rule, htmlNodeText(shifts[2]))
	}

	if cycleHistoryCells(section, "data-cycle-history-luteal-header") == nil {
		t.Fatal("expected the luteal column")
	}
	luteal := cycleHistoryCells(section, "data-cycle-history-luteal")
	if len(luteal) != 3 || !strings.Contains(htmlNodeText(luteal[2]), "13") || strings.Contains(htmlNodeText(luteal[0]), "1") {
		t.Fatalf("expected a 13-day luteal phase on the shifted cycle alone")
	}
	if !strings.Contains(htmlNodeText(section), "Luteal phase (estimate)") {
		t.Fatal("expected the luteal column to carry its estimate qualifier")
	}

	excludedCells := cycleHistoryCells(section, "data-cycle-history-excluded")
	if len(excludedCells) != 3 || htmlAttr(excludedCells[2], "data-cycle-history-excluded") != "1" || htmlAttr(excludedCells[0], "data-cycle-history-excluded") != "0" {
		t.Fatal("expected one excluded reading on the oldest cycle and none on the newest")
	}

	if cycleHistoryCells(section, "data-cycle-history-details-header") == nil || len(cycleHistoryCells(section, "data-cycle-history-details")) != 3 {
		t.Fatal("expected the measurement notes column while the setting is on")
	}
	thermometer := cycleHistoryCells(section, "data-cycle-history-new-thermometer")
	far := cycleHistoryCells(section, "data-cycle-history-far-from-usual")
	if len(thermometer) != 1 || !strings.Contains(htmlNodeText(thermometer[0]), "day 3") || len(far) != 1 || !strings.Contains(htmlNodeText(far[0]), "1 reading far") {
		t.Fatal("expected the oldest cycle to note the day-3 thermometer and one far reading")
	}
	if cycleHistoryCells(section, "data-cycle-history-note") == nil {
		t.Fatal("expected the note explaining the temperature columns")
	}
	if htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-stats-prediction-disclaimer") }) == nil {
		t.Fatal("expected the standing disclaimer on the page")
	}
}

// WEB-591: the history scroller must be keyboard-reachable with a name (Safari
// does not focus scrollers on its own) and must not be the BBT table's
// two-axis max-height box.
func TestStatsCycleHistoryScrollerIsFocusableAndNamed(t *testing.T) {
	document := mustParseHTMLDocument(t, statsCycleHistoryPage(t, true, true))
	table := htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-cycle-history-table") })
	if table == nil {
		t.Fatal("expected the history table")
	}
	var scroller *html.Node
	for node := table.Parent; node != nil; node = node.Parent {
		if htmlHasAttr(node, "data-cycle-history-scroll") {
			scroller = node
			break
		}
	}
	if scroller == nil {
		t.Fatal("expected the table inside a data-cycle-history-scroll wrapper")
	}
	if htmlAttr(scroller, "tabindex") != "0" || htmlAttr(scroller, "role") != "region" || strings.TrimSpace(htmlAttr(scroller, "aria-labelledby")) == "" {
		t.Fatal("expected the scroller to be a focusable, labelled region")
	}
	if strings.Contains(htmlAttr(scroller, "class"), "chart-table-scroll") {
		t.Fatal("expected no vertical max-height scroller on the history table")
	}
	labelID := htmlAttr(scroller, "aria-labelledby")
	label := htmlFindElement(document, func(node *html.Node) bool { return htmlAttr(node, "id") == labelID })
	if label == nil || strings.TrimSpace(htmlNodeText(label)) == "" {
		t.Fatalf("expected aria-labelledby %q to name an element with text", labelID)
	}
	if htmlFindElement(table, func(node *html.Node) bool { return node.Type == html.ElementNode && node.Data == "caption" }) != nil {
		t.Fatal("expected the caption outside the scroller")
	}
}

func TestStatsCycleHistoryDropsTheTemperatureColumnsWithBBTOff(t *testing.T) {
	rendered := statsCycleHistoryPage(t, false, true)
	if !strings.Contains(rendered, "data-cycle-history-row") {
		t.Fatal("expected the history rows to stay with BBT off")
	}
	for _, hook := range []string{"data-cycle-history-shift", "data-cycle-history-luteal", "data-cycle-history-excluded", "data-cycle-history-details", "data-cycle-history-note"} {
		if strings.Contains(rendered, hook) {
			t.Fatalf("expected no %s with BBT off", hook)
		}
	}
}

func TestStatsCycleHistoryNotesNothingWithTheDetailsSettingOff(t *testing.T) {
	rendered := statsCycleHistoryPage(t, true, false)
	if strings.Contains(rendered, "data-cycle-history-details") || strings.Contains(rendered, "data-cycle-history-new-thermometer") {
		t.Fatal("expected no measurement notes while the setting is off")
	}
}
