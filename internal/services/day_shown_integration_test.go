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

func assertDayShownRoundTrip(t *testing.T, service *DayService, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	user := createDayServiceTestUser(t, database, "day-shown@example.com")
	now := time.Now().UTC()
	day := CalendarDay(now.AddDate(0, 0, -30), time.UTC)
	reading := 36.6
	payload := DayEntryInput{Flow: "none", Notes: "first note", BBT: &reading, SymptomIDs: []uint{}}
	if _, err := service.UpsertDayEntryWithAutoFillAt(ctx, user.ID, day, payload, now, time.UTC); err != nil {
		t.Fatalf("seed day: %v", err)
	}

	logs, err := service.logs.ListByUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	entry, err := service.FetchLogByDate(ctx, user.ID, day, time.UTC)
	if err != nil {
		t.Fatalf("fetch day: %v", err)
	}
	rendered := DayShownFor(&user, logs, entry, day, now, time.UTC).String()

	current := PageDayShown{Sent: rendered}
	written := payload
	written.Notes = "second note"
	if _, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, written, &current, now, time.UTC); err != nil {
		t.Fatalf("a current page's full write was refused: %v", err)
	}

	// The same value is now outdated, by a change to the note alone.
	outdated := PageDayShown{Sent: rendered}
	if _, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, payload, &outdated, now, time.UTC); !errors.Is(err, ErrDayEntryConflict) {
		t.Fatalf("outdated full write: %v, want ErrDayEntryConflict", err)
	}
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, rendered, now, time.UTC); !errors.Is(err, ErrDayDeleteChanged) {
		t.Fatalf("outdated delete: %v, want ErrDayDeleteChanged", err)
	}
	stored, err := service.FetchLogByDate(ctx, user.ID, day, time.UTC)
	if err != nil || stored.Notes != "second note" {
		t.Fatalf("stored notes = %q (%v), want the newer note kept", stored.Notes, err)
	}

	logs, err = service.logs.ListByUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, DayShownFor(&user, logs, stored, day, now, time.UTC).String(), now, time.UTC); err != nil {
		t.Fatalf("a current page's delete was refused: %v", err)
	}
	// Deleting what is already gone loses nothing.
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, rendered, now, time.UTC); err != nil {
		t.Fatalf("delete of an absent day: %v", err)
	}
}
