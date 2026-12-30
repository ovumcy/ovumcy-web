package services

import (
	"strings"
	"testing"
)

// Spacing stops early on a very long name, and what is left must still be past
// the limit, or a restore would take the shortened name for a real one.
func TestMR4AVeryLongNameStaysPastTheLimit(t *testing.T) {
	for name, raw := range map[string]string{
		"one long word":                 strings.Repeat("a", 3*maxNormalizedSymptomBytes),
		"a word of exactly the limit":   strings.Repeat("a", maxNormalizedSymptomBytes) + " b",
		"many words":                    strings.Repeat("ab ", maxNormalizedSymptomBytes),
		"a long word of wide character": strings.Repeat("\U0001F511", maxNormalizedSymptomBytes),
	} {
		if got := len(normalizeSymptomSpacing(raw)); got <= maxNormalizedSymptomBytes {
			t.Errorf("%s: %d bytes left, want more than %d", name, got, maxNormalizedSymptomBytes)
		}
	}
}
