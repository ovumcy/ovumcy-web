package services

import (
	"sort"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func RankSymptomsForEntryPicker(symptoms []models.SymptomType, logs []models.DailyLog) []models.SymptomType {
	if len(symptoms) < 2 || len(logs) == 0 {
		result := make([]models.SymptomType, len(symptoms))
		copy(result, symptoms)
		return result
	}

	counts := make(map[uint]int, len(symptoms))
	for _, logEntry := range logs {
		for _, symptomID := range uniqueSymptomIDs(logEntry.SymptomIDs) {
			counts[symptomID]++
		}
	}

	ranked := make([]models.SymptomType, len(symptoms))
	copy(ranked, symptoms)
	sort.SliceStable(ranked, func(i, j int) bool {
		return counts[ranked[i].ID] > counts[ranked[j].ID]
	})
	return ranked
}

// LoggedSymptoms is the day's own symptoms as the summary shows them: the
// picker list narrowed to the ids the day carries. An id with no symptom row
// behind it drops out, so a day whose only ids are unresolvable reads as a day
// without symptoms rather than as an empty list.
func LoggedSymptoms(symptoms []models.SymptomType, selectedIDs map[uint]bool) []models.SymptomType {
	logged := make([]models.SymptomType, 0, len(selectedIDs))
	for _, symptom := range symptoms {
		if selectedIDs[symptom.ID] {
			logged = append(logged, symptom)
		}
	}
	return logged
}

func SplitSymptomsForCollapsedPicker(symptoms []models.SymptomType, selectedIDs map[uint]bool, primaryLimit int) ([]models.SymptomType, []models.SymptomType) {
	if primaryLimit <= 0 || len(symptoms) == 0 {
		result := make([]models.SymptomType, len(symptoms))
		copy(result, symptoms)
		return result, []models.SymptomType{}
	}

	primary := make([]models.SymptomType, 0, primaryLimit)
	custom := make([]models.SymptomType, 0, len(symptoms))
	remaining := make([]models.SymptomType, 0, len(symptoms))
	deferred := make([]models.SymptomType, 0, len(symptoms))

	for _, symptom := range symptoms {
		if selectedIDs[symptom.ID] {
			primary = append(primary, symptom)
			continue
		}
		if shouldDeferSymptomFromPrimaryPath(symptom) {
			deferred = append(deferred, symptom)
			continue
		}
		if !symptom.IsBuiltin && symptom.IsActive() {
			custom = append(custom, symptom)
			continue
		}
		remaining = append(remaining, symptom)
	}

	for _, symptom := range custom {
		if len(primary) < primaryLimit {
			primary = append(primary, symptom)
			continue
		}
		remaining = append(remaining, symptom)
	}

	extra := make([]models.SymptomType, 0)
	for _, symptom := range remaining {
		if len(primary) < primaryLimit {
			primary = append(primary, symptom)
			continue
		}
		extra = append(extra, symptom)
	}
	extra = append(extra, deferred...)

	return primary, extra
}

func shouldDeferSymptomFromPrimaryPath(symptom models.SymptomType) bool {
	return symptom.IsBuiltin && BuiltinSymptomTranslationKey(symptom.Name) == "symptoms.mood_swings"
}
