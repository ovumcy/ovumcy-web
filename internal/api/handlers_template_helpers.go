package api

import (
	"html/template"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func newTemplateFuncMap() template.FuncMap {
	return template.FuncMap{
		"cycleStartReplaceDates": services.CycleStartReplaceDates,
		"cycleStartReplaceShown": services.CycleStartReplaceShown,
		"cycleStartReplaceList": func(messages map[string]string, language string, replaces []services.ReplacedCycleStart) string {
			dates := make([]string, 0, len(replaces))
			for _, replaced := range replaces {
				date := services.LocalizedDateDisplay(language, replaced.Date)
				if replaced.Uncertain {
					date += " (" + translateMessage(messages, "dashboard.cycle_start_uncertain") + ")"
				}
				dates = append(dates, date)
			}
			return strings.Join(dates, "; ")
		},
		"formatLocalizedDate": formatTemplateLocalizedDate,
		"formatFloat":         formatTemplateFloat,
		"formatNumber":        formatTemplateNumber,
		"formatQuantity":      formatTemplateQuantity,
		"isOwnerUser":         services.IsOwnerUser,
		"joinUnit":            services.JoinUnit,
		"unitSuffix":          services.UnitSuffix,
		"t": func(messages map[string]string, key string) string {
			return translateMessage(messages, key)
		},
		"tn": func(messages map[string]string, language string, key string, n int) string {
			return i18n.TranslatePlural(messages, language, key, n)
		},
		"phaseLabel": func(messages map[string]string, phase string) string {
			return translateMessage(messages, services.PhaseTranslationKey(phase))
		},
		"phaseIcon": services.PhaseIcon,
		// The completed-cycle floor the threshold sentences name through %d: one
		// source for every page.
		"cycleFloor": services.FertilityMinimumCycles,
		"observationBoundMessage": func(messages map[string]string, language string, key string) string {
			if value, ok := lookupObservationBoundMessage(messages, language, key); ok {
				return value
			}
			return key
		},
		"flowLabel": func(messages map[string]string, flow string) string {
			return translateMessage(messages, services.FlowTranslationKey(flow))
		},
		"sexActivityLabel": func(messages map[string]string, value string) string {
			return translateMessage(messages, services.SexActivityTranslationKey(value))
		},
		"mucusSensationLabel": func(messages map[string]string, value string) string {
			return translateMessage(messages, services.MucusSensationTranslationKey(value))
		},
		"mucusAppearanceLabel": func(messages map[string]string, value string) string {
			return translateMessage(messages, services.MucusAppearanceTranslationKey(value))
		},
		"dayMucusSensation":  services.DayMucusSensation,
		"dayMucusAppearance": services.DayMucusAppearance,
		"dayCervicalMucus":   services.DayCervicalMucus,
		"daySexActivity":     services.DaySexActivity,
		"dayPregnancyTest":   services.DayPregnancyTest,
		"dayLHTest":          services.DayLHTest,
		"dayFlow":            services.DayFlow,
		"dayBBTSite":         services.DayBBTSite,
		"usageGoalLabel": func(messages map[string]string, value string) string {
			return translateMessage(messages, services.UsageGoalTranslationKey(value))
		},
		"lhTestLabel": func(messages map[string]string, value string) string {
			return translateMessage(messages, services.LHTestTranslationKey(value))
		},
		"pregnancyTestLabel": func(messages map[string]string, value string) string {
			return translateMessage(messages, services.PregnancyTestTranslationKey(value))
		},
		"cycleFactorLabel": func(messages map[string]string, key string) string {
			translationKey := services.DayCycleFactorTranslationKey(key)
			if translationKey == "" {
				return key
			}
			return translateMessage(messages, translationKey)
		},
		"cycleFactorIcon": services.DayCycleFactorIcon,
		"symptomLabel": func(messages map[string]string, name string) string {
			key := services.BuiltinSymptomTranslationKey(name)
			if key == "" {
				return name
			}
			return translateMessage(messages, key)
		},
		"symptomShown":   services.SymptomNameShown,
		"hiddenDayKinds": hiddenDayKindLabels,
		"joinKinds":      func(kinds []string) string { return strings.Join(kinds, ",") },
		"moodScale":      services.DayMoodScale,
		// An off-scale value has no name key, and translateMessage answers an
		// empty key with an empty string — the no-data label is the caller's.
		"moodLabel": func(messages map[string]string, value int) string {
			return translateMessage(messages, services.MoodTranslationKey(value))
		},
		"moodLabelKey": services.MoodTranslationKey,
		"hasBBT": func(value *float64) bool {
			return value != nil && services.IsValidDayBBT(value)
		},
		"displayBBT":                services.FormatDayBBTForInputLocalized,
		"displayBBTTime":            services.FormatDayBBTTime,
		"temperatureInputSeparator": services.TemperatureInputSeparator,
		"displayBBTLocalized":       services.FormatDayBBTForDisplay,
		"temperatureUnitSymbol":     services.TemperatureUnitSymbol,
		"isActiveRoute":             isActiveTemplateRoute,
		"hasSymptom":                hasTemplateSymptom,
		"hasCycleFactor":            hasTemplateCycleFactor,
		"dismissibleStatusOK": func(messages map[string]string, message string) template.HTML {
			return httpx.DismissibleStatusOKTemplateHTML(message, localizedStatusDismissLabel(messages))
		},
		"toJSON": templateToJSON,
		"dict":   templateDict,
	}
}

func hasTemplateCycleFactor(selected map[string]bool, key string) bool {
	if len(selected) == 0 {
		return false
	}
	return selected[key]
}
