package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Either sign of a rendered page is enough to hold its ticks to the names it
// showed; a caller with neither rendered none and is served as sent.
func TestMR4SymptomNamesAreCheckedForAnyRenderedPage(t *testing.T) {
	service := &DayService{logs: symptomListStub{symptoms: []models.SymptomType{{ID: 7, Name: "Cramps"}}}}
	for name, tc := range map[string]struct {
		page  *PageDayShown
		wants error
	}{
		"no page":                {nil, nil},
		"no sign of a page":      {&PageDayShown{}, nil},
		"a shown day, no names":  {&PageDayShown{Sent: "a.b.c.d"}, ErrDaySymptomRenamed},
		"another name, no day":   {&PageDayShown{Symptoms: map[uint]string{7: SymptomNameShown("Headache")}}, ErrDaySymptomRenamed},
		"the stored name shown":  {&PageDayShown{Symptoms: map[uint]string{7: SymptomNameShown("Cramps")}}, nil},
		"a shown day, that name": {&PageDayShown{Sent: "a.b.c.d", Symptoms: map[uint]string{7: SymptomNameShown("Cramps")}}, nil},
	} {
		if err := service.refuseRenamedSymptoms(context.Background(), 1, tc.page, nil, []uint{7}); !errors.Is(err, tc.wants) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.wants)
		}
	}
}
