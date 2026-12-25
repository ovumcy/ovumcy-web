package services

import "github.com/ovumcy/ovumcy-web/internal/models"

// SymptomShown carries the name and the icon a symptom's edit form showed, the
// base values of the write it sends. Both are optional: a field without one is
// written as sent, which is what a caller that rendered no page gets.
//
// A field sent as shown was not touched, so it is not written and a newer stored
// value stays. A touched one is written unless the stored value changed since
// the page was shown to something other than what is being sent.
type SymptomShown struct {
	Name *string
	Icon *string
}

// symptomFieldEdit is one field of an edit, judged against what the page showed.
type symptomFieldEdit struct {
	shown  *string
	stored string
	// value is what gets normalized: the sent one, or the stored one for a field
	// that was not touched, so an outdated value is never validated.
	value   string
	touched bool
}

func newSymptomFieldEdit(shown *string, sent string, stored string) symptomFieldEdit {
	if shown != nil && sent == *shown {
		return symptomFieldEdit{shown: shown, stored: stored, value: stored}
	}
	return symptomFieldEdit{shown: shown, stored: stored, value: sent, touched: true}
}

func (edit symptomFieldEdit) changedElsewhere(normalized string) bool {
	return edit.touched && edit.shown != nil && edit.stored != *edit.shown && edit.stored != normalized
}

// applySymptomEdit puts the touched fields of a normalized edit on symptom,
// or nothing at all when one of them changed elsewhere.
func applySymptomEdit(symptom *models.SymptomType, name symptomFieldEdit, icon symptomFieldEdit, normalized models.SymptomType) error {
	if name.changedElsewhere(normalized.Name) || icon.changedElsewhere(normalized.Icon) {
		return ErrSymptomChangedElsewhere
	}
	if name.touched {
		symptom.Name = normalized.Name
	}
	if icon.touched {
		symptom.Icon = normalized.Icon
	}
	symptom.Color = normalized.Color
	return nil
}
