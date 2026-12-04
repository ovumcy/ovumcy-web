package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Every legacy value maps onto a pair that derives back to it: the migration
// 051 mapping changes no stored day's one-field value, so no estimate moves.
func TestLegacyCervicalMucusRoundTripsThroughThePair(t *testing.T) {
	for _, legacy := range []string{models.CervicalMucusNone, models.CervicalMucusDry, models.CervicalMucusMoist, models.CervicalMucusCreamy, models.CervicalMucusEggWhite} {
		sensation, appearance := legacyMucusPair(legacy)
		if got := DeriveCervicalMucus(sensation, appearance); got != legacy {
			t.Errorf("%q -> (%q, %q) -> %q", legacy, sensation, appearance, got)
		}
	}
}

// The peak is the more fertile of the two observations: a wet sensation or a
// clear, stretchy appearance, whatever the other half says.
func TestPeakMucusIsTheMoreFertileOfTheTwoObservations(t *testing.T) {
	for _, tc := range []struct {
		sensation, appearance string
		peak                  bool
		legacy                string
	}{
		{models.MucusSensationWet, models.MucusAppearanceNone, true, models.CervicalMucusEggWhite},
		{models.MucusSensationDry, models.MucusAppearanceStretchy, true, models.CervicalMucusEggWhite},
		{models.MucusSensationWet, models.MucusAppearanceCreamy, true, models.CervicalMucusEggWhite},
		{models.MucusSensationMoist, models.MucusAppearanceCreamy, false, models.CervicalMucusCreamy},
		{models.MucusSensationMoist, models.MucusAppearanceNone, false, models.CervicalMucusMoist},
		{models.MucusSensationNone, models.MucusAppearanceNone, false, models.CervicalMucusNone},
	} {
		if got := IsPeakMucus(tc.sensation, tc.appearance); got != tc.peak {
			t.Errorf("IsPeakMucus(%q, %q) = %v, want %v", tc.sensation, tc.appearance, got, tc.peak)
		}
		if got := DeriveCervicalMucus(tc.sensation, tc.appearance); got != tc.legacy {
			t.Errorf("DeriveCervicalMucus(%q, %q) = %q, want %q", tc.sensation, tc.appearance, got, tc.legacy)
		}
	}
}

// A wet sensation alone, which the one-field enum could not record, anchors the
// mucus fallback of the ovulation estimate exactly as clear, stretchy mucus does.
func TestMucusOvulationEstimateReadsAWetSensationAsThePeak(t *testing.T) {
	cycleStart := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	nextStart := cycleStart.AddDate(0, 0, 28)
	peak := cycleStart.AddDate(0, 0, 13)
	for name, entry := range map[string]models.DailyLog{
		"wet sensation":     {Date: peak, MucusSensation: models.MucusSensationWet, MucusAppearance: models.MucusAppearanceNone},
		"stretchy":          {Date: peak, MucusSensation: models.MucusSensationNone, MucusAppearance: models.MucusAppearanceStretchy},
		"legacy row only":   {Date: peak, CervicalMucus: models.CervicalMucusEggWhite},
		"creamy is no peak": {Date: peak, MucusSensation: models.MucusSensationMoist, MucusAppearance: models.MucusAppearanceCreamy},
	} {
		got := inferPeakMucusOvulationDate([]models.DailyLog{entry}, cycleStart, nextStart, time.UTC)
		if name == "creamy is no peak" {
			if !got.IsZero() {
				t.Errorf("%s: expected no estimate, got %s", name, got)
			}
			continue
		}
		if want := peak.AddDate(0, 0, 1); !got.Equal(want) {
			t.Errorf("%s: expected ovulation the day after the peak (%s), got %s", name, want, got)
		}
	}
}

// A write naming only cervical_mucus (an older API client) is mapped onto the
// pair; a write naming the pair derives cervical_mucus and wins over it.
func TestDayInputSettlesTheMucusPairAndTheDerivedField(t *testing.T) {
	legacyOnly, err := NormalizeDayEntryInput(DayEntryInput{Flow: models.FlowNone, CervicalMucus: models.CervicalMucusEggWhite})
	if err != nil {
		t.Fatalf("legacy-only write: %v", err)
	}
	if legacyOnly.MucusSensation != models.MucusSensationNone || legacyOnly.MucusAppearance != models.MucusAppearanceStretchy || legacyOnly.CervicalMucus != models.CervicalMucusEggWhite {
		t.Fatalf("legacy-only write: got %+v", legacyOnly)
	}

	pair, err := NormalizeDayEntryInput(DayEntryInput{Flow: models.FlowNone, CervicalMucus: models.CervicalMucusDry, MucusSensation: models.MucusSensationWet})
	if err != nil {
		t.Fatalf("pair write: %v", err)
	}
	if pair.MucusSensation != models.MucusSensationWet || pair.MucusAppearance != models.MucusAppearanceNone || pair.CervicalMucus != models.CervicalMucusEggWhite {
		t.Fatalf("pair write: got %+v", pair)
	}

	for _, input := range []DayEntryInput{{Flow: models.FlowNone, MucusSensation: "slimy"}, {Flow: models.FlowNone, MucusAppearance: "eggwhite"}} {
		if _, err := NormalizeDayEntryInput(input); err != ErrInvalidDayCervicalMucus {
			t.Errorf("expected %+v refused, got %v", input, err)
		}
	}
}

// A partial write naming one half keeps the other as stored and re-derives
// cervical_mucus from the merged pair.
func TestPatchDayEntryOfOneMucusHalfKeepsTheOther(t *testing.T) {
	logs := newDayLogRepositoryStub()
	service := NewDayService(logs, &dayUserRepositoryStub{})
	day := time.Date(2026, time.September, 7, 0, 0, 0, 0, time.UTC)
	seedPatchCycleStartDay(t, logs, day) // stored cervical_mucus creamy: appearance creamy

	saved, err := service.PatchDayEntryWithAutoFillAt(context.Background(), 10, day,
		DayEntryInput{MucusSensation: models.MucusSensationWet}, DayEntryFields{MucusSensation: true},
		DayEntryBase{}, time.Now(), time.UTC)
	if err != nil {
		t.Fatalf("patch sensation: %v", err)
	}
	if saved.MucusSensation != models.MucusSensationWet || saved.MucusAppearance != models.MucusAppearanceCreamy || saved.CervicalMucus != models.CervicalMucusEggWhite {
		t.Fatalf("expected wet + creamy deriving eggwhite, got %q %q %q", saved.MucusSensation, saved.MucusAppearance, saved.CervicalMucus)
	}
}

// Restore reads the pair a current file carries and maps cervical_mucus from a
// file written before migration 051.
func TestImportReadsTheMucusPairOrMapsTheLegacyField(t *testing.T) {
	current := normalizeImportEntryInput(ExportJSONEntry{CervicalMucus: models.CervicalMucusEggWhite, MucusSense: models.MucusSensationWet, MucusAppear: models.MucusAppearanceNone})
	if current.MucusSensation != models.MucusSensationWet || current.MucusAppearance != models.MucusAppearanceNone || current.CervicalMucus != models.CervicalMucusEggWhite {
		t.Fatalf("current file: got %q %q %q", current.MucusSensation, current.MucusAppearance, current.CervicalMucus)
	}
	legacy := normalizeImportEntryInput(ExportJSONEntry{CervicalMucus: models.CervicalMucusMoist})
	if legacy.MucusSensation != models.MucusSensationMoist || legacy.MucusAppearance != models.MucusAppearanceNone || legacy.CervicalMucus != models.CervicalMucusMoist {
		t.Fatalf("legacy file: got %q %q %q", legacy.MucusSensation, legacy.MucusAppearance, legacy.CervicalMucus)
	}
	foreign := normalizeImportEntryInput(ExportJSONEntry{CervicalMucus: models.CervicalMucusCreamy, MucusSense: "slimy"})
	if foreign.MucusSensation != models.MucusSensationNone || foreign.MucusAppearance != models.MucusAppearanceCreamy {
		t.Fatalf("an out-of-vocabulary half counts as absent: got %q %q", foreign.MucusSensation, foreign.MucusAppearance)
	}
}
