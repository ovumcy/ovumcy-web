package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The page sends back the start it showed; a value that did not carry the stored
// date would let an outdated tab replace it.
func TestMR4TheStepOnePageCarriesTheStoredStart(t *testing.T) {
	start := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		user *models.User
		want string
	}{
		"a stored start": {&models.User{LastPeriodStart: &start}, "2026-03-10"},
		"no start":       {&models.User{}, ""},
		"no account":     {nil, ""},
	} {
		if got := OnboardingShownStart(tc.user); got != tc.want {
			t.Errorf("%s: shown start = %q, want %q", name, got, tc.want)
		}
	}
}
