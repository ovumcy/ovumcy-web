package i18n

import (
	"slices"
	"strings"
	"testing"
)

// Keys that print common.days_short straight after a count. A locale whose
// abbreviation already ends in a full stop ("d.", "дн.") must not add a second
// one after it.
var dayUnitSentenceKeys = []string{
	"stats.cycle_chart_summary",
	"stats.cycle_chart_summary_no_baseline",
	"stats.cycle_chart_summary_uniform",
	"stats.cycle_stack_row_summary",
}

// The plural families of the same kind, held under one key per plural category.
var dayUnitSentenceFamilies = []string{
	"stats.cycle_chart_summary_window",
	"stats.cycle_chart_summary_window_uniform",
}

func TestDayUnitSentencesPrintNoDoubledFullStop(t *testing.T) {
	locales := mustLoadAllLocaleMessages(t)
	checked := 0
	for language, messages := range locales {
		unit := messages["common.days_short"]
		if unit == "" {
			t.Fatalf("%s has no common.days_short", language)
		}
		// Only a "%d %s" or "%s %s" pair is a number and its unit; any other %s
		// (a date) is filled with a word that cannot end in ".".
		fill := strings.NewReplacer("%d %s", "28 "+unit, "%s %s", "30,5 "+unit, "%d", "28", "%s", "X")
		keys := slices.Clone(dayUnitSentenceKeys)
		for _, family := range dayUnitSentenceFamilies {
			for _, category := range PluralCategories(language) {
				keys = append(keys, family+"."+category)
			}
		}
		for _, key := range keys {
			pattern, ok := messages[key]
			if !ok {
				t.Fatalf("%s is missing %s", language, key)
			}
			checked++
			if rendered := fill.Replace(pattern); strings.Contains(rendered, "..") {
				t.Errorf("%s %s prints a doubled full stop: %q", language, key, rendered)
			}
		}
	}
	if checked < len(requiredLocales)*len(dayUnitSentenceKeys) {
		t.Fatalf("checked only %d strings; the guard would pass by reading nothing", checked)
	}
}
