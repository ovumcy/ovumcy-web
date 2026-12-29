package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// On a day with neither a period nor a reading, a stated value that needs one of
// them is lost, and an empty one loses nothing.
func TestMR4OnlyAStatedValueCountsAsDropped(t *testing.T) {
	minutes := 7 * 60
	for name, tc := range map[string]struct {
		patch  DayEntryInput
		fields DayEntryFields
		want   bool
	}{
		"a flow":          {DayEntryInput{Flow: models.FlowHeavy}, DayEntryFields{Flow: true}, true},
		"no flow":         {DayEntryInput{Flow: models.FlowNone}, DayEntryFields{Flow: true}, false},
		"a measured time": {DayEntryInput{BBTTimeMinutes: &minutes}, DayEntryFields{BBTTime: true}, true},
		"no time":         {DayEntryInput{}, DayEntryFields{BBTTime: true}, false},
		"a measured site": {DayEntryInput{BBTSite: models.BBTSiteOral}, DayEntryFields{BBTSite: true}, true},
		"no site":         {DayEntryInput{BBTSite: models.BBTSiteNone}, DayEntryFields{BBTSite: true}, false},
	} {
		if got := dayEntryDropsDependent(tc.patch, DayEntryInput{Flow: models.FlowNone}, tc.fields); got != tc.want {
			t.Errorf("%s: dropped = %t, want %t", name, got, tc.want)
		}
	}
}
