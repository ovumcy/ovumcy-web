package api

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// Ticking a later day of a running period fills the days between; taking that
// tick back removes them again, and keeps every row there is any doubt about.

type tickPage struct {
	app    *fiber.App
	db     *gorm.DB
	cookie string
	user   models.User
	today  time.Time
}

// newTickPage is an owner with the fill on and a period length of five, whose
// period was ticked by hand three days ago. The app's clock stands still, so a
// UTC midnight during the test cannot move its today away from page.today.
func newTickPage(t *testing.T, postgres bool, email string) tickPage {
	t.Helper()
	now := time.Now()
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{postgres: postgres, now: func() time.Time { return now }})
	user := createOnboardingTestUser(t, database, email, "StrongPass1", true)
	if err := database.Model(&user).Updates(map[string]any{"auto_period_fill": true, "period_length": 5, "last_period_start": nil}).Error; err != nil {
		t.Fatalf("set the fill: %v", err)
	}
	page := tickPage{app: app, db: database, user: user, today: now.UTC().Truncate(24 * time.Hour)}
	page.seed(t, -3, false, -72*time.Hour)
	page.cookie = loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	return page
}

func (page tickPage) seed(t *testing.T, offset int, filled bool, age time.Duration) {
	t.Helper()
	row := models.DailyLog{UserID: page.user.ID, Date: page.today.AddDate(0, 0, offset), IsPeriod: true, Flow: models.FlowMedium, AutoFilled: &filled, CreatedAt: time.Now().Add(age)}
	if err := page.db.Create(&row).Error; err != nil {
		t.Fatalf("seed day %d: %v", offset, err)
	}
}

func (page tickPage) request(t *testing.T, method string, offset int, form url.Values, account string) *http.Response {
	t.Helper()
	form.Set(dayFormAccountField, account)
	request, _ := http.NewRequest(method, "/api/v1/days/"+page.today.AddDate(0, 0, offset).Format("2006-01-02"), strings.NewReader(form.Encode()))
	request.Header.Set("Cookie", page.cookie)
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := page.app.Test(request, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Errorf("%s day %d: %v", method, offset, err)
		return nil
	}
	_ = response.Body.Close()
	return response
}

func (page tickPage) send(t *testing.T, method string, offset int, form url.Values) *http.Response {
	t.Helper()
	response := page.request(t, method, offset, form, renderedDayFormAccount(t, page.app, page.cookie, "/dashboard"))
	if response == nil || response.StatusCode >= http.StatusBadRequest {
		t.Fatalf("%s day %d refused: %v", method, offset, response)
	}
	return response
}

func (page tickPage) tick(t *testing.T, offset int) *http.Response {
	t.Helper()
	return page.send(t, http.MethodPatch, offset, url.Values{"is_period": {"true"}})
}

func (page tickPage) untick(t *testing.T, offset int) {
	t.Helper()
	page.send(t, http.MethodPatch, offset, url.Values{"is_period": {"false"}})
}

// periodDays names the offsets from today that hold a period day, and rows the
// offsets that hold a row at all.
func (page tickPage) stored(t *testing.T) (periodDays string, rows string) {
	t.Helper()
	var logs []models.DailyLog
	if err := page.db.Where("user_id = ?", page.user.ID).Order("date").Find(&logs).Error; err != nil {
		t.Fatalf("read days: %v", err)
	}
	var period, all []string
	for _, row := range logs {
		offset := int(row.Date.UTC().Truncate(24*time.Hour).Sub(page.today) / (24 * time.Hour))
		all = append(all, strconv.Itoa(offset))
		if row.IsPeriod {
			period = append(period, strconv.Itoa(offset))
		}
	}
	return strings.Join(period, " "), strings.Join(all, " ")
}

func (page tickPage) requireRows(t *testing.T, want string) {
	t.Helper()
	if _, rows := page.stored(t); rows != want {
		t.Fatalf("expected rows on days %q, got %q", want, rows)
	}
}

func (page tickPage) change(t *testing.T, offset int, columns map[string]any) {
	t.Helper()
	day := page.today.AddDate(0, 0, offset)
	result := page.db.Model(&models.DailyLog{}).Where("user_id = ? AND date >= ? AND date < ?", page.user.ID, day, day.AddDate(0, 0, 1)).UpdateColumns(columns)
	if result.Error != nil || result.RowsAffected != 1 {
		t.Fatalf("change day %d: %v (%d rows)", offset, result.Error, result.RowsAffected)
	}
}

func TestTakingATickBackRemovesWhatItFilled(t *testing.T) { assertTickTakenBack(t, false) }

func TestTakingATickBackRemovesWhatItFilledOnPostgres(t *testing.T) { assertTickTakenBack(t, true) }

func assertTickTakenBack(t *testing.T, postgres bool) {
	for name, takeBack := range map[string]struct {
		act  func(*testing.T, tickPage)
		rows string
	}{
		"untick": {func(t *testing.T, page tickPage) { page.untick(t, 0) }, "-3 0"},
		"delete": {func(t *testing.T, page tickPage) { page.send(t, http.MethodDelete, 0, url.Values{}) }, "-3"},
		"untick after a note": {func(t *testing.T, page tickPage) {
			page.send(t, http.MethodPatch, 0, url.Values{"notes": {"later"}})
			page.untick(t, 0)
		}, "-3 0"},
	} {
		t.Run(name, func(t *testing.T) {
			page := newTickPage(t, postgres, "take-back-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			answer := page.tick(t, 0)
			page.requireRows(t, "-3 -2 -1 0")
			// Both questions the saved day asks name the two days.
			for header, words := range map[string]string{
				periodOffConfirmHeader: "clears the period from 2 other days",
				deleteDayConfirmHeader: "removed from 2 earlier days",
			} {
				if question, _ := url.QueryUnescape(answer.Header.Get(header)); !strings.Contains(question, words) {
					t.Fatalf("%s: expected %q in %q", header, words, question)
				}
			}
			takeBack.act(t, page)
			page.requireRows(t, takeBack.rows)
		})
	}

	t.Run("the rendered controls ask about the same days", func(t *testing.T) {
		page := newTickPage(t, postgres, "take-back-render@example.com")
		page.tick(t, 0)
		request, _ := http.NewRequest(http.MethodGet, "/dashboard", nil)
		request.Header.Set("Cookie", page.cookie)
		response, err := page.app.Test(request, fiber.TestConfig{Timeout: 30 * time.Second})
		if err != nil {
			t.Fatalf("dashboard: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		body, _ := io.ReadAll(response.Body)
		for _, words := range []string{"clears the period from 2 other days", "removed from 2 earlier days"} {
			if !strings.Contains(string(body), words) {
				t.Fatalf("the dashboard does not say %q", words)
			}
		}
	})
}

func TestTakingATickBackKeepsADoubtfulRow(t *testing.T) { assertDoubtfulRowKept(t, false) }

func TestTakingATickBackKeepsADoubtfulRowOnPostgres(t *testing.T) { assertDoubtfulRowKept(t, true) }

// Each case changes one row after the tick. The walk stops at that row, so the
// day nearer than it goes and it stays with everything behind it.
func assertDoubtfulRowKept(t *testing.T, postgres bool) {
	tickedAt := func(t *testing.T, page tickPage) time.Time {
		t.Helper()
		var rows []models.DailyLog
		if err := page.db.Where("user_id = ?", page.user.ID).Order("date").Find(&rows).Error; err != nil || len(rows) != 4 {
			t.Fatalf("read the ticked days: %v (%d)", err, len(rows))
		}
		return rows[3].CreatedAt
	}
	cases := map[string]struct {
		offset  int
		columns func(*testing.T, tickPage) map[string]any
		rows    string
	}{
		"unknown provenance": {-2, fixedColumns(map[string]any{"auto_filled": nil}), "-3 -2"},
		"written by hand":    {-2, fixedColumns(map[string]any{"auto_filled": false}), "-3 -2"},
		"a note":             {-2, fixedColumns(map[string]any{"notes": "mine"}), "-3 -2"},
		"a mood":             {-2, fixedColumns(map[string]any{"mood": 3}), "-3 -2"},
		"a cycle start":      {-2, fixedColumns(map[string]any{"cycle_start": true}), "-3 -2"},
		"created before the ticked day": {-2, func(t *testing.T, page tickPage) map[string]any {
			return map[string]any{"created_at": tickedAt(t, page).Add(-time.Hour)}
		}, "-3 -2"},
		"created long after the ticked day": {-2, func(t *testing.T, page tickPage) map[string]any {
			return map[string]any{"created_at": tickedAt(t, page).Add(time.Hour)}
		}, "-3 -2"},
		"created with the ticked day": {-2, func(t *testing.T, page tickPage) map[string]any {
			return map[string]any{"created_at": tickedAt(t, page)}
		}, "-3 -2"},
		"ticked day of unknown provenance": {0, fixedColumns(map[string]any{"auto_filled": nil}), "-3 -2 -1"},
		"ticked day written by a fill":     {0, fixedColumns(map[string]any{"auto_filled": true}), "-3 -2 -1"},
	}
	for name, doubt := range cases {
		t.Run(name, func(t *testing.T) {
			page := newTickPage(t, postgres, "doubt-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			page.tick(t, 0)
			page.change(t, doubt.offset, doubt.columns(t, page))
			// The delete reads the ticked day as it stands; an un-tick writes it.
			page.send(t, http.MethodDelete, 0, url.Values{})
			page.requireRows(t, doubt.rows)
		})
	}

	// The ticked day had a row of its own before another tick's fill ran.
	t.Run("filled after the row but before the tick", func(t *testing.T) {
		page := newTickPage(t, postgres, "doubt-older-row@example.com")
		page.send(t, http.MethodPatch, 0, url.Values{"notes": {"first"}})
		page.seed(t, -2, true, -time.Millisecond)
		page.seed(t, -1, true, -time.Millisecond)
		time.Sleep(20 * time.Millisecond)
		page.tick(t, 0)
		page.untick(t, 0)
		page.requireRows(t, "-3 -2 -1 0")
	})

	// The later day was ticked first; the start ticked after it filled forward.
	t.Run("filled forward by a start ticked later", func(t *testing.T) {
		page := newTickPage(t, postgres, "doubt-forward-fill@example.com")
		page.send(t, http.MethodDelete, -3, url.Values{})
		page.tick(t, 0)
		page.requireRows(t, "0")
		page.tick(t, -3)
		page.requireRows(t, "-3 -2 -1 0")
		page.untick(t, 0)
		if periodDays, _ := page.stored(t); periodDays != "-3 -2 -1" {
			t.Fatalf("expected the days the start filled to stay, got %q", periodDays)
		}
	})

	// A day an earlier tick filled stays when a later hand tick is taken back.
	t.Run("filled before this tick", func(t *testing.T) {
		page := newTickPage(t, postgres, "doubt-earlier-fill@example.com")
		page.seed(t, -2, true, -48*time.Hour)
		page.tick(t, -1)
		page.untick(t, -1)
		page.requireRows(t, "-3 -2 -1")
		if periodDays, _ := page.stored(t); periodDays != "-3 -2" {
			t.Fatalf("expected the earlier days to stay ticked, got %q", periodDays)
		}
	})
}

func fixedColumns(columns map[string]any) func(*testing.T, tickPage) map[string]any {
	return func(*testing.T, tickPage) map[string]any { return columns }
}

func TestTakingBackADayTickedTwiceAtOnce(t *testing.T) { assertTwiceTickedTakenBack(t, false) }

func TestTakingBackADayTickedTwiceAtOnceOnPostgres(t *testing.T) { assertTwiceTickedTakenBack(t, true) }

func assertTwiceTickedTakenBack(t *testing.T, postgres bool) {
	for attempt := range 3 {
		page := newTickPage(t, postgres, "twice-"+strconv.Itoa(attempt)+"@example.com")
		account := renderedDayFormAccount(t, page.app, page.cookie, "/dashboard")
		var wait sync.WaitGroup
		for range 2 {
			wait.Add(1)
			go func() {
				defer wait.Done()
				response := page.request(t, http.MethodPatch, 0, url.Values{"is_period": {"true"}}, account)
				if response != nil && response.StatusCode >= http.StatusBadRequest {
					t.Errorf("concurrent tick refused: %d", response.StatusCode)
				}
			}()
		}
		wait.Wait()
		page.requireRows(t, "-3 -2 -1 0")
		page.untick(t, 0)
		page.requireRows(t, "-3 0")
	}
}
