package services

// The reminder pass never sees models.User from the database: it rebuilds one
// from the ListAllForNotify projection. A projection that drops track_bbt leaves
// TrackBBT false there, so a confirmed thermal shift is invisible to the pass and
// it announces the superseded projected day. Driving the real repository,
// projection and rebuild is the only way to see that.

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestNotifyProjectionCarriesTrackBBTSoAConfirmedShiftSupersedesTheReminder(t *testing.T) {
	database := newTwoOwnerIntegrationDatabase(t, "ovumcy-notify-track-bbt")
	repo := db.NewUserRepository(database)

	tracking := createTwoOwnerUser(t, database, "bbt-on@example.com", func(user *models.User) { user.TrackBBT = true })
	plain := createTwoOwnerUser(t, database, "bbt-off@example.com", nil)

	records, err := repo.ListAllForNotify(context.Background())
	if err != nil {
		t.Fatalf("ListAllForNotify: %v", err)
	}
	byID := make(map[uint]models.WebhookNotifyRecord, len(records))
	for _, record := range records {
		byID[record.ID] = record
	}

	_, shiftLogs, now := outboundConfirmedFixture(t, true)
	hasOvulation := func(user models.User, logs []models.DailyLog) bool {
		for _, reminder := range DecideDueReminders(&user, enabledWebhookSettings(3), logs, now, time.UTC) {
			if reminder.Type == DueReminderTypeOvulation {
				return true
			}
		}
		return false
	}
	rebuild := func(id uint) models.User {
		user := userFromNotifyRecord(byID[id])
		user.CycleLength = 28
		user.PeriodLength = 5
		return user
	}

	if !byID[tracking.ID].TrackBBT || byID[plain.ID].TrackBBT {
		t.Fatalf("projection track_bbt = %v/%v, want true/false", byID[tracking.ID].TrackBBT, byID[plain.ID].TrackBBT)
	}
	if hasOvulation(rebuild(tracking.ID), shiftLogs) {
		t.Fatal("a BBT-tracking owner with a confirmed shift was sent the superseded projected ovulation")
	}
	// Control: the same logs for an owner who does not track BBT stay on the projection.
	if !hasOvulation(rebuild(plain.ID), shiftLogs) {
		t.Fatal("control: an owner without BBT tracking must still get the projected ovulation reminder")
	}
}
