package services

import (
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func PhaseTranslationKey(phase string) string {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "menstrual":
		return "phases.menstrual"
	case "follicular":
		return "phases.follicular"
	case "ovulation":
		return "phases.ovulation"
	case "luteal":
		return "phases.luteal"
	case "withheld":
		return "phases.withheld"
	default:
		return "phases.unknown"
	}
}

func FlowTranslationKey(flow string) string {
	switch strings.ToLower(strings.TrimSpace(flow)) {
	case models.FlowSpotting:
		return "dashboard.flow.spotting"
	case models.FlowLight:
		return "dashboard.flow.light"
	case models.FlowMedium:
		return "dashboard.flow.medium"
	case models.FlowHeavy:
		return "dashboard.flow.heavy"
	default:
		return "dashboard.flow.none"
	}
}

func SexActivityTranslationKey(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.SexActivityProtected:
		return "dashboard.sex.protected"
	case models.SexActivityUnprotected:
		return "dashboard.sex.unprotected"
	default:
		return "dashboard.sex.none"
	}
}

func MucusSensationTranslationKey(value string) string {
	switch NormalizeDayMucusSensation(value) {
	case models.MucusSensationDry:
		return "dashboard.mucus_sensation.dry"
	case models.MucusSensationMoist:
		return "dashboard.mucus_sensation.moist"
	case models.MucusSensationWet:
		return "dashboard.mucus_sensation.wet"
	default:
		return "dashboard.mucus_sensation.none"
	}
}

func MucusAppearanceTranslationKey(value string) string {
	switch NormalizeDayMucusAppearance(value) {
	case models.MucusAppearanceCreamy:
		return "dashboard.mucus_appearance.creamy"
	case models.MucusAppearanceStretchy:
		return "dashboard.mucus_appearance.stretchy"
	default:
		return "dashboard.mucus_appearance.none"
	}
}

func PregnancyTestTranslationKey(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.PregnancyTestNegative:
		return "dashboard.pregnancy_test.negative"
	case models.PregnancyTestPositive:
		return "dashboard.pregnancy_test.positive"
	default:
		return "dashboard.pregnancy_test.none"
	}
}

func LHTestTranslationKey(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.LHTestNegative:
		return "dashboard.lh_test.negative"
	case models.LHTestPositive:
		return "dashboard.lh_test.positive"
	default:
		return "dashboard.lh_test.none"
	}
}

// MoodTranslationKey names a step of the mood scale. The faces alone leave the
// scale to be guessed — two people picking the third one were recording
// different things — so every step carries a name, and the name is a catalogue
// key rather than a glyph or a fraction. A value outside the scale has no name;
// callers render their own no-data label for it.
func MoodTranslationKey(value int) string {
	switch value {
	case 1:
		return "dashboard.mood.very_low"
	case 2:
		return "dashboard.mood.low"
	case 3:
		return "dashboard.mood.neutral"
	case 4:
		return "dashboard.mood.good"
	case 5:
		return "dashboard.mood.very_good"
	default:
		return ""
	}
}

// PhaseIcon names the icon a phase is drawn with. The value is a key into the
// first-party icon set the templates render, not a glyph: emoji rendered as
// text were read out as page content ("cherry blossom", "maple leaf") and drew
// differently on every platform.
func PhaseIcon(phase string) string {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "menstrual":
		return "drop"
	case "follicular":
		return "sprout"
	case "ovulation":
		return "sun"
	case "luteal":
		return "leaf"
	// "withheld" is not a phase the app failed to work out, so it must not wear
	// the icon that says so. Falling through to the default put the label
	// "fertile details held back" beside the unknown glyph, which is the same
	// collapse of held-back into unknown the ribbon's own colours refuse.
	case "withheld":
		return "eye-off"
	default:
		return "sparkle"
	}
}
