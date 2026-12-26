package services

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// longObservedHistory is days consecutive days of 26-to-31-day cycles with a
// biphasic temperature series, some mucus and some gaps. Dates sit at the
// stored UTC midnight.
func longObservedHistory(days int, random *rand.Rand) []models.DailyLog {
	first := time.Date(1990, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := make([]models.DailyLog, 0, days)
	cycleDay, length := 0, 28
	for offset := range days {
		if cycleDay == length {
			cycleDay, length = 0, 26+random.IntN(6)
		}
		entry := models.DailyLog{Date: first.AddDate(0, 0, offset), IsPeriod: cycleDay < 5, CycleStart: cycleDay == 0}
		if random.IntN(10) > 0 {
			reading := 36.3 + float64(random.IntN(10))/100
			if cycleDay >= length-14 {
				reading += 0.4
			}
			entry.BBT = &reading
		}
		if cycleDay == length-16 {
			entry.CervicalMucus = models.CervicalMucusEggWhite
		}
		logs = append(logs, entry)
		cycleDay++
	}
	random.Shuffle(len(logs), func(i, j int) { logs[i], logs[j] = logs[j], logs[i] })
	return logs
}

// The part of the history a cycle is given holds everything its ovulation is
// read from, in every zone the days may be anchored to.
func TestACycleReadsTheSameOvulationFromItsOwnDays(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"UTC", "Pacific/Kiritimati", "Pacific/Pago_Pago", "America/Havana"} {
		location, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatalf("load %s: %v", zone, err)
		}
		logs := longObservedHistory(900, rand.New(rand.NewPCG(1, 2)))
		sorted := sortDailyLogs(logs)
		starts := CycleBoundaries(logs, BoundaryContext{})
		found := 0
		for index := 0; index+1 < len(starts); index++ {
			start, next := CalendarDay(starts[index], location), CalendarDay(starts[index+1], location)
			whole := inferObservedOvulationDate(logs, start, next, location)
			own := inferObservedOvulationDate(completedCycleSpanLogs(sorted, completedCycleSpan{Start: start, NextStart: next}), start, next, location)
			if !own.Equal(whole) {
				t.Fatalf("%s, cycle from %s: %s from its own days, %s from the whole history", zone, start, own, whole)
			}
			if !whole.IsZero() {
				found++
			}
		}
		if found < 20 {
			t.Fatalf("%s: only %d cycles with an ovulation, the comparison proves little", zone, found)
		}
	}
}

// An account may hold 20,000 days, and every day save recomputes the luteal
// phase under the database's write lock. Reading the whole history once per
// cycle took seconds there; the limit leaves room for the race detector.
func TestTheLutealPhaseOfALongHistoryIsQuick(t *testing.T) {
	logs := longObservedHistory(models.MaxStoredDaysPerOwner, rand.New(rand.NewPCG(3, 4)))
	started := time.Now()
	if _, inferred := InferUserLutealPhase(logs, time.UTC, BoundaryContext{}); !inferred {
		t.Fatal("no luteal phase inferred")
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("took %s", took)
	}
}
