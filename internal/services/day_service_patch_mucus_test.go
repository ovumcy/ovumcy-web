package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func seedPatchMucusPairDay(logs *dayLogRepositoryStub, day time.Time) {
	logs.entries[logs.dayKey(day)] = models.DailyLog{
		ID:              1,
		UserID:          10,
		Date:            day,
		CervicalMucus:   models.CervicalMucusEggWhite,
		MucusSensation:  models.MucusSensationWet,
		MucusAppearance: models.MucusAppearanceCreamy,
	}
	logs.nextID = 2
}

func patchLegacyMucus(t *testing.T, value string) models.DailyLog {
	t.Helper()
	logs := newDayLogRepositoryStub()
	service := NewDayService(logs, &dayUserRepositoryStub{})
	day := time.Date(2026, time.September, 7, 0, 0, 0, 0, time.UTC)
	seedPatchMucusPairDay(logs, day)
	saved, err := service.PatchDayEntryWithAutoFillAt(context.Background(), 10, day,
		DayEntryInput{CervicalMucus: value}, DayEntryFields{CervicalMucus: true}, DayEntryBase{}, time.Now(), time.UTC)
	if err != nil {
		t.Fatalf("PatchDayEntryWithAutoFillAt(cervical_mucus=%q) unexpected error: %v", value, err)
	}
	return saved
}

func TestPatchLegacyMucusEchoingTheStoredValueKeepsThePair(t *testing.T) {
	for _, value := range []string{models.CervicalMucusEggWhite, " EggWhite "} {
		saved := patchLegacyMucus(t, value)
		if saved.MucusSensation != models.MucusSensationWet || saved.MucusAppearance != models.MucusAppearanceCreamy ||
			saved.CervicalMucus != models.CervicalMucusEggWhite {
			t.Fatalf("cervical_mucus=%q: expected wet+creamy (eggwhite) kept, got %q+%q (%q)",
				value, saved.MucusSensation, saved.MucusAppearance, saved.CervicalMucus)
		}
	}
}

func TestPatchLegacyMucusRefusesAnInvalidValueOnADayWithoutMucus(t *testing.T) {
	logs := newDayLogRepositoryStub()
	service := NewDayService(logs, &dayUserRepositoryStub{})
	day := time.Date(2026, time.September, 7, 0, 0, 0, 0, time.UTC)
	logs.entries[logs.dayKey(day)] = models.DailyLog{ID: 1, UserID: 10, Date: day, Notes: "keep me"}
	logs.nextID = 2
	if _, err := service.PatchDayEntryWithAutoFillAt(context.Background(), 10, day,
		DayEntryInput{CervicalMucus: "bogus"}, DayEntryFields{CervicalMucus: true}, DayEntryBase{}, time.Now(), time.UTC); err == nil {
		t.Fatal("expected an invalid cervical_mucus to be refused even though it normalizes to the stored none")
	}
	if kept := logs.entries[logs.dayKey(day)]; kept.Notes != "keep me" {
		t.Fatalf("expected the stored day untouched, got notes=%q", kept.Notes)
	}
}

func TestPatchLegacyMucusNamingAnotherValueReplacesThePair(t *testing.T) {
	saved := patchLegacyMucus(t, models.CervicalMucusDry)
	if saved.MucusSensation != models.MucusSensationDry || saved.MucusAppearance != models.MucusAppearanceNone ||
		saved.CervicalMucus != models.CervicalMucusDry {
		t.Fatalf("expected the pair mapped from dry, got %q+%q (%q)", saved.MucusSensation, saved.MucusAppearance, saved.CervicalMucus)
	}
}
