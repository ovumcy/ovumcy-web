package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestMR4AShownReminderSaveAcceptsBothEndsOfTheRange(t *testing.T) {
	for _, leadDays := range []int{MinReminderLeadDays, MaxReminderLeadDays} {
		users := newShownSettingsUsers(models.User{ReminderLeadDays: 7})
		if err := NewSettingsService(users).SaveShownReminderLeadDays(context.Background(), 1, 7, leadDays); err != nil || users.stored.ReminderLeadDays != leadDays {
			t.Errorf("%d days: err=%v stored=%d", leadDays, err, users.stored.ReminderLeadDays)
		}
	}
}

// A page's cycle save writes what the owner changed on it, and refuses to write
// over a value stored since the page was rendered.
func TestMR4AShownCycleSaveWritesTheChangeAndRefusesAnOutdatedPage(t *testing.T) {
	shown := 28
	save := func(users *shownSettingsUsers) error {
		return NewSettingsService(users).SaveCycleSettings(context.Background(), 1, CycleSettingsUpdate{
			Present: CycleSettingsMembers{CycleLength: true}, CycleLength: 30,
			Base: CycleSettingsBase{CycleLength: &shown},
		})
	}

	users := newShownSettingsUsers(models.User{CycleLength: 28, PeriodLength: 5})
	if err := save(users); err != nil || users.writes != 1 || users.updates["cycle_length"] != 30 {
		t.Fatalf("a change: err=%v writes=%d updates=%v", err, users.writes, users.updates)
	}
	users = newShownSettingsUsers(models.User{CycleLength: 31, PeriodLength: 5})
	if err := save(users); !errors.Is(err, ErrSettingsChangedSinceShown) || users.writes != 0 {
		t.Fatalf("a length stored since: err=%v writes=%d", err, users.writes)
	}
}

// Clearing the start is held to the start the page showed, like moving it.
func TestMR4ClearingAPeriodStartMovedSinceShownIsRefused(t *testing.T) {
	stored := time.Date(2026, time.February, 10, 0, 0, 0, 0, time.UTC)
	clearing := func(shown string) (*startMoveSettingsRepo, error) {
		repo := newStartMoveSettingsRepo(models.User{LastPeriodStart: &stored})
		return repo, NewSettingsService(repo).SaveCycleSettings(context.Background(), 42, CycleSettingsUpdate{
			LastPeriodStartSet: true, LastPeriodStartShown: &shown, LastPeriodStartStored: &shown,
		})
	}

	repo, err := clearing("2026-02-08")
	if !errors.Is(err, ErrSettingsPeriodStartMoved) {
		t.Fatalf("a start moved since: err=%v", err)
	}
	assertNoSettingsWrite(t, repo)

	repo, err = clearing("2026-02-10")
	if value, written := repo.updates["last_period_start"]; err != nil || !written || value != nil {
		t.Fatalf("the start the page showed: err=%v updates=%v", err, repo.updates)
	}
}

// Under an owner session the save runs on a copy of the service bound to the
// transaction. That copy reads the owner's days too: without them a corrected
// start would keep the old start's filled days as a second period.
func TestMR4AStartCorrectionUnderAnOwnerSessionReadsTheDays(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	userID := createDayServiceTestUser(t, database, "mr4-start-correction@example.com").ID
	onboarded, moved := startMoveDay(time.October, 3), startMoveDay(time.September, 6)
	if err := repositories.Users.UpdateByID(context.Background(), userID, map[string]any{"auto_period_fill": true, "onboarding_completed": false}); err != nil {
		t.Fatalf("enable auto-fill: %v", err)
	}
	if err := repositories.Users.CompleteOnboarding(context.Background(), userID, &onboarded, onboarded.AddDate(0, 0, 4), true, "", ""); err != nil {
		t.Fatalf("complete onboarding: %v", err)
	}
	periodDaysInOctober := func() int {
		t.Helper()
		logs, err := repositories.DailyLogs.ListByUser(context.Background(), userID)
		if err != nil {
			t.Fatalf("list logs: %v", err)
		}
		count := 0
		for _, entry := range logs {
			if entry.IsPeriod && entry.Date.Month() == time.October {
				count++
			}
		}
		return count
	}
	if filled := periodDaysInOctober(); filled != 5 {
		t.Fatalf("onboarding filled %d days, want 5", filled)
	}

	service := boundSettingsService(database)
	shown := CalendarDayKey(onboarded)
	correct := func(days *PageStartDays) error {
		return service.SaveCycleSettings(ownerCtx(userID), userID, CycleSettingsUpdate{
			LastPeriodStartSet: true, LastPeriodStart: &moved,
			LastPeriodStartShown: &shown, LastPeriodStartStored: &shown, StartDays: days,
		})
	}
	if err := correct(&PageStartDays{Sent: "days as they were before"}); !errors.Is(err, ErrSettingsStartDaysChanged) || periodDaysInOctober() != 5 {
		t.Fatalf("days changed since they were shown: err=%v, %d of 5 left", err, periodDaysInOctober())
	}
	if err := correct(nil); err != nil || periodDaysInOctober() != 0 {
		t.Fatalf("the correction: err=%v, %d days of the old fill left", err, periodDaysInOctober())
	}
}
