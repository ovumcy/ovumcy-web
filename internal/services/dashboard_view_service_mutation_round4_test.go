package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The journal's "More" part opens for each value it holds, and for none when the
// day holds nothing there.
func TestMR4TheMorePartOpensOnlyOverAValue(t *testing.T) {
	everything := dashboardOwnerVisibility{
		ShowSexChip: true, ShowBBTField: true, ShowCervicalMucus: true, ShowLHTest: true, ShowCycleFactors: true, ShowNotesField: true,
	}
	temperature := 36.6
	for name, tc := range map[string]struct {
		entry models.DailyLog
		open  bool
	}{
		"nothing recorded": {models.DailyLog{}, false},
		"only blank notes": {models.DailyLog{Notes: "  "}, false},
		"intimacy":         {models.DailyLog{SexActivity: models.SexActivityProtected}, true},
		"cervical mucus":   {models.DailyLog{CervicalMucus: models.CervicalMucusCreamy}, true},
		"LH test":          {models.DailyLog{LHTest: models.LHTestNegative}, true},
		"pregnancy test":   {models.DailyLog{PregnancyTest: models.PregnancyTestNegative}, true},
		"temperature":      {models.DailyLog{BBT: &temperature}, true},
		"cycle factor":     {models.DailyLog{CycleFactorKeys: []string{models.CycleFactorStress}}, true},
		"notes":            {models.DailyLog{Notes: "slept badly"}, true},
	} {
		if got := dashboardMoreFieldsHoldData(tc.entry, everything, false); got != tc.open {
			t.Errorf("%s: open %t, want %t", name, got, tc.open)
		}
	}
}
