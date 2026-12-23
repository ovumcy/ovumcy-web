package services

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ASVS V2.3.2: one account holds at most MaxCustomSymptomsPerOwner custom
// symptoms. The last place is usable, a hidden symptom keeps its place, the
// built-in ones take none, another account's do not count, and a restore meets
// the same bound.
func TestASVS_V2_3_2_CustomSymptomsPerOwnerAreCapped(t *testing.T) {
	ctx := context.Background()
	_, database := newDayServiceIntegration(t)
	symptomService := NewSymptomService(db.NewRepositories(database).Symptoms)
	owner := createDayServiceTestUser(t, database, "symptom-cap@example.com")
	neighbour := createDayServiceTestUser(t, database, "symptom-cap-neighbour@example.com")
	if err := symptomService.EnsureBuiltinSymptoms(ctx, owner.ID); err != nil {
		t.Fatalf("seed built-in symptoms: %v", err)
	}

	hiddenAt := time.Now().UTC()
	rows := make([]models.SymptomType, 0, MaxCustomSymptomsPerOwner-1)
	for index, name := range customSymptomNames("held", MaxCustomSymptomsPerOwner-1) {
		row := models.SymptomType{UserID: owner.ID, Name: name, Icon: "x", Color: "#FF0000"}
		if index%2 == 0 {
			row.ArchivedAt = &hiddenAt
		}
		rows = append(rows, row)
	}
	if err := database.CreateInBatches(&rows, 50).Error; err != nil {
		t.Fatalf("seed custom symptoms: %v", err)
	}

	last, err := symptomService.CreateSymptomForUser(ctx, owner.ID, "last place", "", "")
	if err != nil {
		t.Fatalf("the last free place was refused: %v", err)
	}
	if _, err := symptomService.CreateSymptomForUser(ctx, owner.ID, "one too many", "", ""); !errors.Is(err, ErrCustomSymptomLimit) {
		t.Fatalf("create past the limit = %v, want ErrCustomSymptomLimit", err)
	}
	if err := symptomService.ArchiveSymptomForUser(ctx, owner.ID, last.ID, hiddenAt); err != nil {
		t.Fatalf("hide at the limit: %v", err)
	}
	if _, err := symptomService.CreateSymptomForUser(ctx, owner.ID, "after hiding", "", ""); !errors.Is(err, ErrCustomSymptomLimit) {
		t.Fatalf("hiding a symptom freed a place: %v", err)
	}
	if _, err := symptomService.UpdateSymptomForUser(ctx, owner.ID, rows[1].ID, "renamed at the limit", "", ""); err != nil {
		t.Fatalf("rename at the limit: %v", err)
	}
	if _, err := symptomService.CreateSymptomForUser(ctx, neighbour.ID, "mine", "", ""); err != nil {
		t.Fatalf("another account's symptoms counted: %v", err)
	}

	raw, err := json.Marshal(importPayload{Entries: []ExportJSONEntry{{Date: "2026-08-01", OtherSymptoms: []string{"from a file"}}}})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	importService := newImportServiceIntegration(t, database, symptomService)
	if _, err := importService.ImportJSON(ownerCtx(owner.ID), owner.ID, raw, time.UTC); !errors.Is(err, ErrImportTooManyCustomSymptoms) {
		t.Fatalf("restore past the limit = %v, want ErrImportTooManyCustomSymptoms", err)
	}
	if days := storedDayCount(t, database, owner.ID); days != 0 {
		t.Fatalf("a refused restore wrote %d days", days)
	}
	if held := customSymptomCount(t, symptomService, owner.ID); held != MaxCustomSymptomsPerOwner {
		t.Fatalf("the account holds %d custom symptoms, want %d", held, MaxCustomSymptomsPerOwner)
	}
}

// A name the restore skips takes no place, so a file that fills the account and
// also names a reserved or a malformed symptom still restores; one more name
// that could be created refuses it whole.
func TestARestoreCountsOnlyTheSymptomsItCreatesTowardTheLimit(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	symptomService := NewSymptomService(db.NewRepositories(database).Symptoms, "Усталость")
	importService := newImportServiceIntegration(t, database, symptomService)
	restore := func(owner uint, names []string) (ImportResult, error) {
		raw, err := json.Marshal(importPayload{Entries: []ExportJSONEntry{{Date: "2026-08-01", OtherSymptoms: names}}})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		return importService.ImportJSON(ownerCtx(owner), owner, raw, time.UTC)
	}
	full := append([]string{"Усталость", "усталость", "<b>"}, customSymptomNames("file", MaxCustomSymptomsPerOwner)...)

	fits := createDayServiceTestUser(t, database, "restore-cap-fits@example.com")
	if result, err := restore(fits.ID, full); err != nil || result.Added != 1 || result.Adjusted != 1 {
		t.Errorf("restore of a full set and two skipped names = %+v, %v; want one day, counted as adjusted", result, err)
	}
	if held := customSymptomCount(t, symptomService, fits.ID); held != MaxCustomSymptomsPerOwner {
		t.Errorf("the account holds %d custom symptoms, want %d", held, MaxCustomSymptomsPerOwner)
	}

	over := createDayServiceTestUser(t, database, "restore-cap-over@example.com")
	if _, err := restore(over.ID, append(full, "one too many")); !errors.Is(err, ErrImportTooManyCustomSymptoms) {
		t.Errorf("restore past the limit = %v, want ErrImportTooManyCustomSymptoms", err)
	}
	if held := customSymptomCount(t, symptomService, over.ID); held != 0 {
		t.Errorf("a refused restore left %d custom symptoms", held)
	}
}

// countFailingSymptomRepo answers the name check's read of the catalogue and
// fails the limit's read after it.
type countFailingSymptomRepo struct {
	stubSymptomRepo
	reads int
}

func (repo *countFailingSymptomRepo) ListByUser(ctx context.Context, userID uint) ([]models.SymptomType, error) {
	repo.reads++
	if repo.reads > 1 {
		return nil, errors.New("disk I/O error")
	}
	return repo.stubSymptomRepo.ListByUser(ctx, userID)
}

// An account whose symptoms cannot be counted is not taken to be under the limit.
func TestCreateSymptomForUserStoresNothingWhenTheLimitCannotBeRead(t *testing.T) {
	repo := &countFailingSymptomRepo{}
	_, err := NewSymptomService(repo).CreateSymptomForUser(context.Background(), 10, "Custom", "", "")
	if !errors.Is(err, ErrCreateSymptomFailed) {
		t.Fatalf("create with an unreadable catalogue = %v, want ErrCreateSymptomFailed", err)
	}
	if len(repo.created) != 0 {
		t.Fatalf("a symptom was stored without the limit check: %v", repo.created)
	}
}
