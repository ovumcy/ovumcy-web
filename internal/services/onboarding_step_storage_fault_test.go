package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// refusingOnboardingRepo answers every onboarding write with writeErr. From the
// first write on it serves a completed owner, as after a completion that
// committed in between, so the only thing that tells a lost race from a fault
// is the error itself.
type refusingOnboardingRepo struct {
	*stubOnboardingRepo
	writeErr error
}

func (repo refusingOnboardingRepo) refuse() error {
	repo.user.OnboardingCompleted = true
	return repo.writeErr
}

func (repo refusingOnboardingRepo) SaveOnboardingStep1(context.Context, uint, time.Time) error {
	return repo.refuse()
}

func (repo refusingOnboardingRepo) SaveOnboardingStep2(context.Context, uint, int, int, bool, bool, string) error {
	return repo.refuse()
}

func (repo refusingOnboardingRepo) ClearOnboardingStart(context.Context, uint) error {
	return repo.refuse()
}

func (repo refusingOnboardingRepo) CompleteOnboarding(context.Context, uint, *time.Time, time.Time, bool, string, string) error {
	return repo.refuse()
}

// TestOnboardingWriteFaultOnACompletedOwnerSurfacesAsItself: only the guard's
// own no-row refusal reads as a completion that won the race. A storage fault
// is returned as itself, so the handler logs it as the save error it is, even
// when the account reads as completed afterwards.
func TestOnboardingWriteFaultOnACompletedOwnerSurfacesAsItself(t *testing.T) {
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	errStorage := errors.New("database is locked")
	writes := map[string]func(*OnboardingService) error{
		"step 1": func(service *OnboardingService) error {
			return service.SaveStep1(context.Background(), onboardingFixtureUserID, start)
		},
		"step 1 skipped": func(service *OnboardingService) error {
			return service.SkipStep1(context.Background(), onboardingFixtureUserID)
		},
		"step 2": func(service *OnboardingService) error {
			_, _, err := service.SaveStep2(context.Background(), onboardingFixtureUserID, 28, 5, true, false, "")
			return err
		},
		"completion": func(service *OnboardingService) error {
			_, err := service.CompleteOnboardingForUser(context.Background(), onboardingFixtureUserID, start.AddDate(0, 0, 8), time.UTC, "en")
			return err
		},
	}
	for name, write := range writes {
		t.Run(name+"/storage fault", func(t *testing.T) {
			stub := &stubOnboardingRepo{user: models.User{Role: models.RoleOwner, LastPeriodStart: &start, CycleLength: 28, PeriodLength: 5}}
			err := write(NewOnboardingService(refusingOnboardingRepo{stubOnboardingRepo: stub, writeErr: errStorage}))
			if !errors.Is(err, errStorage) || errors.Is(err, ErrOnboardingCompletionNotNeeded) {
				t.Fatalf("expected the storage fault itself, got %v", err)
			}
		})
		t.Run(name+"/lost race", func(t *testing.T) {
			stub := &stubOnboardingRepo{user: models.User{Role: models.RoleOwner, LastPeriodStart: &start, CycleLength: 28, PeriodLength: 5}}
			err := write(NewOnboardingService(refusingOnboardingRepo{stubOnboardingRepo: stub, writeErr: models.ErrUserOwnerRequired}))
			if !errors.Is(err, ErrOnboardingCompletionNotNeeded) {
				t.Fatalf("expected ErrOnboardingCompletionNotNeeded, got %v", err)
			}
		})
	}
}
