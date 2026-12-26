package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The dry run and the write agree on which days an un-tick clears: those its own
// tick filled, and no day another tick filled.

func TestPeriodOffOfAnEarlierTickKeepsTheDaysALaterTickFilled(t *testing.T) {
	service, repositories, userID := withdrawFixture(t, "own-tick-later@example.com", true)
	later, earlier := startMoveDay(time.August, 20), startMoveDay(time.August, 17)
	withdrawSave(t, service, userID, later, DayEntryInput{IsPeriod: true, Flow: models.FlowNone})
	withdrawSave(t, service, userID, earlier, DayEntryInput{IsPeriod: true, Flow: models.FlowNone})

	// The later tick filled the 21st onwards, the earlier one the days between.
	periodDaysFrom := func(from time.Time) int {
		_, logs := withdrawReload(t, repositories, userID)
		count := 0
		for _, entry := range logs {
			if entry.IsPeriod && !entry.Date.Before(from) && entry.Date.Before(startMoveDay(time.September, 1)) {
				count++
			}
		}
		return count
	}
	before := periodDaysFrom(later)
	if before < 2 {
		t.Fatalf("precondition: the later tick filled no day after itself (%d period days)", before)
	}
	if predicted := periodOffEffectAgainstTheWrite(t, service, repositories, userID, earlier, false); predicted.ClearedDays != 2 {
		t.Fatalf("un-ticking the earlier day clears %d days, want the 2 it filled itself", predicted.ClearedDays)
	}
	if after := periodDaysFrom(later); after != before {
		t.Fatalf("%d of the later tick's %d days are left", after, before)
	}
}

func TestPeriodOffOfAnEditedSetupStartStillClearsItsFill(t *testing.T) {
	service, repositories, userID := withdrawFixture(t, "own-tick-setup@example.com", true)
	start := startMoveDay(time.September, 14)
	withdrawSave(t, service, userID, start, DayEntryInput{IsPeriod: true, Flow: models.FlowNone, Mood: 3})

	if predicted := periodOffEffectAgainstTheWrite(t, service, repositories, userID, start, false); predicted.ClearedDays == 0 {
		t.Fatal("un-ticking the setup start leaves the days setup filled behind it")
	}
}

func TestPeriodOffOfAFilledDayClearsNoOtherDayOfThatFill(t *testing.T) {
	service, repositories, userID := withdrawFixture(t, "own-tick-member@example.com", true)
	member := startMoveDay(time.September, 15)

	if predicted := periodOffEffectAgainstTheWrite(t, service, repositories, userID, member, false); predicted.ClearedDays != 0 {
		t.Fatalf("un-ticking a filled day clears %d other days of the same fill", predicted.ClearedDays)
	}
}
