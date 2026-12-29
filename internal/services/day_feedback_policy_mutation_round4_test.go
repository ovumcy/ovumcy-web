package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Midnight in Auckland is still the previous day in UTC: the question about an
// un-tick has to be answered for the day the owner has open.
func TestMR4ResolvePeriodOffAnswersForTheOwnersDay(t *testing.T) {
	auckland, err := time.LoadLocation("Pacific/Auckland")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	logs := newDayLogRepositoryStub()
	stored := models.DailyLog{ID: 1, UserID: 10, Date: mustParseDayFeedbackDate(t, "2026-03-01"), IsPeriod: true, Flow: models.FlowMedium, CycleStart: true}
	logs.entries["2026-03-01"] = stored
	service := NewDayService(logs, &dayUserRepositoryStub{})
	open := time.Date(2026, time.March, 1, 0, 0, 0, 0, auckland)

	effect, err := service.ResolvePeriodOff(context.Background(), &models.User{ID: 10, Role: models.RoleOwner}, stored, open, open.Add(20*time.Hour), auckland)
	if err != nil || !effect.MovesCycleStart {
		t.Fatalf("un-ticking the marked start asks nothing: %+v, %v", effect, err)
	}
}
