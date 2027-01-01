package services

import (
	"context"
	"errors"
	"time"
)

// planCustomSymptoms brings the file's list of the person's own symptoms under
// the rules of the symptom form. The list is untrusted, and a restore has no
// one to ask: a symptom whose name the rules refuse is left out, a refused icon
// or colour becomes the standard one, and of a repeated name the first counts.
func planCustomSymptoms(listed []ExportCustomSymptom) []ExportCustomSymptom {
	planned := make([]ExportCustomSymptom, 0, len(listed))
	seen := make(map[string]struct{}, len(listed))
	for _, symptom := range listed {
		name, err := normalizeSymptomNameInput(symptom.Name)
		if err != nil {
			continue
		}
		key := normalizeSymptomNameKey(name)
		if _, again := seen[key]; again {
			continue
		}
		seen[key] = struct{}{}
		symptom.Name = name
		if _, err := normalizeSymptomIconInput(symptom.Icon); err != nil {
			symptom.Icon = ""
		}
		if _, err := normalizeSymptomColorInput(symptom.Color); err != nil {
			symptom.Color = ""
		}
		planned = append(planned, symptom)
	}
	return planned
}

// importSymptomCreator creates the custom symptoms of one restore that
// catalogByKey lacks, and adds them there.
type importSymptomCreator struct {
	symptoms     ImportSymptomReconciler
	userID       uint
	catalogByKey map[string]uint
	// tried is bounded by the created and the reserved names: a name the rules
	// refuse for its spelling is not kept.
	tried map[string]struct{}
}

// create stores the symptom and says whether it did. A name the account already
// has, a built-in's included, and a name the symptom rules refuse are no error:
// the first keeps its own icon, colour and hidden state.
func (creator *importSymptomCreator) create(ctx context.Context, symptom ExportCustomSymptom) (uint, bool, error) {
	key := normalizeSymptomNameKey(symptom.Name)
	if _, known := creator.catalogByKey[key]; known {
		return 0, false, nil
	}
	if _, done := creator.tried[key]; done {
		return 0, false, nil
	}
	name, err := normalizeSymptomNameInput(symptom.Name)
	if err != nil {
		return 0, false, nil
	}
	creator.tried[key] = struct{}{}
	created, err := creator.symptoms.CreateSymptomForUser(ctx, creator.userID, name, symptom.Icon, symptom.Color)
	switch {
	case err == nil:
		creator.catalogByKey[normalizeSymptomNameKey(created.Name)] = created.ID
		return created.ID, true, nil
	case isSymptomValidationError(err):
		return 0, false, nil
	case errors.Is(err, ErrCustomSymptomLimit):
		return 0, false, ErrImportTooManyCustomSymptoms
	default:
		return 0, false, ErrImportWriteFailed
	}
}

// createListed creates the symptoms of the file's list, whether or not a day
// names them, and hides those the file says were hidden.
func (creator *importSymptomCreator) createListed(ctx context.Context, listed []ExportCustomSymptom, now time.Time) error {
	for _, symptom := range listed {
		id, created, err := creator.create(ctx, symptom)
		if err != nil {
			return err
		}
		if !created || !symptom.Hidden {
			continue
		}
		if err := creator.symptoms.ArchiveSymptomForUser(ctx, creator.userID, id, now); err != nil {
			return ErrImportWriteFailed
		}
	}
	return nil
}

// createNamedByDays creates, in file order, under its first-seen spelling and
// with the standard icon and colour, each custom symptom that only a day the
// restore writes names. Each is created as it is read, so the limit on an
// account's symptoms ends the reading of a file that names millions. Only the
// create knows which names are reserved, so counting names beforehand would
// refuse a file whose reserved ones it skips.
func (creator *importSymptomCreator) createNamedByDays(ctx context.Context, planned []plannedImportDay, stored storedImportDays) error {
	for _, day := range planned {
		if stored.keeps(day.dayStart) {
			continue
		}
		var failure error
		day.otherNames.each(func(name string) bool {
			_, _, failure = creator.create(ctx, ExportCustomSymptom{Name: name})
			return failure == nil
		})
		if failure != nil {
			return failure
		}
	}
	return nil
}
