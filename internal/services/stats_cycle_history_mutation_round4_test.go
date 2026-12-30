package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A cycle is completed on the day the next one starts.
func TestMR4ACycleIsListedOnTheDayTheNextOneStarts(t *testing.T) {
	logs, third := cycleHistoryFixture(t, 19)
	user := &models.User{Role: models.RoleOwner, TrackBBT: true}
	if history := buildCycleHistoryForTest(user, logs, third.AddDate(0, 0, 28)); len(history.Rows) != 3 || !history.Rows[0].Start.Equal(third) {
		t.Fatalf("rows = %+v, want the cycle that ended yesterday first of three", history.Rows)
	}
}

// A reading left out on the first day of a cycle belongs to that cycle and not
// to the one before it.
func TestMR4AnExcludedReadingIsCountedInItsOwnCycle(t *testing.T) {
	logs, third := cycleHistoryFixture(t, 19)
	second := third.AddDate(0, 0, -28)
	logs = append(logs, models.DailyLog{Date: second, BBT: new(36.90), BBTExcluded: true})

	history := buildCycleHistoryForTest(&models.User{Role: models.RoleOwner, TrackBBT: true}, logs, third.AddDate(0, 0, 30))
	if len(history.Rows) != 3 {
		t.Fatalf("test setup: %d rows, want 3", len(history.Rows))
	}
	if first := history.Rows[2].ExcludedReadings; first != 1 {
		t.Errorf("the first cycle counts %d excluded readings, want its own 1", first)
	}
	if middle := history.Rows[1].ExcludedReadings; middle != 2 {
		t.Errorf("the second cycle counts %d excluded readings, want 2 with the one on its first day", middle)
	}
}
