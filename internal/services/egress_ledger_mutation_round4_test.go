package services

import (
	"testing"
	"time"
)

// The date a link was shown is reported while a link is stored, and in no state
// without one.
func TestMR4TheRevealDateIsReportedOnlyForAStoredLink(t *testing.T) {
	revealed := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	withoutLink := map[EgressFeedState]bool{EgressFeedUnknown: true, EgressFeedNone: true, EgressFeedServerOff: true}
	for _, state := range EgressFeedStates {
		if got := revealEvidenceForState(state, &revealed); (got == nil) != withoutLink[state] {
			t.Errorf("%s: reveal date = %v, want it withheld = %t", state, got, withoutLink[state])
		}
	}
}
