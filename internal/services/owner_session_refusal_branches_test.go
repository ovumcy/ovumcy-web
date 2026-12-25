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

func (store *recordingReminderStore) ListByUser(context.Context, uint) ([]models.CycleDayReminder, error) {
	return nil, nil
}

func (store *recordingReminderStore) Create(context.Context, uint, models.CycleDayReminderInput, ...models.CycleDayReminderGuard) error {
	store.writes++
	return nil
}

func (store *recordingReminderStore) UpdateReportingLabelCleared(context.Context, uint, uint, models.CycleDayReminderInput, ...models.CycleDayReminderGuard) (bool, error) {
	store.writes++
	return false, nil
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

	onboarding := &OnboardingService{}
	if err := onboarding.withinOwnerSession(request, 1, func(*OnboardingService) error { return body() }); !errors.Is(err, errOwnerSessionUnbound) || ran {
		t.Fatalf("onboarding: expected the unbound refusal before the write, got err=%v ran=%v", err, ran)
	}
	days := &DayService{}
	if err := days.withinTransaction(request, 1, func(DayLogRepository) error { return body() }); !errors.Is(err, errOwnerSessionUnbound) || ran {
		t.Fatalf("days: expected the unbound refusal before the write, got err=%v ran=%v", err, ran)
	}
	imports := &ImportService{}
	if err := imports.withinTransaction(request, 1, func(DayLogRepository) error { return body() }); !errors.Is(err, errOwnerSessionUnbound) || ran {
		t.Fatalf("imports: expected the unbound refusal before the write, got err=%v ran=%v", err, ran)
	}
	reminders := NewCycleDayReminderService(&recordingReminderStore{})
	if err := reminders.withinOwnerSession(request, 1, func(CycleDayReminderStore) error { return body() }); !errors.Is(err, errOwnerSessionUnbound) || ran {
		t.Fatalf("fenced: expected the unbound refusal before the write, got err=%v ran=%v", err, ran)
	}

	if err := settings.withinOwnerSession(context.Background(), 1, func(*SettingsService) error { return body() }); err != nil || !ran {
		t.Fatalf("settings: expected a context without a session to run, got err=%v ran=%v", err, ran)
	}
	ran = false
	if err := symptoms.OnCheckedTransaction(nil).withinOwnerSession(request, 1, func(*SymptomService) error { return body() }); err != nil || !ran {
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

// lutealRefreshHandle is a checked transaction's handle that serves logs and
// records the luteal write.
type lutealRefreshHandle struct {
	DayLogRepository
	logs    []models.DailyLog
	listErr error
	written *int
}

func (handle *lutealRefreshHandle) ListByUser(context.Context, uint) ([]models.DailyLog, error) {
	return handle.logs, handle.listErr
}

func (handle *lutealRefreshHandle) UpdateLutealPhase(_ context.Context, _ uint, lutealPhase int) error {
	handle.written = &lutealPhase
	return nil
}

func (*lutealRefreshHandle) SetLongPeriodWarningCycleStart(context.Context, uint, time.Time) error {
	return nil
}

type lutealRefreshUsers struct {
	importStubUsers
	settings models.User
}

func (users lutealRefreshUsers) LoadSettingsByID(context.Context, uint) (models.User, error) {
	return users.settings, nil
}

// TestLutealRefreshReadsTheOwnerStartAndRefusesAFailedRead: the refresh counts
// the owner's stored start as a cycle boundary (without it these logs hold one
// cycle too few to refine), and a failed read of the logs is an error, never a
// silent skip.
func TestLutealRefreshReadsTheOwnerStartAndRefusesAFailedRead(t *testing.T) {
	origin := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := lutealRoundTripLogs(t, origin, 28, []int{15, 15}, lutealSignalBBT)
	withoutFirstStart := make([]models.DailyLog, 0, len(logs))
	for _, log := range logs {
		if log.IsPeriod && CalendarDaysBetween(origin, log.Date) < 7 {
			continue
		}
		withoutFirstStart = append(withoutFirstStart, log)
	}
	now := origin.AddDate(0, 0, 2*28+5).Add(9 * time.Hour)
	withStart := deriveUserLutealPhase(withoutFirstStart, now, time.UTC, BoundaryContext{OnboardingStart: origin})
	withoutStart := deriveUserLutealPhase(withoutFirstStart, now, time.UTC, BoundaryContext{})
	if withStart == withoutStart {
		t.Fatalf("fixture: the stored start must change the derived value, both gave %d", withStart)
	}

	handle := &lutealRefreshHandle{logs: withoutFirstStart}
	within := func(ctx context.Context, _ uint, fn func(DayLogRepository) error) error { return fn(handle) }
	users := lutealRefreshUsers{settings: models.User{LastPeriodStart: &origin}}
	if err := refreshLutealPhaseUnderOwnerSession(context.Background(), users, within, 1, now, time.UTC); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if handle.written == nil || *handle.written != withStart {
		t.Fatalf("expected the refresh to write %d from the stored start, got %v", withStart, handle.written)
	}

	failing := &lutealRefreshHandle{listErr: errors.New("read failed")}
	within = func(ctx context.Context, _ uint, fn func(DayLogRepository) error) error { return fn(failing) }
	if err := refreshLutealPhaseUnderOwnerSession(context.Background(), users, within, 1, now, time.UTC); err == nil || failing.written != nil {
		t.Fatalf("expected the failed read to refuse the write, got err=%v written=%v", err, failing.written)
	}
}
