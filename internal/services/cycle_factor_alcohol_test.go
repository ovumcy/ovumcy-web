package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// WEB-578: alcohol joins the closed factor catalog and, like illness and
// sleep_disruption, takes the day's reading out of shift detection only.
func TestAlcoholFactorIsACatalogKeyWithItsOwnLabels(t *testing.T) {
	normalized, allValid := NormalizeDayCycleFactorKeys([]string{" Alcohol ", models.CycleFactorStress})
	if !allValid || len(normalized) != 2 || normalized[0] != models.CycleFactorStress || normalized[1] != models.CycleFactorAlcohol {
		t.Fatalf("NormalizeDayCycleFactorKeys = %v (valid %t), want [stress alcohol]", normalized, allValid)
	}
	if got := DayCycleFactorTranslationKey(models.CycleFactorAlcohol); got != "dashboard.cycle_factors.alcohol" {
		t.Fatalf("translation key = %q", got)
	}
	if got := DayCycleFactorIcon(models.CycleFactorAlcohol); got == "•" {
		t.Fatal("alcohol fell through to the unknown-factor icon")
	}
	if got := csvCycleFactorLabel(models.CycleFactorAlcohol); got != "Alcohol" {
		t.Fatalf("CSV label = %q, want Alcohol", got)
	}
}

func TestAlcoholTaggedReadingLeavesTheDetectionSeriesOnly(t *testing.T) {
	tagged := models.DailyLog{BBT: new(36.5), CycleFactorKeys: []string{models.CycleFactorAlcohol}}
	if got := bbtDetectionExclusion(tagged); got != BBTExclusionDisturbed {
		t.Fatalf("bbtDetectionExclusion = %q, want %q", got, BBTExclusionDisturbed)
	}

	// The confirmed fixture's last elevated day tagged alcohol: the 3-day run
	// loses its third day, so nothing confirms.
	user, logs, stats, today := confirmedOvulationFixture(t)
	if _, ok := ConfirmedCurrentCycleOvulation(user, logs, stats, today, time.UTC); !ok {
		t.Fatal("fixture: the untagged series must confirm a shift")
	}
	for index := range logs {
		if CalendarDaysBetween(logs[index].Date, today) == 0 {
			logs[index].CycleFactorKeys = []string{models.CycleFactorAlcohol}
		}
	}
	if _, ok := ConfirmedCurrentCycleOvulation(user, logs, stats, today, time.UTC); ok {
		t.Fatal("an alcohol-tagged reading still counted as an elevated day")
	}
}
