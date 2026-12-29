package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A fill's stamp is a stored value: the days filled before an upgrade are taken
// back after it only while the stamp of each distance stays what it was. The
// durations are therefore written out, not derived.
func TestMR4ATickTakesBackDaysThatCarryTheStoredStamps(t *testing.T) {
	markedAt := time.Date(2026, time.February, 13, 12, 0, 0, 0, time.UTC)
	anchor := models.DailyLog{IsPeriod: true, Flow: models.FlowMedium, AutoFilled: autoFilledMark(false), CreatedAt: markedAt}
	for offset, stored := range map[int]time.Duration{
		1:   101 * time.Millisecond,
		2:   102 * time.Millisecond,
		13:  113 * time.Millisecond,
		-1:  301 * time.Millisecond,
		-2:  302 * time.Millisecond,
		-12: 312 * time.Millisecond,
	} {
		row := models.DailyLog{IsPeriod: true, Flow: models.FlowMedium, AutoFilled: autoFilledMark(true), CreatedAt: markedAt.Add(stored)}
		if !isFilledByTickOf(row, anchor, offset) {
			t.Errorf("day %+d stamped %s after the tick is no longer its fill", offset, stored)
		}
		row.CreatedAt = row.CreatedAt.Add(time.Millisecond)
		if isFilledByTickOf(row, anchor, offset) {
			t.Errorf("day %+d takes the stamp of the day beside it for its own", offset)
		}
	}
}
