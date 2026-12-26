package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A page write that cannot read which fields the account shows is not judged as
// if none were hidden.
func TestHiddenDayFieldsAreNotJudgedWithoutTheSettings(t *testing.T) {
	users := &dayUserRepositoryStub{loadErr: errors.New("settings unreadable"), loadErrFromCall: 1}
	service := NewDayService(nil, users)
	shown := &PageDayShown{Hidden: PageHiddenDay{Values: DayEntryInput{Notes: "typed"}, Posted: DayEntryFields{Notes: true}}}

	if err := service.refuseHiddenDayFields(context.Background(), 10, shown, models.DailyLog{}); !errors.Is(err, ErrDayEntryLoadFailed) {
		t.Fatalf("error = %v, want ErrDayEntryLoadFailed", err)
	}
	if err := service.refuseHiddenDayFields(context.Background(), 10, &PageDayShown{}, models.DailyLog{}); err != nil || users.loadCalls != 1 {
		t.Fatalf("a page that states nothing hideable: error %v after %d settings reads", err, users.loadCalls)
	}
}
