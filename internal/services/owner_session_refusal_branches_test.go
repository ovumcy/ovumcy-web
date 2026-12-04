package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestOwnerSessionVersionForRefusesEveryUnmatchedSession pins each operand of
// the refusal on its own: a zero owner bound as zero is still refused, and the
// refusal is an error, never a zero version handed on as valid.
func TestOwnerSessionVersionForRefusesEveryUnmatchedSession(t *testing.T) {
	cases := map[string]struct {
		ctx    context.Context
		userID uint
	}{
		"no owner session":         {context.Background(), 7},
		"another owner's session":  {WithOwnerSession(context.Background(), 8, 2), 7},
		"zero owner bound as zero": {WithOwnerSession(context.Background(), 0, 2), 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			version, err := ownerSessionVersionFor(tc.ctx, tc.userID)
			if !errors.Is(err, ErrAuthSessionVersionChanged) || version != 0 {
				t.Fatalf("expected the refusal, got version=%d err=%v", version, err)
			}
		})
	}
	version, err := ownerSessionVersionFor(WithOwnerSession(context.Background(), 7, 3), 7)
	if err != nil || version != 3 {
		t.Fatalf("expected the session's version 3, got %d (%v)", version, err)
	}
}

type recordingReminderStore struct {
	CycleDayReminderStore
	writes int
}

func (store *recordingReminderStore) Create(context.Context, uint, models.CycleDayReminderInput) error {
	store.writes++
	return nil
}

func (store *recordingReminderStore) Update(context.Context, uint, uint, models.CycleDayReminderInput) error {
	store.writes++
	return nil
}

// TestCycleDayReminderWritesRunOnTheBoundStore: bound, a create and an edit run
// on the store bind yields for the request's session and never on the base
// store; a session that does not match, or a binder that yields no store, is
// refused before any write.
func TestCycleDayReminderWritesRunOnTheBoundStore(t *testing.T) {
	base, bound := &recordingReminderStore{}, &recordingReminderStore{}
	var boundFor [2]int
	service := NewCycleDayReminderService(base)
	service.BindOwnerSession(func(userID uint, sessionVersion int) CycleDayReminderStore {
		boundFor = [2]int{int(userID), sessionVersion}
		return bound
	})
	rule := models.CycleDayReminderInput{CycleDay: 4, RemindAtHour: 7}

	if err := service.Create(WithOwnerSession(context.Background(), 5, 3), 5, rule); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := service.Update(WithOwnerSession(context.Background(), 5, 3), 5, 1, rule); err != nil {
		t.Fatalf("update: %v", err)
	}
	if bound.writes != 2 || base.writes != 0 || boundFor != [2]int{5, 3} {
		t.Fatalf("expected both writes on the store bound for owner 5 at version 3, got bound=%d base=%d for=%v", bound.writes, base.writes, boundFor)
	}

	if err := service.Create(WithOwnerSession(context.Background(), 6, 3), 5, rule); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected another owner's session refused, got %v", err)
	}
	if err := service.Update(context.Background(), 5, 1, rule); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected a context without a session refused, got %v", err)
	}

	service.BindOwnerSession(func(uint, int) CycleDayReminderStore { return nil })
	if err := service.Create(WithOwnerSession(context.Background(), 5, 3), 5, rule); !errors.Is(err, errOwnerTxHandleUnsupported) {
		t.Fatalf("expected a binder yielding no store refused, got %v", err)
	}
	if bound.writes != 2 || base.writes != 0 {
		t.Fatalf("expected the refusals to write nothing, got bound=%d base=%d", bound.writes, base.writes)
	}
}

// TestUnboundSettingsAndSymptomServicesRefuseARequestSession: a service
// bootstrap left unbound refuses a context the session funnel bound, rather
// than writing without the check; without an owner session (a CLI, a unit
// test) it still runs.
func TestUnboundSettingsAndSymptomServicesRefuseARequestSession(t *testing.T) {
	request := WithOwnerSession(context.Background(), 1, 1)
	ran := false
	body := func() error { ran = true; return nil }

	settings := &SettingsService{}
	if err := settings.withinOwnerSession(request, 1, func(*SettingsService) error { return body() }); !errors.Is(err, errOwnerSessionUnbound) || ran {
		t.Fatalf("settings: expected the unbound refusal before the write, got err=%v ran=%v", err, ran)
	}
	symptoms := &SymptomService{}
	if err := symptoms.withinOwnerSession(request, 1, func(*SymptomService) error { return body() }); !errors.Is(err, errOwnerSessionUnbound) || ran {
		t.Fatalf("symptoms: expected the unbound refusal before the write, got err=%v ran=%v", err, ran)
	}

	if err := settings.withinOwnerSession(context.Background(), 1, func(*SettingsService) error { return body() }); err != nil || !ran {
		t.Fatalf("settings: expected a context without a session to run, got err=%v ran=%v", err, ran)
	}
	ran = false
	if err := symptoms.WithRepository(nil).withinOwnerSession(request, 1, func(*SymptomService) error { return body() }); err != nil || !ran {
		t.Fatalf("symptoms: expected a service scoped to a checked transaction to run, got err=%v ran=%v", err, ran)
	}
	if !errors.Is(ownerSessionRefusalOr(errOwnerSessionUnbound, ErrImportWriteFailed), ErrImportWriteFailed) {
		t.Fatal("expected the unbound refusal to stay a write fault, not a signed-out session")
	}
}

// TestOnboardingCompletionRecheckedUnderTheLock: an account a concurrent
// request already completed is refused inside the transaction, so the period
// is not seeded a second time.
func TestOnboardingCompletionRecheckedUnderTheLock(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	user := createDayServiceTestUser(t, database, "onboarding-recheck@example.com")
	start := startMoveDay(time.September, 14)
	if err := repositories.Users.UpdateByID(context.Background(), user.ID, map[string]any{
		"last_period_start":    start,
		"onboarding_completed": true,
	}); err != nil {
		t.Fatalf("save the completed account: %v", err)
	}
	service := NewOnboardingService(repositories.Users)
	now := time.Date(2026, time.October, 5, 12, 0, 0, 0, time.UTC)
	if _, err := service.CompleteOnboardingForUser(context.Background(), user.ID, now, time.UTC, ""); !errors.Is(err, ErrOnboardingCompletionNotNeeded) {
		t.Fatalf("expected the completed account refused, got %v", err)
	}
	if _, logs := withdrawReload(t, repositories, user.ID); len(logs) != 0 {
		t.Fatalf("expected no period seeded, got %d rows", len(logs))
	}
}
