package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Hiding and restoring act on the symptom the page showed: one renamed since is
// left alone, and one that still has its name goes through.
func TestMR4ASymptomRenamedSinceThePageIsLeftAlone(t *testing.T) {
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		archivedAt *time.Time
		act        func(*SymptomService, *string) error
	}{
		"hide": {nil, func(service *SymptomService, shown *string) error {
			return service.ArchiveSymptomFromPage(context.Background(), 7, 1, shown, now)
		}},
		"restore": {&now, func(service *SymptomService, shown *string) error {
			return service.RestoreSymptomFromPage(context.Background(), 7, 1, shown)
		}},
	} {
		for shown, want := range map[string]error{"Jaw pain": nil, "Jaw ache": ErrSymptomChangedElsewhere} {
			repo := &stubSymptomRepo{findResult: models.SymptomType{ID: 1, UserID: 7, Name: "Jaw pain", ArchivedAt: tc.archivedAt}}
			err := tc.act(NewSymptomService(repo), &shown)
			if !errors.Is(err, want) || (len(repo.updated) == 1) != (want == nil) {
				t.Errorf("%s, shown as %q: error = %v, %d writes; want %v", name, shown, err, len(repo.updated), want)
			}
		}
	}
}
