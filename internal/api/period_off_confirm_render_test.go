package api

import (
	"bytes"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// The day forms carry the question they ask before un-ticking a period day
// whose un-tick reaches past it (WEB-267): the cycle start moves, or the
// auto-fill walk clears the days after it. A plain un-tick carries none.

var periodOffRenderNow = time.Date(2026, time.October, 5, 12, 0, 0, 0, time.UTC)

func newPeriodOffOwner(t *testing.T, email string, autoFill bool) (*fiber.App, *gorm.DB, string, uint) {
	t.Helper()
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{now: func() time.Time { return periodOffRenderNow }})
	user := createOnboardingTestUserAt(t, database, email, "StrongPass1", true, time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC))
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("auto_period_fill", autoFill).Error; err != nil {
		t.Fatalf("set auto-fill: %v", err)
	}
	return app, database, loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1"), user.ID
}

func seedPeriodOffRun(t *testing.T, database *gorm.DB, userID uint, first time.Time, days int) {
	t.Helper()
	for offset := range days {
		if err := database.Create(&models.DailyLog{
			UserID:   userID,
			Date:     first.AddDate(0, 0, offset),
			IsPeriod: true,
			Flow:     models.FlowMedium,
		}).Error; err != nil {
			t.Fatalf("seed period day: %v", err)
		}
	}
}

func renderPeriodOffPage(t *testing.T, app *fiber.App, path string, language string, authCookie string) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Accept-Language", language)
	request.Header.Set("Cookie", authCookie)
	sendRequestTimezoneForTest(request, testRequestTimezone)
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	return html.UnescapeString(mustReadBodyString(t, response.Body))
}

func seedTwoPeriodOffCycles(t *testing.T, database *gorm.DB, userID uint) {
	t.Helper()
	seedPeriodOffRun(t, database, userID, time.Date(2026, time.July, 13, 0, 0, 0, 0, time.UTC), 5)
	seedPeriodOffRun(t, database, userID, time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC), 5)
}

// periodOffAnswer is what an HTMX day save said about the toggle's question:
// the headers, and whether the answer carried them at all.
type periodOffAnswer struct {
	question string
	key      string
	carried  bool
}

// savePeriodOffDay answers the question headers of an HTMX day save.
func savePeriodOffDay(t *testing.T, app *fiber.App, authCookie string, userID uint, date string, isPeriod bool) periodOffAnswer {
	t.Helper()
	body := `{"is_period":false,"flow":"none","symptom_ids":[],"notes":""}`
	if isPeriod {
		body = `{"is_period":true,"flow":"medium","symptom_ids":[],"notes":""}`
	}
	request := httptest.NewRequest(http.MethodPut, "/api/v1/days/"+date, bytes.NewReader([]byte(body)))
	request.Header.Set("Content-Type", fiber.MIMEApplicationJSON)
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)
	bindDayWriteForTest(t, request, userID)
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("PUT %s = %d: %s", date, response.StatusCode, mustReadBodyString(t, response.Body))
	}
	values, carried := response.Header[http.CanonicalHeaderKey(periodOffConfirmHeader)]
	keys, keyCarried := response.Header[http.CanonicalHeaderKey(periodOffConfirmKeyHeader)]
	if carried != keyCarried {
		t.Fatalf("PUT %s: the question and its key go out together or not at all (question=%t, key=%t)", date, carried, keyCarried)
	}
	if !carried || len(values) != 1 || len(keys) != 1 {
		return periodOffAnswer{}
	}
	question, err := url.QueryUnescape(values[0])
	if err != nil {
		t.Fatalf("unescape %s: %v", periodOffConfirmHeader, err)
	}
	return periodOffAnswer{question: question, key: keys[0], carried: true}
}

func TestDayEditorAsksBeforeUntickingACycleStartDay(t *testing.T) {
	app, database, authCookie, userID := newPeriodOffOwner(t, "period-off-editor@example.com", false)
	seedTwoPeriodOffCycles(t, database, userID)

	rendered := renderPeriodOffPage(t, app, "/calendar/day/2026-08-10?mode=edit", "en", authCookie)
	for _, want := range []string{
		`data-period-off-confirm-key="dashboard.period_off_confirm.moves_start"`,
		`data-period-off-confirm-accept="Yes, un-mark"`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %s on the cycle-start day's period toggle", want)
		}
	}

	inside := renderPeriodOffPage(t, app, "/calendar/day/2026-08-12?mode=edit", "en", authCookie)
	if strings.Contains(inside, "data-period-off-confirm=") || strings.Contains(inside, "data-period-off-confirm-key=") {
		t.Fatal("a day inside a period must un-tick without a question or key")
	}
}

func TestDayEditorNamesTheAutoFilledDaysAnUntickClears(t *testing.T) {
	app, database, authCookie, userID := newPeriodOffOwner(t, "period-off-fill-editor@example.com", true)
	seedTwoPeriodOffCycles(t, database, userID)
	// The later run as setup stores it: the start and the days filled with it.
	start := time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC)
	for offset := range 5 {
		written := map[string]any{"auto_filled": offset > 0, "cycle_start": offset == 0, "created_at": start}
		day := start.AddDate(0, 0, offset)
		if err := database.Model(&models.DailyLog{}).Where("user_id = ? AND date >= ? AND date < ?", userID, day, day.AddDate(0, 0, 1)).Updates(written).Error; err != nil {
			t.Fatalf("mark the filled run: %v", err)
		}
	}

	for language, want := range map[string]string{
		"en": "Un-marking this day moves the start of your cycle and clears the period from 4 other days filled in with it.",
		"ru": "а месячные будут сняты и с 4 других дней, заполненных вместе с ним.",
	} {
		if rendered := renderPeriodOffPage(t, app, "/calendar/day/2026-08-10?mode=edit", language, authCookie); !strings.Contains(rendered, want) {
			t.Fatalf("%s: expected the question to name the four cleared days (%q)", language, want)
		}
	}
}

func TestDashboardAsksBeforeUntickingTodaysCycleStart(t *testing.T) {
	app, database, authCookie, userID := newPeriodOffOwner(t, "period-off-dashboard@example.com", false)
	seedPeriodOffRun(t, database, userID, time.Date(2026, time.October, 5, 0, 0, 0, 0, time.UTC), 1)

	rendered := renderPeriodOffPage(t, app, "/dashboard", "en", authCookie)
	if !strings.Contains(rendered, `data-period-off-confirm-key="dashboard.period_off_confirm.moves_start"`) {
		t.Fatal("expected the Today form's period toggle to ask before un-ticking today's cycle start")
	}
}

// A form stays open after its save, so the save answers with the question the
// toggle asks from then on: a tick saved in the open form now reaches past the
// day, and an un-tick saved there leaves nothing to ask about.
func TestDaySaveAnswersWithTheQuestionTheSavedToggleAsks(t *testing.T) {
	app, database, authCookie, userID := newPeriodOffOwner(t, "period-off-save@example.com", true)
	seedPeriodOffRun(t, database, userID, time.Date(2026, time.July, 13, 0, 0, 0, 0, time.UTC), 5)

	answer := savePeriodOffDay(t, app, authCookie, userID, "2026-08-10", true)
	if want := "dashboard.period_off_confirm.moves_start_and_clears"; !answer.carried || answer.key != want || answer.question == "" {
		t.Fatalf("tick save: %+v, want key %q and its question", answer, want)
	}

	answer = savePeriodOffDay(t, app, authCookie, userID, "2026-08-10", false)
	if !answer.carried || answer.question != "" || answer.key != "" {
		t.Fatalf("un-tick save: %+v, want both headers empty", answer)
	}
}

// failDayLogReads fails the daily_logs reads numbered from..to (1-based, in
// request order) and returns the counter of reads seen.
func failDayLogReads(t *testing.T, database *gorm.DB, name string, from, to int32) *atomic.Int32 {
	t.Helper()
	var reads atomic.Int32
	if err := database.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table != "daily_logs" {
			return
		}
		if n := reads.Add(1); from > 0 && n >= from && n <= to {
			_ = tx.AddError(gorm.ErrInvalidDB)
		}
	}); err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	t.Cleanup(func() { _ = database.Callback().Query().Remove(name) })
	return &reads
}

// When the save's feedback cannot be read the question still follows the save
// (an empty header would let the next un-tick move the cycle start unasked);
// when the effect cannot be read either, no header goes out.
func TestDaySaveKeepsAskingWhenItsFeedbackCannotBeRead(t *testing.T) {
	app, database, authCookie, userID := newPeriodOffOwner(t, "period-off-feedback-error@example.com", true)
	seedPeriodOffRun(t, database, userID, time.Date(2026, time.July, 13, 0, 0, 0, 0, time.UTC), 5)

	// The first save inserts the day; the repeats are the steady state whose
	// reads are counted.
	reads := failDayLogReads(t, database, "period-off:count", 0, 0)
	savePeriodOffDay(t, app, authCookie, userID, "2026-08-10", true)
	before := reads.Load()
	savePeriodOffDay(t, app, authCookie, userID, "2026-08-10", true)
	total := reads.Load() - before
	_ = database.Callback().Query().Remove("period-off:count")

	// The feedback's last read is the saved day's own entry; the effect is
	// recomputed by one more list, which is two queries: the days without
	// their note text, then which of them have a note.
	const listReads = 2
	reads = failDayLogReads(t, database, "period-off:entry", total, total)
	answer := savePeriodOffDay(t, app, authCookie, userID, "2026-08-10", true)
	if reads.Load() != total+listReads {
		t.Fatalf("reads = %d, want the failed feedback read and the effect's list (%d)", reads.Load(), total+listReads)
	}
	if !answer.carried || answer.key != "dashboard.period_off_confirm.moves_start_and_clears" || answer.question == "" {
		t.Fatalf("feedback unreadable: %+v, want the question recomputed", answer)
	}
	_ = database.Callback().Query().Remove("period-off:entry")

	reads = failDayLogReads(t, database, "period-off:both", total, total+1)
	answer = savePeriodOffDay(t, app, authCookie, userID, "2026-08-10", true)
	if reads.Load() != total+1 || answer.carried {
		t.Fatalf("feedback and effect unreadable: reads=%d %+v, want no header", reads.Load(), answer)
	}
}
