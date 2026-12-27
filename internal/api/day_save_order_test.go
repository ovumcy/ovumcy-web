package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// The saves of one page may arrive in any order. The stored note is "A"; the
// open save writes "B" from base "A"; the closing request puts "A" back.

// saveOrder is the place the page numbered page gives a write: its form (0 for a
// delete), its number, and that of the oldest write it replaces without an answer.
func saveOrder(page int, form int, number int, open int) string {
	return fmt.Sprintf("%032x.%d.%d.%d", page, form, number, open)
}

func openSave() url.Values {
	return url.Values{"notes": {"B"}, "base_notes": {"A"}, "save_order": {saveOrder(1, 1, 1, 1)}}
}

func closingSave() url.Values {
	return url.Values{"notes": {"A"}, "save_order": {saveOrder(1, 1, 2, 1)}}
}

func (page dayShownPage) expect(t *testing.T, method string, form url.Values, status int, notes string) {
	t.Helper()
	response := page.send(t, method, form)
	if response.StatusCode != status {
		t.Fatalf("%s %v: status %d, want %d", method, form, response.StatusCode, status)
	}
	if stored := page.stored(t).Notes; stored != notes {
		t.Fatalf("after %s %v the stored note is %q, want %q", method, form, stored, notes)
	}
}

func TestASaveArrivingAfterTheOneThatReplacedItIsRefused(t *testing.T) {
	t.Parallel()
	saveArrivingAfterItsReplacementIsRefused(t, false)
}

func TestASaveArrivingAfterTheOneThatReplacedItIsRefusedPostgres(t *testing.T) {
	saveArrivingAfterItsReplacementIsRefused(t, true)
}

func saveArrivingAfterItsReplacementIsRefused(t *testing.T, postgres bool) {
	page := newDayShownPageOn(t, postgres, "save-order@example.com", models.DailyLog{Notes: "A"})
	page.expect(t, http.MethodPatch, closingSave(), http.StatusOK, "A")
	page.expect(t, http.MethodPatch, openSave(), http.StatusConflict, "A")
	// The full write is held to the same order.
	page.expect(t, http.MethodPut, url.Values{"notes": {"B"}, "save_order": {saveOrder(1, 1, 1, 1)}}, http.StatusConflict, "A")
}

// However many saves of the page were never answered, the first one arriving last
// writes nothing, although the note is back at the value it was based on.
func TestAnyNumberOfUnansweredSavesKeepTheirOrder(t *testing.T) {
	t.Parallel()
	unansweredSavesKeepTheirOrder(t, false)
}

func TestAnyNumberOfUnansweredSavesKeepTheirOrderPostgres(t *testing.T) {
	unansweredSavesKeepTheirOrder(t, true)
}

func unansweredSavesKeepTheirOrder(t *testing.T, postgres bool) {
	page := newDayShownPageOn(t, postgres, "save-order-many@example.com", models.DailyLog{Notes: "A"})
	for _, count := range []int{2, 6, 40} {
		last := url.Values{"notes": {"A"}, "base_notes": {"A"}, "save_order": {saveOrder(count, 1, count, 1)}}
		page.expect(t, http.MethodPatch, last, http.StatusOK, "A")
		for number := 1; number < count; number++ {
			late := url.Values{"notes": {fmt.Sprint("late ", number)}, "base_notes": {"A"}, "save_order": {saveOrder(count, 1, number, 1)}}
			page.expect(t, http.MethodPatch, late, http.StatusConflict, "A")
		}
		// The same request once more is the same save, not a new one.
		page.expect(t, http.MethodPatch, last, http.StatusConflict, "A")
	}
}

// A page whose saves are all answered is judged by its bases alone: a value it
// saved earlier, put back on another device since, is not its own doing.
func TestAnAnsweredSaveExcusesNothing(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-answered@example.com", models.DailyLog{Notes: "A"})
	save := func(number int, open int, note string, base string) url.Values {
		return url.Values{"notes": {note}, "base_notes": {base}, "save_order": {saveOrder(1, 1, number, open)}}
	}
	page.expect(t, http.MethodPatch, save(1, 1, "B", "A"), http.StatusOK, "B")
	page.expect(t, http.MethodPatch, save(2, 2, "C", "B"), http.StatusOK, "C")
	page.expect(t, http.MethodPatch, url.Values{"notes": {"B"}}, http.StatusOK, "B")
	page.expect(t, http.MethodPatch, save(3, 3, "D", "C"), http.StatusConflict, "B")
	// Unanswered, the last of them left C, not B.
	page.expect(t, http.MethodPatch, save(4, 1, "D", "A"), http.StatusConflict, "B")
}

// Two forms of one page write different fields of a day: neither replaces the
// other, and a delete replaces both.
func TestAnotherFormOfThePageIsNotReplaced(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-forms@example.com", models.DailyLog{Notes: "A"})
	page.expect(t, http.MethodPatch, url.Values{"mood": {"4"}, "save_order": {saveOrder(1, 2, 2, 2)}}, http.StatusOK, "A")
	page.expect(t, http.MethodPatch, openSave(), http.StatusOK, "B")
	page.expect(t, http.MethodDelete, url.Values{"save_order": {saveOrder(1, 0, 5, 1)}}, http.StatusOK, "")
	page.expect(t, http.MethodPatch, url.Values{"mood": {"3"}, "save_order": {saveOrder(1, 2, 3, 2)}}, http.StatusConflict, "")
	page.expect(t, http.MethodPatch, url.Values{"notes": {"C"}, "save_order": {saveOrder(1, 1, 4, 1)}}, http.StatusConflict, "")
}

// A browser may send a DELETE again when its connection broke. The second one is
// answered as carried out, and removes nothing written since.
func TestARepeatedDeleteRemovesNothingMore(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-repeated@example.com", models.DailyLog{Notes: "A"})
	deletion := url.Values{"save_order": {saveOrder(1, 0, 1, 1)}}
	page.expect(t, http.MethodDelete, deletion, http.StatusOK, "")
	page.expect(t, http.MethodPatch, url.Values{"notes": {"written elsewhere"}}, http.StatusOK, "written elsewhere")
	page.expect(t, http.MethodDelete, deletion, http.StatusOK, "written elsewhere")
	// A later save of the page makes it a delete that was replaced.
	later := url.Values{"notes": {"D"}, "save_order": {saveOrder(1, 1, 2, 1)}}
	page.expect(t, http.MethodPatch, later, http.StatusOK, "D")
	page.expect(t, http.MethodDelete, deletion, http.StatusConflict, "D")
}

func TestADeleteRefusesTheSaveItReplaced(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-delete@example.com", models.DailyLog{})
	page.expect(t, http.MethodDelete, url.Values{"save_order": {saveOrder(1, 0, 2, 1)}}, http.StatusOK, "")
	page.expect(t, http.MethodPatch, openSave(), http.StatusConflict, "")
}

func TestARefusedSaveReplacesNothing(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-refused@example.com", models.DailyLog{Notes: "A"})
	conflicting := url.Values{"notes": {"C"}, "base_notes": {"elsewhere"}, "save_order": {saveOrder(1, 1, 2, 1)}}
	page.expect(t, http.MethodPatch, conflicting, http.StatusConflict, "A")
	invalid := url.Values{"mood": {"99"}, "save_order": {saveOrder(1, 1, 3, 1)}}
	page.expect(t, http.MethodPatch, invalid, http.StatusBadRequest, "A")
	page.expect(t, http.MethodPatch, openSave(), http.StatusOK, "B")
}

func TestAnotherAccountsSaveOrderHasNoEffect(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-mine@example.com", models.DailyLog{Notes: "A"})
	other := createOnboardingTestUser(t, page.db, "save-order-other@example.com", "StrongPass1", true)
	theirs := page
	theirs.user = other
	theirs.cookie = loginAndExtractAuthCookie(t, page.app, other.Email, "StrongPass1")
	theirs.expect(t, http.MethodPatch, url.Values{"notes": {"theirs"}, "save_order": {saveOrder(1, 1, 2, 1)}}, http.StatusOK, "theirs")
	page.expect(t, http.MethodPatch, openSave(), http.StatusOK, "B")
}

func TestAMalformedSaveOrderIsRefused(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-malformed@example.com", models.DailyLog{Notes: "A"})
	id := strings.Repeat("0123456789abcdef", 2)
	for _, sent := range [][]string{
		{""}, {id}, {id + ".1.1"}, {id + ".1.1.1.1"}, {strings.ToUpper(id) + ".1.1.1"}, {"0" + id + ".1.1.1"},
		{id + ".1.0.0"}, {id + ".1.1.2"}, {id + ".1.01.1"}, {id + ".1.-1.1"}, {id + ".1.1234567890.1"},
		{id + ".1.1.1", id + ".1.2.1"},
	} {
		page.expect(t, http.MethodPatch, url.Values{"notes": {"B"}, "save_order": sent}, http.StatusBadRequest, "A")
		page.expect(t, http.MethodDelete, url.Values{"save_order": sent}, http.StatusBadRequest, "A")
	}
	// Form 0 is a delete's, and only a delete's.
	page.expect(t, http.MethodPatch, url.Values{"notes": {"B"}, "save_order": {id + ".0.1.1"}}, http.StatusBadRequest, "A")
	page.expect(t, http.MethodDelete, url.Values{"save_order": {id + ".1.1.1"}}, http.StatusBadRequest, "A")
}

// The replacing write is paused inside its transaction, after it has written:
// the replaced save must wait for the owner's lock and check only after the
// commit. A check taken before the lock would let it through.
func TestAReplacedSaveWaitsForTheReplacingWrite(t *testing.T) {
	t.Parallel()
	replacedSaveWaitsForTheReplacingWrite(t, false)
}

func TestAReplacedSaveWaitsForTheReplacingWritePostgres(t *testing.T) {
	replacedSaveWaitsForTheReplacingWrite(t, true)
}

func replacedSaveWaitsForTheReplacingWrite(t *testing.T, postgres bool) {
	page := newDayShownPageOn(t, postgres, "save-order-race@example.com", models.DailyLog{Notes: "A"})
	// A day with no row yet: the lock cannot be the day's own.
	page.day = page.day.AddDate(0, 0, 1)
	page.date = page.day.Format("2006-01-02")

	paused, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	if err := page.db.Callback().Create().After("gorm:create").Register("test:pause", func(tx *gorm.DB) {
		if tx.Statement.Table == "daily_logs" && once.CompareAndSwap(false, true) {
			close(paused)
			<-release
		}
	}); err != nil {
		t.Fatalf("register pause: %v", err)
	}

	account := page.account(t)
	send := func(form url.Values) <-chan int {
		done := make(chan int, 1)
		form.Set(dayFormAccountField, account)
		go func() {
			request, _ := http.NewRequest(http.MethodPatch, "/api/v1/days/"+page.date, strings.NewReader(form.Encode()))
			request.Header.Set("Cookie", page.cookie)
			request.Header.Set("HX-Request", "true")
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response, err := page.app.Test(request)
			if err != nil {
				done <- 0
				return
			}
			_ = response.Body.Close()
			done <- response.StatusCode
		}()
		return done
	}

	closing := send(closingSave())
	select {
	case <-paused:
	case status := <-closing:
		t.Fatalf("the replacing write answered %d without writing a row", status)
	}
	open := send(url.Values{"notes": {"B"}, "save_order": {saveOrder(1, 1, 1, 1)}})
	select {
	case status := <-open:
		close(release)
		t.Fatalf("the replaced save answered %d while the replacing write held the owner's lock", status)
	case <-time.After(400 * time.Millisecond):
	}
	close(release)
	if status := <-closing; status != http.StatusOK {
		t.Fatalf("replacing write: status %d", status)
	}
	if status := <-open; status != http.StatusConflict {
		t.Fatalf("replaced save: status %d, want 409", status)
	}
	if stored := page.stored(t).Notes; stored != "A" {
		t.Fatalf("stored note %q, want A", stored)
	}
}
