package services

import (
	"context"
	"errors"
	"slices"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ErrDaySymptomRenamed refuses a page write that ticks or un-ticks a symptom
// whose name is no longer the one the page showed: it is sent by id, so the day
// would record another word than the one that was chosen. Nothing is written.
var ErrDaySymptomRenamed = errors.New("day symptom renamed since the page was rendered")

// SymptomNameShown is the fingerprint of the name a day form showed a symptom under.
func SymptomNameShown(name string) string { return ShownDigest(name) }

// symptomLister is the day-log repository's read of the owner's symptoms on its
// own handle. The production repository implements it (pinned by a compile-time
// assertion in page_shown_fault_test.go).
type symptomLister interface {
	ListSymptoms(ctx context.Context, userID uint) ([]models.SymptomType, error)
}

var errSymptomNamesUnsupported = errors.New("day log repository cannot read the symptoms with the day write")

// refuseRenamedSymptoms holds a page write against the current names of the
// symptoms it ticks or un-ticks. One it leaves alone is not its subject, and
// neither is one that no longer exists. A caller that rendered no page sends
// neither shown_day nor names, and is served as sent; a page that names no
// symptom it changes is refused.
func (service *DayService) refuseRenamedSymptoms(ctx context.Context, userID uint, page *PageDayShown, stored []uint, written []uint) error {
	if page == nil || (page.Sent == "" && page.Symptoms == nil) {
		return nil
	}
	changed := func(id uint) bool { return slices.Contains(stored, id) != slices.Contains(written, id) }
	if !slices.ContainsFunc(stored, changed) && !slices.ContainsFunc(written, changed) {
		return nil
	}
	lister, ok := service.logs.(symptomLister)
	if !ok {
		return errSymptomNamesUnsupported
	}
	symptoms, err := lister.ListSymptoms(ctx, userID)
	if err != nil {
		return ErrDayEntryLoadFailed
	}
	page.Renamed = nil
	for _, symptom := range symptoms {
		if changed(symptom.ID) && page.Symptoms[symptom.ID] != SymptomNameShown(symptom.Name) {
			page.Renamed = append(page.Renamed, symptom.ID)
		}
	}
	if len(page.Renamed) > 0 {
		return ErrDaySymptomRenamed
	}
	return nil
}
