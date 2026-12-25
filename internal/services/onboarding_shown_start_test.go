package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A read the check cannot make is returned as itself and nothing is written:
// the step is never taken as unchanged.
func TestOnboardingShownStartReadFaultWritesNothing(t *testing.T) {
	errStorage := errors.New("database is locked")
	stored := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	stub := &stubOnboardingRepo{findErr: errStorage, user: models.User{Role: models.RoleOwner, LastPeriodStart: &stored}}
	// The write itself would succeed, so only the read can be what stops it.
	service := NewOnboardingService(stub)

	if err := service.SkipStep1(context.Background(), onboardingFixtureUserID, "2026-03-02"); !errors.Is(err, errStorage) {
		t.Fatalf("SkipStep1: %v", err)
	}
	if err := service.SaveStep1(context.Background(), onboardingFixtureUserID, stored.AddDate(0, 0, 3), "2026-03-02"); !errors.Is(err, errStorage) {
		t.Fatalf("SaveStep1: %v", err)
	}
	if stub.clearCalled || !stub.step1Start.IsZero() {
		t.Fatalf("a step was written after a failed read: cleared %v, start %v", stub.clearCalled, stub.step1Start)
	}
}

func TestOnboardingShownStartOfNoUserIsEmpty(t *testing.T) {
	if got := OnboardingShownStart(nil); got != "" {
		t.Fatalf("OnboardingShownStart(nil) = %q", got)
	}
}

// A completion that committed after the handler's check is answered as before,
// however old the page is: the check leaves it to the write's own refusal.
func TestOnboardingShownStartLeavesACompletedAccountToTheWrite(t *testing.T) {
	stored := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	stub := &stubOnboardingRepo{user: models.User{Role: models.RoleOwner, OnboardingCompleted: true, LastPeriodStart: &stored}}
	service := NewOnboardingService(refusingOnboardingRepo{stubOnboardingRepo: stub, writeErr: models.ErrUserOwnerRequired})

	err := service.SaveStep1(context.Background(), onboardingFixtureUserID, stored.AddDate(0, 0, 3), "")
	if !errors.Is(err, ErrOnboardingCompletionNotNeeded) {
		t.Fatalf("expected ErrOnboardingCompletionNotNeeded, got %v", err)
	}
}
