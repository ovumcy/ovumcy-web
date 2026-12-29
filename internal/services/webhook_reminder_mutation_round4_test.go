package services

import (
	"testing"
	"time"
)

func TestMR4AnAnnouncedOvulationCountsAsOneHeldBack(t *testing.T) {
	user := regularWebhookUser()
	logs := webhookReminderCycleLogs(t, "2026-03-01")
	now := mustParseWebhookReminderDay(t, "2026-03-28", time.UTC)
	ovulation, ok := findDueReminder(DecideDueReminders(user, enabledWebhookSettings(14), logs, now, time.UTC), DueReminderTypeOvulation)
	if !ok {
		t.Fatal("fixture: the ovulation reminder is not due")
	}

	settings := enabledWebhookSettings(14)
	settings.OvulationWatermark = &ovulation.CycleAnchor
	if _, held := decideDueReminders(user, settings, logs, now, time.UTC); held != 1 {
		t.Fatalf("%d reminders held back as already sent, want 1", held)
	}
}

// Cycles of 26, 28, 28 and 34 days, read on cycle day 29 with the window open.
func TestMR4AReminderSentForTheWindowsLastDayCoversTheWindow(t *testing.T) {
	user := irregularVerdictUser(true)
	logs := irregularVerdictLogs(0, 26, 54, 82, 116)
	now := irregularVerdictBase.AddDate(0, 0, 116+28)
	window, ok := findDueReminder(DecideDueReminders(user, enabledWebhookSettings(3), logs, now, time.UTC), DueReminderTypePeriod)
	if !ok || window.EventDateEnd.IsZero() {
		t.Fatalf("fixture: no open start window to announce, got %+v", window)
	}

	for name, tc := range map[string]struct {
		sent time.Time
		due  bool
	}{
		"on its last day":  {window.EventDateEnd, false},
		"the day after it": {window.EventDateEnd.AddDate(0, 0, 1), true},
	} {
		settings := enabledWebhookSettings(3)
		settings.PeriodWatermark = &tc.sent
		if _, due := findDueReminder(DecideDueReminders(user, settings, logs, now, time.UTC), DueReminderTypePeriod); due != tc.due {
			t.Errorf("a reminder recorded %s: due again %t, want %t", name, due, tc.due)
		}
	}
}
