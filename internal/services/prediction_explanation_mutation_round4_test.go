package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The late-cycle card replaces the one sentence it repeats, and only the card
// that repeats it does.
func TestMR4TheLateCardReplacesOnlyTheSentenceItRepeats(t *testing.T) {
	noRange := LateCycleNotice{Visible: true, MessageKey: LateCycleNoPersonalRangeKey}
	for name, tc := range map[string]struct {
		irregular bool
		context   DashboardCycleContext
		want      string
	}{
		"the same fact twice": {false, DashboardCycleContext{AwaitingMoreCycles: true, LateCycle: noRange}, ""},
		"another card": {false, DashboardCycleContext{AwaitingMoreCycles: true, LateCycle: LateCycleNotice{Visible: true, MessageKey: LateCyclePredictionsPausedKey}},
			predictionExplainerAwaitingMoreCyclesKey},
		"another sentence": {true, DashboardCycleContext{DisplayNextPeriodNeedsData: true, LateCycle: noRange}, predictionExplainerIrregularSparseKey},
	} {
		got := BuildOwnerPredictionExplanation(&models.User{Role: models.RoleOwner, IrregularCycle: tc.irregular}, tc.context, false)
		if got.PrimaryKey != tc.want || (got.PrimaryCount != 0) != (tc.want != "") {
			t.Errorf("%s: %+v, want %q", name, got, tc.want)
		}
	}
}
