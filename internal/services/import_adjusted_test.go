package services

import (
	"strings"
	"testing"
)

func TestImportEntryAdjustedCountsEachDroppedValue(t *testing.T) {
	cases := map[string]ExportJSONEntry{
		"flow off period": {Flow: "heavy"},
		"mood":            {MoodRating: 99},
		"bbt":             {BBT: new(99.0)},
		"bbt excluded":    {BBTExcluded: true},
		"bbt time":        {BBT: new(36.6), BBTTime: "25:99"},
		"bbt site":        {BBTSite: "oral"},
		"new thermometer": {NewThermo: true},
		"cycle start":     {CycleStart: true},
		"uncertain":       {IsUncertain: true},
		"notes":           {Notes: strings.Repeat("a", MaxDayNotesLength+1)},
	}
	for name, entry := range cases {
		if !importEntryVocabularyValid(entry) {
			t.Errorf("%s: rejected, so never counted as adjusted", name)
		}
		if !importEntryAdjusted(entry, normalizeImportEntryInput(entry)) {
			t.Errorf("%s: dropped value not counted as adjusted", name)
		}
	}
}

func TestImportEntryAdjustedIgnoresAbsentAndValidValues(t *testing.T) {
	cases := map[string]ExportJSONEntry{
		"empty":                      {},
		"legacy mucus beside a pair": {MucusSense: "dry", MucusAppear: "none", CervicalMucus: "??"},
		"whitespace-only notes":      {Notes: "  \r\n\t "},
		"neutral words": {
			Flow: "none", SexActivity: "none", CervicalMucus: "none",
			PregnancyTest: "none", LHTest: "none",
		},
		"full valid day": {
			Period: true, CycleStart: true, IsUncertain: true, Flow: " Heavy ",
			MoodRating: 3, SexActivity: "protected", BBT: new(36.65), BBTExcluded: true,
			BBTTime: "06:30", BBTSite: "oral", NewThermo: true, PregnancyTest: "negative",
			CycleFactors: []string{"stress", ""}, Notes: strings.Repeat("a", MaxDayNotesLength),
		},
	}
	for name, entry := range cases {
		if !importEntryVocabularyValid(entry) {
			t.Errorf("%s: rejected as out of vocabulary", name)
		}
		if importEntryAdjusted(entry, normalizeImportEntryInput(entry)) {
			t.Errorf("%s: counted as adjusted", name)
		}
	}
}
