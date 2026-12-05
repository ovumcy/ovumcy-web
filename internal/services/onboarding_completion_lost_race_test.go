package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// errCompletionMatchedNoRow is the repository's refusal of a completion whose
// owner-in-onboarding guard matched no row.
var errCompletionMatchedNoRow = models.ErrUserOwnerRequired

// completedMeanwhileRepo refuses the completion write as the repository does
// for an account a concurrent completion already finished, and from then on
// serves that finished account.
type completedMeanwhileRepo struct {
	*stubOnboardingRepo
}

func (repo completedMeanwhileRepo) CompleteOnboarding(ctx context.Context, userID uint, start *time.Time, fillEndDay time.Time, autoPeriodFill bool, language string, weekStart string) error {
	_ = repo.stubOnboardingRepo.CompleteOnboarding(ctx, userID, start, fillEndDay, autoPeriodFill, language, weekStart)
	repo.user.OnboardingCompleted = true
	return errCompletionMatchedNoRow
}

// A completion whose final write lost to another completion reads as
// ErrOnboardingCompletionNotNeeded, which the handlers answer as success.
func TestCompletionLosingToAnotherCompletionIsNotNeeded(t *testing.T) {
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		user     models.User
		complete func(*OnboardingService) error
	}{
		"with a start": {
			user: models.User{Role: models.RoleOwner, LastPeriodStart: &start, CycleLength: 28, PeriodLength: 5},
			complete: func(service *OnboardingService) error {
				_, err := service.CompleteOnboardingForUser(context.Background(), onboardingFixtureUserID, start.AddDate(0, 0, 8), time.UTC, "en")
				return err
			},
		},
		"start skipped": {
			user: models.User{Role: models.RoleOwner},
			complete: func(service *OnboardingService) error {
				_, err := service.CompleteOnboardingSkippingStart(context.Background(), onboardingFixtureUserID, start, time.UTC, "en")
				return err
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			stub := &stubOnboardingRepo{user: tc.user}
			err := tc.complete(NewOnboardingService(completedMeanwhileRepo{stub}))
			if !stub.completeCalled {
				t.Fatal("expected the completion write to run")
			}
			if !errors.Is(err, ErrOnboardingCompletionNotNeeded) {
				t.Fatalf("expected ErrOnboardingCompletionNotNeeded, got %v", err)
			}
		})
	}

	stub := &stubOnboardingRepo{user: models.User{Role: models.RoleOwner, LastPeriodStart: &start}, completeErr: errCompletionMatchedNoRow}
	if _, err := NewOnboardingService(stub).CompleteOnboardingForUser(context.Background(), onboardingFixtureUserID, start, time.UTC, "en"); !errors.Is(err, errCompletionMatchedNoRow) {
		t.Fatalf("a refusal on an account still in onboarding must surface as is, got %v", err)
	}
}
