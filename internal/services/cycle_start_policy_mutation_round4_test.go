package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The implantation hint for a day is read off the history up to the day before
// it. Three signals inside that history withhold it, and each has to be read as
// of that day and no other.
func TestMR4TheImplantationHintIsReadAsOfTheDayBefore(t *testing.T) {
	user := &models.User{CycleLength: 28}
	previousStart := mustParseCycleStartPolicyDay(t, "2026-02-26")
	targetDay := mustParseCycleStartPolicyDay(t, "2026-03-17")
	hint := func(extra ...models.DailyLog) bool {
		_, ok := potentialImplantationGapDays(user, append(observedCyclesBefore(previousStart), extra...), targetDay, previousStart)
		return ok
	}
	if !hint() {
		t.Fatal("no hint six days after the ovulation")
	}

	// The bleed on the day itself would end the pause it is asked about.
	positive := models.DailyLog{Date: targetDay.AddDate(0, 0, -3), PregnancyTest: models.PregnancyTestPositive}
	bleed := models.DailyLog{Date: targetDay, IsPeriod: true, Flow: models.FlowMedium, CycleStart: true}
	if hint(positive, bleed) {
		t.Error("a hint counted from an ovulation the pregnancy pause withholds")
	}

	spotting := func(daysBefore int) models.DailyLog {
		return models.DailyLog{Date: targetDay.AddDate(0, 0, -daysBefore), IsPeriod: true, Flow: models.FlowSpotting}
	}
	if hint(spotting(2)) {
		t.Error("a hint beside bleeding on the day before the history ends")
	}
	if !hint(spotting(3)) {
		t.Error("bleeding two days before the history ends still withholds the hint")
	}
}

// With lengths 30, 45 and 45 the ovulation is placed from the median of 45 while
// the average is 40, so the hint's days run past the length after which every
// projection is withheld.
func TestMR4TheImplantationHintStopsWhenTheCycleIsLate(t *testing.T) {
	previousStart := mustParseCycleStartPolicyDay(t, "2026-05-01")
	var logs []models.DailyLog
	for _, daysBefore := range []int{120, 90, 45, 0} {
		for offset := range 5 {
			logs = append(logs, models.DailyLog{Date: previousStart.AddDate(0, 0, offset-daysBefore), IsPeriod: true, Flow: models.FlowMedium, CycleStart: offset == 0})
		}
	}
	for cycleDay, want := range map[int]bool{40: true, 41: false, 42: false} {
		if _, ok := potentialImplantationGapDays(&models.User{}, logs, previousStart.AddDate(0, 0, cycleDay-1), previousStart); ok != want {
			t.Errorf("cycle day %d: hint %t, want %t", cycleDay, ok, want)
		}
	}
}

// Midnight in Auckland is still the previous day in UTC, so a gap counted there
// is a day short of the one the owner sees.
func TestMR4TheCycleStartQuestionCountsTheOwnersDays(t *testing.T) {
	auckland, err := time.LoadLocation("Pacific/Auckland")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	logs := []models.DailyLog{{Date: mustParseCycleStartPolicyDay(t, "2026-02-14"), IsPeriod: true, CycleStart: true}}
	for gap, want := range map[int]bool{manualCycleStartSuggestionGapDays - 1: false, manualCycleStartSuggestionGapDays: true} {
		day := time.Date(2026, time.February, 14+gap, 0, 0, 0, 0, auckland)
		if got := ShouldAskCycleStartQuestion(&models.User{}, logs, models.DailyLog{}, day, day.Add(20*time.Hour), auckland); got != want {
			t.Errorf("%d days after the last start: asked %t, want %t", gap, got, want)
		}
	}
}
