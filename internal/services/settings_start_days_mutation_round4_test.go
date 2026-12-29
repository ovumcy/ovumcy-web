package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A correction of the start removes its mark and its whole fill, so both belong
// to what the page showed: the mark is read off the start's own day, and the
// fill to the last day of the longest period.
func TestMR4TheStartDaysShownCoverTheMarkAndTheLongestFill(t *testing.T) {
	start := topUpDay(3)
	filled := func(days int) []models.DailyLog {
		logs := make([]models.DailyLog, 0, days)
		for offset := range days {
			logs = append(logs, models.DailyLog{Date: start.AddDate(0, 0, offset), IsPeriod: true, Flow: models.FlowNone, CycleStart: offset == 0,
				CreatedAt: start.Add(12 * time.Hour), AutoFilled: autoFilledMark(true)})
		}
		return logs
	}

	unmarked := filled(3)
	unmarked[0].CycleStart = false
	if startDaysShown(filled(3), &start) == startDaysShown(unmarked, &start) {
		t.Error("the start losing its mark leaves the fingerprint as it was")
	}
	longest := filledRunLimit + 1
	if startDaysShown(filled(longest), &start) == startDaysShown(filled(longest-1), &start) {
		t.Errorf("day %d of the fill is not part of the fingerprint", longest)
	}
}
