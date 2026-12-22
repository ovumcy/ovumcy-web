package services

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ASVS V2.1.1, V2.1.2 and V2.1.3: docs/security/validation-reference.md states
// the rules and limits the services enforce. A constant that moves without the
// document fails here.
func TestASVS_V2_1_3_ValidationReferenceStatesTheEnforcedLimits(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "security", "validation-reference.md"))
	if err != nil {
		t.Fatalf("read the validation reference: %v", err)
	}
	document := strings.Join(strings.Fields(string(raw)), " ")

	entries := fmt.Sprintf("%d %03d", MaxImportEntries/1000, MaxImportEntries%1000)
	for _, want := range []string{
		fmt.Sprintf("| Display name | Up to %d characters;", maxSettingsDisplayNameLength),
		fmt.Sprintf("| Calendar day | `YYYY-MM-DD`, %s to %s |", DayDateMin, DayDateMax),
		fmt.Sprintf("| Mood | %d to %d,", MinDayMood, MaxDayMood),
		fmt.Sprintf("| Temperature | %.1f to %.1f °C,", MinDayBBTCelsius, MaxDayBBTCelsius),
		fmt.Sprintf("| Day notes | Up to %d characters | Cut to %d |", MaxDayNotesLength, MaxDayNotesLength),
		fmt.Sprintf("| Symptom name | Up to %d characters;", maxSymptomNameLength),
		fmt.Sprintf("| Symptom icon | Up to %d characters;", maxSymptomIconLength),
		fmt.Sprintf("| Cycle length | %d to %d days |", ClampOnboardingCycleLength(0), ClampOnboardingCycleLength(1000)),
		fmt.Sprintf("| Period length | %d to %d days |", ClampOnboardingPeriodLength(0), ClampOnboardingPeriodLength(1000)),
		fmt.Sprintf("| Reminder lead time | %d to %d days |", MinReminderLeadDays, MaxReminderLeadDays),
		fmt.Sprintf("| Cycle-day reminder | Day %d to %d, hour 0 to 23, label up to %d characters",
			models.CycleDayReminderMinDay, models.CycleDayReminderMaxDay, models.CycleDayReminderLabelMaxRunes),
		fmt.Sprintf("The period must be at least %d days shorter than the cycle.", minCycleReserveDays),
		fmt.Sprintf("Settings accepts the last %d days, onboarding the last %d.", SettingsCycleStartWindowDays, OnboardingStartDateWindowDays),
		fmt.Sprintf("Neither can be newly recorded more than %d days ahead.", ManualCycleStartFutureDays()),
		fmt.Sprintf("| Request | Day records in one restore | %s |", entries),
		fmt.Sprintf("| Account | Custom symptoms, hidden ones included | %d |", MaxCustomSymptomsPerOwner),
		fmt.Sprintf("| Account | Cycle-day reminders | %d |", models.CycleDayReminderMaxPerOwner),
		fmt.Sprintf("| Session | Time without use | %.0f minutes, or %.0f days with \"Remember me\", by default;",
			DefaultSessionIdleTimeout.Minutes(), DefaultRememberedSessionIdleTimeout.Hours()/24),
	} {
		if !strings.Contains(document, want) {
			t.Errorf("the validation reference does not state %q", want)
		}
	}
}
