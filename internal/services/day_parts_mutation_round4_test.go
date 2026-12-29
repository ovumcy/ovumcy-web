package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A part spans at most datesPerPart dates, its first and last included: that is
// what bounds a part whose empty dates are filled before it is read.
func TestMR4APartSpansNoMoreThanItsDates(t *testing.T) {
	first := topUpDay(1)
	for distance, want := range map[int]int{datesPerPart - 1: 1, datesPerPart: 2} {
		parts := newDayParts([]models.DailyLog{{Date: first}, {Date: first.AddDate(0, 0, distance)}})
		if len(parts.bounds) != want {
			t.Errorf("two days over %d dates: %d parts, want %d", distance+1, len(parts.bounds), want)
		}
	}
}
