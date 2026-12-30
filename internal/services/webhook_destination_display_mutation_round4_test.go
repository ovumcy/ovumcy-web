package services

import (
	"strings"
	"testing"
)

// A long segment made only of token characters is masked, whichever of them it
// holds. A character outside the set makes it a readable word.
func TestMR4EveryTokenCharacterCountsTowardACredential(t *testing.T) {
	rest := strings.Repeat("m", webhookCredentialSegmentMin)
	for _, char := range []string{"a", "z", "A", "Z", "0", "5", "9", "_", "-"} {
		if !isCredentialShapedSegment(char + rest) {
			t.Errorf("a long segment with %q is not taken for a credential", char)
		}
	}
	for _, char := range []string{".", "~", "@", "+"} {
		if isCredentialShapedSegment(char + rest) {
			t.Errorf("a long segment with %q is taken for a credential", char)
		}
	}
}
