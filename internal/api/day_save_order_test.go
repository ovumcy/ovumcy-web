package api

import (
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// Two saves of one closing page may arrive in reverse order. The stored note
// is "A"; the open save writes "B" from base "A"; the closing request puts "A"
// back and names the open one.

const (
	openSaveID    = "0123456789abcdef0123456789abcdef"
	closingSaveID = "fedcba9876543210fedcba9876543210"
)

func openSave() url.Values {
	return url.Values{"notes": {"B"}, "base_notes": {"A"}, "save_id": {openSaveID}}
}

func closingSave() url.Values {
	return url.Values{"notes": {"A"}, "save_id": {closingSaveID}, "replaces_save": {openSaveID}}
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
	page.expect(t, http.MethodPut, url.Values{"notes": {"B"}, "save_id": {openSaveID}}, http.StatusConflict, "A")
}

func TestADeleteRefusesTheSaveItReplaced(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-delete@example.com", models.DailyLog{})
	page.expect(t, http.MethodDelete, url.Values{"replaces_save": {openSaveID}}, http.StatusOK, "")
	page.expect(t, http.MethodPatch, url.Values{"notes": {"B"}, "save_id": {openSaveID}}, http.StatusConflict, "")
}

func TestARefusedSaveReplacesNothing(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-refused@example.com", models.DailyLog{Notes: "A"})
	conflicting := url.Values{"notes": {"C"}, "base_notes": {"elsewhere"}, "replaces_save": {openSaveID}}
	page.expect(t, http.MethodPatch, conflicting, http.StatusConflict, "A")
	invalid := url.Values{"mood": {"99"}, "replaces_save": {openSaveID}}
	page.expect(t, http.MethodPatch, invalid, http.StatusBadRequest, "A")
	page.expect(t, http.MethodPatch, openSave(), http.StatusOK, "B")
}

func TestAnotherAccountsSaveIDHasNoEffect(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-mine@example.com", models.DailyLog{Notes: "A"})
	other := createOnboardingTestUser(t, page.db, "save-order-other@example.com", "StrongPass1", true)
	theirs := page
	theirs.user = other
	theirs.cookie = loginAndExtractAuthCookie(t, page.app, other.Email, "StrongPass1")
	theirs.expect(t, http.MethodPatch, url.Values{"notes": {"theirs"}, "replaces_save": {openSaveID}}, http.StatusOK, "theirs")
	page.expect(t, http.MethodPatch, openSave(), http.StatusOK, "B")
}

func TestAMalformedSaveIDIsRefused(t *testing.T) {
	t.Parallel()
	page := newDayShownPage(t, "save-order-malformed@example.com", models.DailyLog{Notes: "A"})
	upper := strings.ToUpper(openSaveID)
	for _, form := range []url.Values{
		{"notes": {"B"}, "save_id": {""}},
		{"notes": {"B"}, "save_id": {upper}},
		{"notes": {"B"}, "save_id": {openSaveID + "0"}},
		{"notes": {"B"}, "save_id": {openSaveID, closingSaveID}},
		{"notes": {"B"}, "replaces_save": {"g123456789abcdef0123456789abcdef"}},
		{"notes": {"B"}, "replaces_save": {openSaveID, openSaveID, openSaveID, openSaveID, openSaveID}},
	} {
		page.expect(t, http.MethodPatch, form, http.StatusBadRequest, "A")
		page.expect(t, http.MethodDelete, form, http.StatusBadRequest, "A")
	}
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

	closing := send(url.Values{"notes": {"A"}, "replaces_save": {openSaveID}})
	select {
	case <-paused:
	case status := <-closing:
		t.Fatalf("the replacing write answered %d without writing a row", status)
	}
	open := send(url.Values{"notes": {"B"}, "save_id": {openSaveID}})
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
