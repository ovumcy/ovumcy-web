package api

import (
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

func TestBuildStatsBBTExcludedNoteOnlyWhenABracketIsDrawn(t *testing.T) {
	if got := buildStatsBBTExcludedNote(map[string]string{}, "en", services.StatsBBTChartViewData{}); got != "" {
		t.Fatalf("expected no note without a bracketed reading, got %q", got)
	}

	chart := services.StatsBBTChartViewData{HasExcluded: true, TemperatureUnit: services.TemperatureUnitCelsius}
	got := buildStatsBBTExcludedNote(map[string]string{}, "en", chart)
	if !strings.Contains(got, "left out of the temperature-shift check") || !strings.Contains(got, "35") || !strings.Contains(got, "37.8") {
		t.Fatalf("expected the untranslated fallback to name the detection range, got %q", got)
	}

	got = buildStatsBBTExcludedNote(map[string]string{"stats.bbt_excluded_note": "NOTE[%s|%s]"}, "en", chart)
	if !strings.HasPrefix(got, "NOTE[") {
		t.Fatalf("expected a present translation to be used, got %q", got)
	}
}
