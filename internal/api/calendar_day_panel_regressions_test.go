package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	staticassets "github.com/ovumcy/ovumcy-web/web"
	"golang.org/x/net/html"
	"gorm.io/gorm"
)

func TestCalendarDayPanelReadonlySummaryShowsSavedBBT(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-bbt-summary@example.com", "StrongPass1", true)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"track_bbt":        true,
		"temperature_unit": services.TemperatureUnitCelsius,
	}).Error; err != nil {
		t.Fatalf("enable BBT tracking: %v", err)
	}

	logEntry := models.DailyLog{
		UserID: user.ID,
		Date:   time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC),
		BBT:    new(36.75),
		Notes:  "tracked",
	}
	if err := database.Create(&logEntry).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	rendered := mustReadBodyString(t, response.Body)
	if !strings.Contains(rendered, "BBT") {
		t.Fatalf("expected BBT label in calendar day summary, got %q", rendered)
	}
	if !strings.Contains(rendered, "36.8 °C") {
		t.Fatalf("expected saved BBT value at the stats precision in calendar day summary, got %q", rendered)
	}
}

// TestCalendarDayPanelSummaryPrintsBBTWithTheLanguageSeparator keeps the
// read-only summary on the number format the stats page uses: the decimal comma
// outside en and one decimal, in the account's unit.
func TestCalendarDayPanelSummaryPrintsBBTWithTheLanguageSeparator(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-bbt-ru-f@example.com", "StrongPass1", true)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"track_bbt":        true,
		"temperature_unit": services.TemperatureUnitFahrenheit,
	}).Error; err != nil {
		t.Fatalf("enable BBT tracking: %v", err)
	}
	if err := database.Create(&models.DailyLog{
		UserID: user.ID,
		Date:   time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC),
		BBT:    new(37.0),
		Notes:  "tracked",
	}).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17", nil)
	request.Header.Set("Accept-Language", "ru")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	rendered := mustReadBodyString(t, response.Body)
	if !strings.Contains(rendered, "98,6 °F") {
		t.Fatalf("expected the ru summary to read 98,6 °F, got %q", rendered)
	}
	if strings.Contains(rendered, "98.60 °F") {
		t.Fatalf("the summary still prints the input format: %q", rendered)
	}
}

// TestCalendarDaySummaryNamesTheLoggedMood is the read-back half of the mood
// scale carrying names: a mood read back as a face and a fraction says as
// little as the unnamed picker did. The saved step is displayed with the name
// its key resolves to, and the face stays out of the accessibility tree beside
// it — it decorates a value the text already carries.
func TestCalendarDaySummaryNamesTheLoggedMood(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-mood-summary@example.com", "StrongPass1", true)

	saved := services.DayMoodScale().Highest
	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	if err := database.Create(&models.DailyLog{
		UserID: user.ID,
		Date:   day,
		Flow:   models.FlowNone,
		Mood:   saved,
	}).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	request := httptest.NewRequest(http.MethodGet, "/calendar/day/"+day.Format("2006-01-02"), nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	document := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
	name := htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-mood-name-key")
	})
	if name == nil {
		t.Fatal("expected the day summary to name the logged mood")
	}
	if got, want := htmlAttr(name, "data-mood-name-key"), services.MoodTranslationKey(saved); got != want {
		t.Fatalf("summary name key %q, want %q", got, want)
	}
	rendered := strings.TrimSpace(htmlNodeText(name))
	if rendered == "" || rendered == services.MoodTranslationKey(saved) {
		t.Fatalf("expected a resolved mood name in the summary, got %q", rendered)
	}
}

// mustMatchCalendarTag returns the single opening tag matching pattern, so an
// assertion about one control's attributes cannot be satisfied by a different
// element elsewhere in the page.
func mustMatchCalendarTag(t *testing.T, rendered string, pattern string, subject string) string {
	t.Helper()

	matches := regexp.MustCompile(pattern).FindAllString(rendered, -1)
	if len(matches) != 1 {
		t.Fatalf("expected exactly one %s matching %s, got %d", subject, pattern, len(matches))
	}
	return matches[0]
}

// The calendar screen exists so a day can be edited, so the day panel's edit
// action is the primary and "Today" is compact navigation beside the month
// arrows. Both halves are pinned structurally: the weight each control
// declares plus the button utility that paints it. Inverted (edit on
// btn-secondary, Today on btn-primary) both assertions fail.
func TestCalendarDayPanelEditActionCarriesThePrimaryWeight(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-edit-weight@example.com", "StrongPass1", true)

	if err := database.Create(&models.DailyLog{
		UserID:   user.ID,
		Date:     time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC),
		IsPeriod: true,
		Flow:     models.FlowMedium,
	}).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	rendered := mustReadBodyString(t, response.Body)

	editAction := mustMatchCalendarTag(
		t,
		rendered,
		`<button[^>]*data-day-editor-open="2026-02-17"[^>]*>`,
		"calendar day panel edit action",
	)
	if !strings.Contains(editAction, `data-action-weight="primary"`) {
		t.Fatalf("expected the day panel edit action to declare the primary weight, got %q", editAction)
	}
	if !strings.Contains(editAction, `class="btn-primary"`) {
		t.Fatalf("expected the day panel edit action to carry the primary fill, got %q", editAction)
	}
}

// Opening a day moves focus to the panel's heading (WEB-228), so the heading
// must be focusable from script without joining the Tab order, and the panel
// must be a region it names — in both modes, since Edit and Cancel each swap
// the panel and drop the control that had focus.
func TestCalendarDayPanelIsARegionNamedByAFocusableHeading(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-panel-heading@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	for _, mode := range []string{"", "?mode=edit"} {
		request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17"+mode, nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", authCookie)
		response := mustAppResponse(t, app, request)
		assertStatusCode(t, response, http.StatusOK)
		document := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))

		heading := htmlFindElement(document, htmlNodeHasAttr("data-day-editor-heading"))
		if heading == nil || heading.Data != "h2" {
			t.Fatalf("mode %q: expected the day panel heading to be the h2 carrying data-day-editor-heading", mode)
		}
		if got := htmlAttr(heading, "tabindex"); got != "-1" {
			t.Fatalf("mode %q: heading tabindex = %q, want -1", mode, got)
		}
		headingID := htmlAttr(heading, "id")
		if headingID == "" {
			t.Fatalf("mode %q: the heading needs an id for the region to name it by", mode)
		}
		region := htmlFindElement(document, htmlNodeAttrEquals("aria-labelledby", headingID))
		if region == nil || htmlAttr(region, "role") != "region" || !htmlNodeContains(region, heading) {
			t.Fatalf("mode %q: expected a role=region labelled by %q around the heading", mode, headingID)
		}
	}
}

func TestCalendarTodayControlCarriesTheCompactSecondaryWeight(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-today-weight@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodGet, "/calendar", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	rendered := mustReadBodyString(t, response.Body)

	// Named first so an inverted hierarchy reports the control that took the
	// primary fill, not merely the absence of the navigation hook below.
	if regexp.MustCompile(`<a[^>]*href="/calendar"[^>]*class="btn-primary"`).MatchString(rendered) {
		t.Fatalf("expected no primary-filled month-navigation link on the calendar page")
	}

	todayControl := mustMatchCalendarTag(
		t,
		rendered,
		`<a[^>]*data-calendar-today[^>]*>`,
		"calendar today control",
	)
	if !strings.Contains(todayControl, `data-action-weight="secondary"`) {
		t.Fatalf("expected the today control to declare the secondary weight, got %q", todayControl)
	}
	if !strings.Contains(todayControl, "btn-secondary") || !strings.Contains(todayControl, "btn-compact") {
		t.Fatalf("expected the today control to render as compact secondary navigation, got %q", todayControl)
	}
	if strings.Contains(todayControl, "btn-primary") {
		t.Fatalf("expected the today control to give up the primary fill, got %q", todayControl)
	}
}

// The legend explains the encoding of the cells, so it lives inside the grid
// panel directly under the last day cell — never in a separate card further
// down. Whether it is on screen together with the month at phone and desktop
// sizes is a geometry question the browser suite answers.
func TestCalendarLegendFollowsTheCellsInsideTheSamePanel(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-legend-placement@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodGet, "/calendar", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	document := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
	panel := htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlAttr(node, "id") == "calendar-grid-panel"
	})
	if panel == nil {
		t.Fatalf("expected the calendar grid panel")
	}

	// Document order decides this, not a class: the last of the two hooks the
	// walk meets inside the panel must be the legend.
	hooks := htmlFindElements(panel, func(node *html.Node) bool {
		return node.Type == html.ElementNode &&
			(htmlHasAttr(node, "data-calendar-legend") || htmlHasAttr(node, "data-day"))
	})
	if len(hooks) < 2 || !htmlHasAttr(hooks[0], "data-day") {
		t.Fatalf("expected the grid panel to render the day cells and then the legend, got %d hooks", len(hooks))
	}
	if last := hooks[len(hooks)-1]; !htmlHasAttr(last, "data-calendar-legend") {
		t.Fatalf("expected the legend to follow the last day cell inside the grid panel")
	}
}

func TestCalendarDayPanelEditModeRendersDeleteActionForExistingEntry(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-confirm@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	logEntry := models.DailyLog{
		UserID:   user.ID,
		Date:     time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC),
		IsPeriod: true,
		Flow:     models.FlowMedium,
		Notes:    "entry",
	}
	if err := database.Create(&logEntry).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17?mode=edit", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("calendar day panel request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", response.StatusCode)
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read panel body: %v", err)
	}
	rendered := string(body)

	assertBodyContainsAll(t, rendered,
		bodyStringMatch{fragment: `data-day-delete-form`, message: "expected delete form affordance for existing calendar entry"},
		bodyStringMatch{fragment: `data-day-delete-button`, message: "expected delete button affordance for existing calendar entry"},
	)
}

// TestCalendarDayEditorPregnancyTestRemovalClearsTheSavedResult drives the
// removal end to end on the second day-entry surface: the editor renders the
// same shared control the dashboard journal does, its removal action posts the
// unset value, and the cleared day comes back as absent data rather than as a
// selected segment. Anything less would leave the unset state reachable only
// by deleting the whole day entry.
func TestCalendarDayEditorPregnancyTestRemovalClearsTheSavedResult(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-pregnancy-removal@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	if err := database.Create(&models.DailyLog{
		UserID:        user.ID,
		Date:          day,
		Flow:          models.FlowNone,
		PregnancyTest: models.PregnancyTestPositive,
	}).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	field := pregnancyTestField(t, mustParseHTMLDocument(t, calendarDayEditorMarkup(t, app, authCookie)))
	if got := htmlAttr(field, "data-pregnancy-test-state"); got != "recorded" {
		t.Fatalf("expected the day editor to render the saved result, got state %q", got)
	}
	if !pregnancyTestShowsHook(field, "data-pregnancy-test-remove") {
		t.Fatal("expected the day editor to offer the same removal action as the dashboard journal")
	}

	// What the removal action posts: the same day form, with the unset value.
	form := url.Values{
		"flow":           {models.FlowNone},
		"pregnancy_test": {models.PregnancyTestNone},
	}
	saveRequest := httptest.NewRequest(http.MethodPut, "/api/v1/days/2026-02-17", strings.NewReader(form.Encode()))
	saveRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveRequest.Header.Set("HX-Request", "true")
	saveRequest.Header.Set("Accept-Language", "en")
	saveRequest.Header.Set("Cookie", authCookie)
	bindDayWriteForTest(t, saveRequest, user.ID)

	saveResponse := mustAppResponse(t, app, saveRequest)
	assertStatusCode(t, saveResponse, http.StatusOK)

	var updated models.DailyLog
	if err := database.Where("user_id = ? AND date = ?", user.ID, day).First(&updated).Error; err != nil {
		t.Fatalf("load updated log: %v", err)
	}
	if updated.PregnancyTest != models.PregnancyTestNone {
		t.Fatalf("expected the removal to clear the field, got %q", updated.PregnancyTest)
	}

	cleared := pregnancyTestField(t, mustParseHTMLDocument(t, calendarDayEditorMarkup(t, app, authCookie)))
	if got := htmlAttr(cleared, "data-pregnancy-test-state"); got != "absent" {
		t.Fatalf("expected the cleared day to round-trip as absent data, got state %q", got)
	}
	if !pregnancyTestShowsHook(cleared, "data-pregnancy-test-empty") {
		t.Fatal("expected the cleared day to render the empty state")
	}
	if pregnancyTestShowsHook(cleared, "data-pregnancy-test-remove") {
		t.Fatal("expected no removal action once the result is gone")
	}
}

func calendarDayEditorMarkup(t *testing.T, app *fiber.App, authCookie string) string {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17?mode=edit", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	return mustReadBodyString(t, response.Body)
}

func TestCalendarDayPanelEditModePreservesAndSavesPeriodToggle(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-period-toggle@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	logEntry := models.DailyLog{
		UserID:   user.ID,
		Date:     day,
		IsPeriod: true,
		Flow:     models.FlowLight,
		Notes:    "entry",
	}
	if err := database.Create(&logEntry).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	panelRequest := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17?mode=edit", nil)
	panelRequest.Header.Set("Accept-Language", "en")
	panelRequest.Header.Set("Cookie", authCookie)

	panelResponse, err := app.Test(panelRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("calendar day panel request failed: %v", err)
	}
	defer func() { _ = panelResponse.Body.Close() }()

	if panelResponse.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", panelResponse.StatusCode)
	}

	panelBody, err := io.ReadAll(panelResponse.Body)
	if err != nil {
		t.Fatalf("read panel body: %v", err)
	}
	checkedPattern := regexp.MustCompile(`(?s)name="is_period"[^>]*checked`)
	if !checkedPattern.Match(panelBody) {
		t.Fatalf("expected edit-mode period toggle to stay checked for persisted period log")
	}

	form := url.Values{
		"flow":  {models.FlowNone},
		"notes": {"updated"},
	}
	saveRequest := httptest.NewRequest(http.MethodPut, "/api/v1/days/2026-02-17", strings.NewReader(form.Encode()))
	saveRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveRequest.Header.Set("HX-Request", "true")
	saveRequest.Header.Set("Accept-Language", "en")
	saveRequest.Header.Set("Cookie", authCookie)
	bindDayWriteForTest(t, saveRequest, user.ID)

	saveResponse, err := app.Test(saveRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("save request failed: %v", err)
	}
	defer func() { _ = saveResponse.Body.Close() }()

	if saveResponse.StatusCode != http.StatusOK {
		t.Fatalf("expected save status 200, got %d", saveResponse.StatusCode)
	}

	var updated models.DailyLog
	if err := database.Where("user_id = ? AND date = ?", user.ID, day).First(&updated).Error; err != nil {
		t.Fatalf("load updated log: %v", err)
	}
	if updated.IsPeriod {
		t.Fatalf("expected unchecked edit-mode period toggle to persist as false")
	}
}

// Period day and cycle start are one event for the person logging it, so the
// day editor asks the question inline beside the period toggle instead of
// sending the owner to the separate manual control. The hook must appear
// exactly in the state the cycle-start policy suggests a new cycle in: seeded
// here with an explicit cycle start 28 days back (suggestion state) against a
// second owner whose previous start is 4 days back (not the suggestion state).
func seedCycleStartAnchorForDayEditor(t *testing.T, database *gorm.DB, userID uint, daysBack int) time.Time {
	t.Helper()

	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	if err := database.Create(&models.DailyLog{
		UserID:     userID,
		Date:       today.AddDate(0, 0, -daysBack),
		IsPeriod:   true,
		Flow:       models.FlowMedium,
		CycleStart: true,
	}).Error; err != nil {
		t.Fatalf("seed cycle start anchor: %v", err)
	}
	return today
}

func fetchDayEditorMarkup(t *testing.T, app *fiber.App, authCookie string, day time.Time) string {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, "/calendar/day/"+day.Format("2006-01-02")+"?mode=edit", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", joinCookieHeader(authCookie, timezoneCookieName+"=UTC"))
	request.Header.Set(timezoneHeaderName, "UTC")

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	return mustReadBodyString(t, response.Body)
}

func TestDayEditorAsksTheCycleStartQuestionExactlyInTheSuggestionState(t *testing.T) {
	app, database := newOnboardingTestApp(t)

	asked := createOnboardingTestUser(t, database, "day-editor-cycle-start-question@example.com", "StrongPass1", true)
	today := seedCycleStartAnchorForDayEditor(t, database, asked.ID, 28)
	askedMarkup := fetchDayEditorMarkup(t, app, loginAndExtractAuthCookie(t, app, asked.Email, "StrongPass1"), today)

	if got := strings.Count(askedMarkup, "data-cycle-start-question"); got != 1 {
		t.Fatalf("expected exactly one inline cycle-start question in the suggestion state, got %d", got)
	}
	if !strings.Contains(askedMarkup, `name="cycle_start"`) {
		t.Fatalf("expected the inline question to ride the day form as a cycle_start control")
	}
	if !strings.Contains(askedMarkup, `data-cycle-start-answer="no"`) {
		t.Fatalf("expected the inline question to offer declining as its own control")
	}

	quiet := createOnboardingTestUser(t, database, "day-editor-cycle-start-quiet@example.com", "StrongPass1", true)
	seedCycleStartAnchorForDayEditor(t, database, quiet.ID, 4)
	quietMarkup := fetchDayEditorMarkup(t, app, loginAndExtractAuthCookie(t, app, quiet.Email, "StrongPass1"), today)

	// Positive anchor first: the form itself renders, so the absence below is
	// the policy staying quiet rather than a panel that failed to load.
	if !strings.Contains(quietMarkup, "data-period-toggle") {
		t.Fatalf("expected the day editor form to render for the second owner")
	}
	if strings.Contains(quietMarkup, "data-cycle-start-question") {
		t.Fatalf("expected no inline cycle-start question four days after the previous start")
	}
}

// The answer is carried by the save that records the bleeding, and only by an
// explicit yes: the same form without the field leaves a plain period day.
func TestDayEditorSaveCarriesTheInlineCycleStartAnswer(t *testing.T) {
	app, database := newOnboardingTestApp(t)

	saveDay := func(t *testing.T, email string, form url.Values) models.DailyLog {
		t.Helper()

		user := createOnboardingTestUser(t, database, email, "StrongPass1", true)
		today := seedCycleStartAnchorForDayEditor(t, database, user.ID, 28)
		authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

		request := httptest.NewRequest(http.MethodPut, "/api/v1/days/"+today.Format("2006-01-02"), strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("HX-Request", "true")
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", joinCookieHeader(authCookie, timezoneCookieName+"=UTC"))
		bindDayWriteForTest(t, request, user.ID)
		request.Header.Set(timezoneHeaderName, "UTC")

		response := mustAppResponse(t, app, request)
		assertStatusCode(t, response, http.StatusOK)

		var saved models.DailyLog
		if err := database.Where("user_id = ? AND date = ?", user.ID, today).First(&saved).Error; err != nil {
			t.Fatalf("load saved day: %v", err)
		}
		return saved
	}

	confirmed := saveDay(t, "day-save-cycle-start-yes@example.com", url.Values{
		"is_period":   {"true"},
		"flow":        {models.FlowMedium},
		"cycle_start": {"true"},
	})
	if !confirmed.CycleStart {
		t.Fatalf("expected the confirmed inline answer to mark the saved day as a cycle start")
	}
	if !confirmed.IsPeriod {
		t.Fatalf("expected the confirmed day to stay a period day")
	}

	untouched := saveDay(t, "day-save-cycle-start-untouched@example.com", url.Values{
		"is_period": {"true"},
		"flow":      {models.FlowMedium},
	})
	if untouched.CycleStart {
		t.Fatalf("expected an untouched inline question to write no cycle start")
	}

	declined := saveDay(t, "day-save-cycle-start-no@example.com", url.Values{
		"is_period":   {"true"},
		"flow":        {models.FlowMedium},
		"cycle_start": {"false"},
	})
	if declined.CycleStart {
		t.Fatalf("expected declining to leave a plain period day")
	}
	if !declined.IsPeriod {
		t.Fatalf("expected declining to keep the period day itself")
	}
}

// Delete-day handler regressions for DELETE /api/v1/days/:date. The route
// is wired through handler.OwnerOnly and removes the daily log row for the
// requesting user via service.DeleteDayEntry, which canonicalizes the
// calendar day to the UTC [dayStart, dayStart+24h) window used by writes.
// Coverage targets: auth gate, owner gate, date parsing, persistence,
// HTMX vs non-HTMX response shape, timezone-aware delete.

func TestDeleteDayWithoutAuthCookieReturnsUnauthorized(t *testing.T) {
	app, _ := newOnboardingTestApp(t)

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/2026-02-17", nil)
	request.Header.Set("Accept", "application/json")
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated JSON DELETE, got %d", response.StatusCode)
	}
}

func TestDeleteDayWithInvalidDateReturnsValidationError(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "delete-day-bad-date@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/not-a-date", nil)
	request.Header.Set("Cookie", authCookie)
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid date path param, got %d", response.StatusCode)
	}
}

func TestDeleteDayRemovesPersistedLogAndReturnsNoContent(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "delete-day-ok@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	if err := database.Create(&models.DailyLog{
		UserID:   user.ID,
		Date:     day,
		IsPeriod: true,
		Flow:     models.FlowMedium,
		Notes:    "scheduled for delete",
	}).Error; err != nil {
		t.Fatalf("seed daily log: %v", err)
	}

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/2026-02-17", nil)
	request.Header.Set("Cookie", authCookie)
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on successful delete, got %d", response.StatusCode)
	}

	var rowCount int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ? AND date = ?", user.ID, day).Count(&rowCount).Error; err != nil {
		t.Fatalf("count remaining rows: %v", err)
	}
	if rowCount != 0 {
		t.Fatalf("expected DELETE to remove the row, %d still present", rowCount)
	}
}

// TestDeleteDayWithHTMXReturnsRefreshedDayEditorPartial locks the HTMX
// contract: a calendar-day editor wired through HTMX expects an immediate
// 200 with the refreshed (now empty) day editor partial, plus the
// calendar-day-updated trigger so peer panels re-render. A 204 would force
// the client to hand-roll a refresh request.
func TestDeleteDayWithHTMXReturnsRefreshedDayEditorPartial(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "delete-day-htmx@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	if err := database.Create(&models.DailyLog{
		UserID: user.ID,
		Date:   day,
		Notes:  "to-be-deleted",
	}).Error; err != nil {
		t.Fatalf("seed daily log: %v", err)
	}

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/2026-02-17", nil)
	request.Header.Set("Cookie", authCookie)
	bindDayWriteForTest(t, request, user.ID)
	request.Header.Set("HX-Request", "true")
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 (HTMX partial) on HTMX delete, got %d", response.StatusCode)
	}
	if trigger := response.Header.Get("HX-Trigger"); trigger != "calendar-day-updated" {
		t.Fatalf("expected HX-Trigger calendar-day-updated, got %q", trigger)
	}
}

// TestDeleteDayForCalendarDayWithoutPersistedRowReturnsNoContent locks
// idempotent semantics. A DELETE on a day that has no row must still return
// 204 — the service silently no-ops via DeleteByUserAndDayRange. Without
// this lock a future tightening could surface a 404 and break the
// auto-clear flow the calendar editor depends on.
func TestDeleteDayForCalendarDayWithoutPersistedRowReturnsNoContent(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "delete-day-idempotent@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/2026-02-17", nil)
	request.Header.Set("Cookie", authCookie)
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for idempotent DELETE on empty day, got %d", response.StatusCode)
	}
}

// TestDeleteDayDoesNotRemoveAnotherOwnersRow locks the owner-scoping
// invariant for the day-delete code path. Two owner accounts each hold a
// log on the same calendar day; when owner B sends DELETE for that day,
// only owner B's row may go — owner A's row must survive. The service
// scopes by user_id; this test catches any future scope drift that would
// turn the route into a cross-account delete vector.
func TestDeleteDayDoesNotRemoveAnotherOwnersRow(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	ownerA := createOnboardingTestUser(t, database, "delete-day-owner-a@example.com", "StrongPass1", true)
	ownerB := createOnboardingTestUser(t, database, "delete-day-owner-b@example.com", "StrongPass1", true)

	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	for _, ownerID := range []uint{ownerA.ID, ownerB.ID} {
		if err := database.Create(&models.DailyLog{
			UserID:   ownerID,
			Date:     day,
			IsPeriod: true,
			Flow:     models.FlowMedium,
		}).Error; err != nil {
			t.Fatalf("seed daily log for owner %d: %v", ownerID, err)
		}
	}

	authCookieB := loginAndExtractAuthCookie(t, app, ownerB.Email, "StrongPass1")
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/2026-02-17", nil)
	request.Header.Set("Cookie", authCookieB)
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on owner B's DELETE, got %d", response.StatusCode)
	}

	var ownerARowCount int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ? AND date = ?", ownerA.ID, day).Count(&ownerARowCount).Error; err != nil {
		t.Fatalf("count owner A rows: %v", err)
	}
	if ownerARowCount != 1 {
		t.Fatalf("owner B's DELETE leaked across owners: expected owner A row intact, got count=%d", ownerARowCount)
	}

	var ownerBRowCount int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ? AND date = ?", ownerB.ID, day).Count(&ownerBRowCount).Error; err != nil {
		t.Fatalf("count owner B rows: %v", err)
	}
	if ownerBRowCount != 0 {
		t.Fatalf("expected owner B's row to be removed, got count=%d", ownerBRowCount)
	}
}

// TestDeleteDayMissingCSRFRejectedByMiddleware closes the security.md
// invariant for the day-delete route: every state-mutating /api/v1/* endpoint
// MUST have a CSRF regression with real middleware enabled, confirming 403
// when the csrf_token form field is missing. The other DeleteDay regressions
// run on a no-CSRF app and only cover handler behavior.
func TestDeleteDayMissingCSRFRejectedByMiddleware(t *testing.T) {
	app, database := newOnboardingTestAppWithCSRF(t)
	user := createOnboardingTestUser(t, database, "delete-day-csrf@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookieWithCSRF(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/2026-02-17", strings.NewReader(url.Values{}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", authCookie)

	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("expected csrf middleware status 403 for DELETE /api/v1/days/:date without csrf_token, got %d", response.StatusCode)
	}
}

// TestDeleteDayInUTCMinusTimezoneRemovesCanonicalRow is the timezone parity
// counterpart of issue #64 for the delete path. The on-disk row sits at
// UTC-midnight; a DELETE request from a UTC-minus locale must still resolve
// to that row via DayRange's local-calendar-day projection. If the bounds
// drift back a day in UTC-minus zones, the row would survive and the user
// would see a stale entry on the next render.
func TestDeleteDayInUTCMinusTimezoneRemovesCanonicalRow(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "delete-day-tz-minus@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	day := time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC)
	if err := database.Create(&models.DailyLog{
		UserID:   user.ID,
		Date:     day,
		IsPeriod: true,
		Flow:     models.FlowMedium,
	}).Error; err != nil {
		t.Fatalf("seed daily log: %v", err)
	}

	request := httptest.NewRequest(http.MethodDelete, "/api/v1/days/2026-02-17", nil)
	request.Header.Set("Cookie", joinCookieHeader(authCookie, timezoneCookieName+"=America/Toronto"))
	request.Header.Set(timezoneHeaderName, "America/Toronto")
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on TZ-minus delete, got %d", response.StatusCode)
	}

	var rowCount int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ? AND date = ?", user.ID, day).Count(&rowCount).Error; err != nil {
		t.Fatalf("count remaining rows: %v", err)
	}
	if rowCount != 0 {
		t.Fatalf("expected TZ-minus DELETE to remove the row, %d still present", rowCount)
	}
}

func calendarUTCPage(t *testing.T, app *fiber.App, authCookie string, path string) *html.Node {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", joinCookieHeader(authCookie, timezoneCookieName+"=UTC"))
	request.Header.Set(timezoneHeaderName, "UTC")
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	return mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
}

// "Sun, Oct 5" is ambiguous once the owner reaches a day in another year, and
// a year on every day of this one is noise.
func TestDayPanelHeadingNamesTheYearOnlyForADayOutsideTheCurrentYear(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-heading-year@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	lastYear := time.Date(today.Year()-1, time.January, 15, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		day      time.Time
		wantYear bool
	}{
		{day: lastYear, wantYear: true},
		{day: today, wantYear: false},
	} {
		for _, mode := range []string{"", "?mode=edit"} {
			path := "/calendar/day/" + tc.day.Format("2006-01-02") + mode
			heading := htmlFindElement(calendarUTCPage(t, app, authCookie, path), htmlNodeHasAttr("data-day-editor-heading"))
			if heading == nil {
				t.Fatalf("%s: no day panel heading", path)
			}
			year := strconv.Itoa(tc.day.Year())
			if got := strings.Contains(htmlNodeText(heading), year); got != tc.wantYear {
				t.Fatalf("%s: heading %q names the year %s = %v, want %v", path, htmlNodeText(heading), year, got, tc.wantYear)
			}
		}
	}
}

func calendarMonthNavLinks(t *testing.T, document *html.Node) (prev *url.URL, next *url.URL, today *url.URL) {
	t.Helper()

	nav := htmlFindElement(document, htmlNodeHasAttr("data-calendar-month-nav"))
	if nav == nil {
		t.Fatal("no month navigation on the calendar page")
	}
	links := htmlFindElements(nav, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "a"
	})
	// Today leads the row; the two month steps follow it in reading order.
	if len(links) != 3 || !htmlHasAttr(links[0], "data-calendar-today") {
		t.Fatalf("expected Today, then Prev and Next links, got %d links", len(links))
	}
	parse := func(node *html.Node) *url.URL {
		parsed, err := url.Parse(htmlAttr(node, "href"))
		if err != nil {
			t.Fatalf("month link href %q: %v", htmlAttr(node, "href"), err)
		}
		return parsed
	}
	return parse(links[1]), parse(links[2]), parse(links[0])
}

// Stepping a month keeps the open day; Today still means today.
func TestCalendarMonthNavigationCarriesTheSelectedDay(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-nav-day@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	today := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	month := today.Format("2006-01")
	selected := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")

	prev, next, todayLink := calendarMonthNavLinks(t, calendarUTCPage(t, app, authCookie, "/calendar?month="+month+"&day="+selected))
	for name, link := range map[string]*url.URL{"prev": prev, "next": next} {
		stepped := link.Query().Get("month")
		if link.Path != "/calendar" || stepped == "" || stepped == month {
			t.Fatalf("%s link %q does not step the month", name, link)
		}
		if got := link.Query().Get("day"); got != selected {
			t.Fatalf("%s link %q carries day=%q, want %q", name, link, got, selected)
		}
	}
	if todayLink.String() != "/calendar" {
		t.Fatalf("Today link %q, want /calendar", todayLink)
	}

	prev, next, _ = calendarMonthNavLinks(t, calendarUTCPage(t, app, authCookie, "/calendar?month="+month))
	for name, link := range map[string]*url.URL{"prev": prev, "next": next} {
		if link.Query().Has("day") {
			t.Fatalf("%s link %q carries a day although none is selected", name, link)
		}
	}
}

// A 300-character unbroken note or a 40-character symptom name wraps inside
// the panel. The two calendar columns are grid items, whose automatic minimum
// is their content's min-content width, so without min-w-0 one long token
// widens the whole page, month grid included.
func TestCalendarLongContentCannotWidenThePage(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-long-content@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	symptomName := strings.Repeat("S", 40)
	symptom := models.SymptomType{UserID: user.ID, Name: symptomName, Icon: "A", Color: "#FF7755"}
	if err := database.Create(&symptom).Error; err != nil {
		t.Fatalf("create symptom: %v", err)
	}
	note := "https://example.test/" + strings.Repeat("x", 300)
	day := services.DateAtLocation(time.Now().In(time.UTC), time.UTC)
	if err := database.Create(&models.DailyLog{
		UserID:     user.ID,
		Date:       day,
		Flow:       models.FlowNone,
		SymptomIDs: []uint{symptom.ID},
		Notes:      note,
	}).Error; err != nil {
		t.Fatalf("create daily log: %v", err)
	}

	page := calendarUTCPage(t, app, authCookie, "/calendar?day="+day.Format("2006-01-02"))
	for _, id := range []string{"calendar-grid-panel", "day-editor"} {
		if column := htmlElementByID(page, id); column == nil || !htmlHasClass(column, "min-w-0") {
			t.Fatalf("#%s is a grid item without min-w-0", id)
		}
	}

	panel := calendarUTCPage(t, app, authCookie, "/calendar/day/"+day.Format("2006-01-02"))
	for subject, text := range map[string]string{"note": note, "symptom name": symptomName} {
		holder := htmlFindElement(panel, func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.FirstChild != nil && node.FirstChild == node.LastChild &&
				node.FirstChild.Type == html.TextNode && strings.TrimSpace(node.FirstChild.Data) == text
		})
		if holder == nil {
			t.Fatalf("the day summary does not render the %s", subject)
		}
		if !htmlHasClass(holder, "wrap-anywhere") {
			t.Fatalf("the %s renders in <%s class=%q> without wrap-anywhere", subject, holder.Data, htmlAttr(holder, "class"))
		}
	}
}

// The template classes above draw nothing unless the build emitted them, and
// a today-cell-scoped display:none on the pill once left phones with no today
// marker; today is now the cell's 2px accent ring at every width.
func TestCalendarOverflowAndTodayMarkerRulesReachTheServedStylesheet(t *testing.T) {
	t.Parallel()

	stylesheet, err := staticassets.Files.ReadFile("static/css/tailwind.css")
	if err != nil {
		t.Fatalf("read the embedded stylesheet: %v", err)
	}
	rules := string(stylesheet)
	// The minifier merges selectors that share a declaration block, so the
	// utility may lead, follow or sit inside a selector list.
	for utility, declaration := range map[string]string{"min-w-0": "min-width:0", "wrap-anywhere": "overflow-wrap:anywhere"} {
		rule := regexp.MustCompile(`(^|[,}])\.` + utility + `(,[^{}]*)?\{` + declaration + `[;}]`)
		if !rule.MatchString(rules) {
			t.Fatalf("the served stylesheet carries no .%s{%s} rule", utility, declaration)
		}
	}
	if strings.Contains(rules, ".calendar-cell-today .calendar-today-pill{display:none") {
		t.Fatal("the served stylesheet hides the today pill inside the today cell, so a phone shows no today marker")
	}
	if !strings.Contains(rules, ".calendar-cell-today.calendar-cell{box-shadow:inset 0 0 0 2px var(--ink-accent)") {
		t.Fatal("the served stylesheet carries no 2px accent ring for the today cell")
	}
}
