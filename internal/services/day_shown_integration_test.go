package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

// The page's fingerprint is taken from the render's reads and checked against
// the write's, inside its transaction: the two must agree on what each database
// hands back for the same row.

func TestDayShownRoundTripOnSQLite(t *testing.T) {
	service, database := newDayServiceIntegration(t)
	assertDayShownRoundTrip(t, service, database)
}

func TestDayShownRoundTripOnPostgres(t *testing.T) {
	service, database := newDayServicePostgresIntegration(t)
	assertDayShownRoundTrip(t, service, database)
}

// The write's key is a UTC midnight, which read in a zone west of UTC is still
// the day before: the round trip has to hold on both sides of it.
func assertDayShownRoundTrip(t *testing.T, service *DayService, database *gorm.DB) {
	t.Helper()
	for name, offset := range map[string]int{"west": -11, "utc": 0, "east": 14} {
		t.Run(name, func(t *testing.T) {
			assertDayShownRoundTripIn(t, service, database, name, time.FixedZone(name, offset*3600))
		})
	}
}

func assertDayShownRoundTripIn(t *testing.T, service *DayService, database *gorm.DB, name string, location *time.Location) {
	t.Helper()
	ctx := context.Background()
	user := createDayServiceTestUser(t, database, "day-shown-"+name+"@example.com")
	now := time.Now().In(location)
	day := CalendarDay(now.AddDate(0, 0, -30), location)
	reading := 36.6
	payload := DayEntryInput{Flow: "none", Notes: "first note", BBT: &reading, SymptomIDs: []uint{}}
	if _, err := service.UpsertDayEntryWithAutoFillAt(ctx, user.ID, day, payload, now, location); err != nil {
		t.Fatalf("seed day: %v", err)
	}

	logs, err := service.logs.ListByUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	entry, err := service.FetchLogByDate(ctx, user.ID, day, location)
	if err != nil {
		t.Fatalf("fetch day: %v", err)
	}
	rendered := DayShownFor(&user, logs, entry, day, now, location).String()

	accepted := PageDayShown{Sent: rendered}
	base := DayEntryBase{Shown: &accepted}
	if _, err := service.PatchDayEntryWithAutoFillAt(ctx, user.ID, day, payload, DayEntryFields{Notes: true}, base, now, location); err != nil {
		t.Fatalf("a current page's partial write was refused: %v", err)
	}
	if accepted.Next != rendered {
		t.Fatalf("fingerprint after a write that changed nothing = %q, want %q", accepted.Next, rendered)
	}

	current := PageDayShown{Sent: rendered}
	written := payload
	written.Notes = "second note"
	if _, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, written, &current, now, location); err != nil {
		t.Fatalf("a current page's full write was refused: %v", err)
	}

	// The same value is now outdated, by a change to the note alone.
	outdated := PageDayShown{Sent: rendered}
	if _, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, payload, &outdated, now, location); !errors.Is(err, ErrDayEntryConflict) {
		t.Fatalf("outdated full write: %v, want ErrDayEntryConflict", err)
	}
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, rendered, now, location); !errors.Is(err, ErrDayDeleteChanged) {
		t.Fatalf("outdated delete: %v, want ErrDayDeleteChanged", err)
	}
	stored, err := service.FetchLogByDate(ctx, user.ID, day, location)
	if err != nil || stored.Notes != "second note" {
		t.Fatalf("stored notes = %q (%v), want the newer note kept", stored.Notes, err)
	}

	logs, err = service.logs.ListByUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	// The account does not show temperatures, so the page has to name this one.
	shown := DayShownFor(&user, logs, stored, day, now, location).String()
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, shown, now, location); !errors.Is(err, ErrDayDeleteChanged) {
		t.Fatalf("a delete that names no hidden data: %v, want ErrDayDeleteChanged", err)
	}
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, shown, now, location, HiddenDayKinds(&user, stored)...); err != nil {
		t.Fatalf("a current page's delete was refused: %v", err)
	}
	// Deleting what is already gone loses nothing.
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, rendered, now, location); err != nil {
		t.Fatalf("delete of an absent day: %v", err)
	}
}
