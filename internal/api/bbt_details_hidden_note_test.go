package api

import (
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Clearing a temperature deletes its measurement details. A form that does not
// show them says that they are there, and says nothing of a reading without any.
func TestATemperatureFieldSaysItHasHiddenDetails(t *testing.T) {
	page := newClosingPage(t, false)
	reading, clock := 36.6, 6*60+42
	for name, item := range map[string]struct {
		row  models.DailyLog
		hide bool
		want bool
	}{
		"time":        {models.DailyLog{BBT: &reading, BBTTimeMinutes: &clock}, true, true},
		"site":        {models.DailyLog{BBT: &reading, BBTSite: models.BBTSiteOral}, true, true},
		"thermometer": {models.DailyLog{BBT: &reading, NewThermometer: true}, true, true},
		"no details":  {models.DailyLog{BBT: &reading}, true, false},
		"shown":       {models.DailyLog{BBT: &reading, BBTTimeMinutes: &clock}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			page.set(t, map[string]any{"track_bbt": true, "track_bbt_details": !item.hide})
			page.reset(t, &item.row, false)
			editor := page.editor(t)
			if got := strings.Contains(editor, "data-bbt-details-hidden"); got != item.want {
				t.Fatalf("the note is shown: %v, want %v", got, item.want)
			}
			if item.hide && strings.Contains(editor, "06:42") {
				t.Fatal("the note gives the hidden time away")
			}
		})
	}
}
