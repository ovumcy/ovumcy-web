package services

import (
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Cervical mucus is recorded as two observations (WEB-586, migration 051): the
// sensation and the appearance. cervical_mucus is written from the pair on
// every save (DeriveCervicalMucus) so export, restore and readers of the one
// field keep working; a write that names only cervical_mucus is mapped onto
// the pair (legacyMucusPair), the same mapping migration 051 applied.

func NormalizeDayMucusSensation(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.MucusSensationDry:
		return models.MucusSensationDry
	case models.MucusSensationMoist:
		return models.MucusSensationMoist
	case models.MucusSensationWet:
		return models.MucusSensationWet
	default:
		return models.MucusSensationNone
	}
}

func IsValidDayMucusSensation(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", models.MucusSensationNone, models.MucusSensationDry, models.MucusSensationMoist, models.MucusSensationWet:
		return true
	default:
		return false
	}
}

func NormalizeDayMucusAppearance(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.MucusAppearanceCreamy:
		return models.MucusAppearanceCreamy
	case models.MucusAppearanceStretchy:
		return models.MucusAppearanceStretchy
	default:
		return models.MucusAppearanceNone
	}
}

func IsValidDayMucusAppearance(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", models.MucusAppearanceNone, models.MucusAppearanceCreamy, models.MucusAppearanceStretchy:
		return true
	default:
		return false
	}
}

// legacyMucusPair maps one cervical_mucus value onto the pair: dry and moist
// are sensations, creamy and eggwhite appearances, none is nothing felt and
// nothing seen.
func legacyMucusPair(legacy string) (string, string) {
	switch NormalizeDayCervicalMucus(legacy) {
	case models.CervicalMucusDry:
		return models.MucusSensationDry, models.MucusAppearanceNone
	case models.CervicalMucusMoist:
		return models.MucusSensationMoist, models.MucusAppearanceNone
	case models.CervicalMucusCreamy:
		return models.MucusSensationNone, models.MucusAppearanceCreamy
	case models.CervicalMucusEggWhite:
		return models.MucusSensationNone, models.MucusAppearanceStretchy
	default:
		return models.MucusSensationNone, models.MucusAppearanceNone
	}
}

// DeriveCervicalMucus is the one-field value of a pair: its most fertile
// quality. Peak-type mucus (IsPeakMucus) reads eggwhite, so every reader of
// the one field keeps the peak; then creamy, moist, dry, none. It inverts
// legacyMucusPair for every legacy value.
func DeriveCervicalMucus(sensation string, appearance string) string {
	sensation = NormalizeDayMucusSensation(sensation)
	appearance = NormalizeDayMucusAppearance(appearance)
	switch {
	case IsPeakMucus(sensation, appearance):
		return models.CervicalMucusEggWhite
	case appearance == models.MucusAppearanceCreamy:
		return models.CervicalMucusCreamy
	case sensation == models.MucusSensationMoist:
		return models.CervicalMucusMoist
	case sensation == models.MucusSensationDry:
		return models.CervicalMucusDry
	default:
		return models.CervicalMucusNone
	}
}

// IsPeakMucus is the peak-type quality the ovulation estimate's mucus fallback
// reads: the more fertile of the two observations, a wet or slippery sensation
// or clear, stretchy mucus.
func IsPeakMucus(sensation string, appearance string) bool {
	return NormalizeDayMucusSensation(sensation) == models.MucusSensationWet ||
		NormalizeDayMucusAppearance(appearance) == models.MucusAppearanceStretchy
}

// storedDayMucus is a stored day's pair, normalized. A row whose pair reads
// none for both while cervical_mucus names an observation carries only the
// legacy field (a row built without the pair), so the pair is mapped from it.
func storedDayMucus(entry models.DailyLog) (string, string) {
	sensation := NormalizeDayMucusSensation(entry.MucusSensation)
	appearance := NormalizeDayMucusAppearance(entry.MucusAppearance)
	if sensation == models.MucusSensationNone && appearance == models.MucusAppearanceNone {
		return legacyMucusPair(entry.CervicalMucus)
	}
	return sensation, appearance
}

// DayHasPeakMucus reports whether a stored day recorded peak-type mucus.
func DayHasPeakMucus(entry models.DailyLog) bool {
	return IsPeakMucus(storedDayMucus(entry))
}

// normalizeDayMucusInput settles a write's three mucus values: a pair the
// write names wins, a write naming neither half is mapped from cervical_mucus,
// and cervical_mucus is then derived from the pair.
func normalizeDayMucusInput(input DayEntryInput) DayEntryInput {
	if strings.TrimSpace(input.MucusSensation) == "" && strings.TrimSpace(input.MucusAppearance) == "" {
		input.MucusSensation, input.MucusAppearance = legacyMucusPair(input.CervicalMucus)
	}
	input.MucusSensation = NormalizeDayMucusSensation(input.MucusSensation)
	input.MucusAppearance = NormalizeDayMucusAppearance(input.MucusAppearance)
	input.CervicalMucus = DeriveCervicalMucus(input.MucusSensation, input.MucusAppearance)
	return input
}

// DayMucusSensation and DayMucusAppearance are a stored day's pair for the day
// forms and summaries (storedDayMucus).
func DayMucusSensation(entry models.DailyLog) string {
	sensation, _ := storedDayMucus(entry)
	return sensation
}

func DayMucusAppearance(entry models.DailyLog) string {
	_, appearance := storedDayMucus(entry)
	return appearance
}

// DayCervicalMucus is a stored day's one-field value, derived from its pair,
// never the raw column: a row written before migration 052 may hold ' NONE '.
func DayCervicalMucus(entry models.DailyLog) string {
	return DeriveCervicalMucus(storedDayMucus(entry))
}
