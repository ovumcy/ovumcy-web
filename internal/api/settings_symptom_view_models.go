package api

import (
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

type settingsSymptomIconOption struct {
	Value    string
	Selected bool
	IsCustom bool
}

type settingsSymptomRowView struct {
	Symptom  models.SymptomType
	CardName string
	CardIcon string
	FormName string
	FormIcon string
	// BaseName and BaseIcon go back with the form: the values it counts as
	// shown, against which an untouched field is told from an edited one.
	BaseName       string
	BaseIcon       string
	IconOptions    []settingsSymptomIconOption
	ErrorMessage   string
	SuccessMessage string
}

type settingsSymptomRowState struct {
	SymptomID      uint
	SuccessStatus  string
	ErrorMessage   string
	Draft          symptomPayload
	UseDraftValues bool
	// ChangedElsewhere: the refusal showed the current values, so a touched
	// field is judged against those from now on.
	ChangedElsewhere bool
}

// draftSymptomField is a redrawn field's value and base. An untouched one
// shows what is stored now. A touched one keeps what was typed, on the base it
// was typed against until a conflict has shown the newer value.
func draftSymptomField(shown *string, draft string, stored string, changedElsewhere bool) (value string, base string) {
	switch {
	case shown == nil:
		return draft, stored
	case draft == *shown:
		return stored, stored
	case changedElsewhere:
		return draft, stored
	}
	return draft, sanitizeDraftName(*shown)
}

type settingsSymptomSectionState struct {
	SuccessStatus string
	ErrorMessage  string
	Draft         symptomPayload
	Row           settingsSymptomRowState
}

var settingsSymptomIconCatalog = []string{
	"✨",
	"🔥",
	"💧",
	"⚡",
	"🌙",
	"🤕",
	"🌀",
	"🍫",
}

func buildSettingsSymptomRows(symptoms []models.SymptomType, rowState settingsSymptomRowState, statusLocalizer func(string) string, errorLocalizer func(string) string) []settingsSymptomRowView {
	rows := make([]settingsSymptomRowView, 0, len(symptoms))
	for _, symptom := range symptoms {
		useDraft := rowState.SymptomID != 0 && rowState.SymptomID == symptom.ID && rowState.UseDraftValues
		formName, baseName := symptom.Name, symptom.Name
		formIcon, baseIcon := symptom.Icon, symptom.Icon
		if useDraft {
			formName, baseName = draftSymptomField(rowState.Draft.BaseName, sanitizeDraftName(rowState.Draft.Name), symptom.Name, rowState.ChangedElsewhere)
			formIcon, baseIcon = draftSymptomField(rowState.Draft.BaseIcon, defaultSymptomDraftIcon(rowState.Draft.Icon), symptom.Icon, rowState.ChangedElsewhere)
		}
		// The card's header shows the typed draft, except after a conflict,
		// where it is what says the current values.
		cardName, cardIcon := formName, formIcon
		if useDraft && rowState.ChangedElsewhere {
			cardName, cardIcon = symptom.Name, symptom.Icon
		}

		row := settingsSymptomRowView{
			Symptom:     symptom,
			CardName:    cardName,
			CardIcon:    cardIcon,
			FormName:    formName,
			FormIcon:    formIcon,
			BaseName:    baseName,
			BaseIcon:    baseIcon,
			IconOptions: buildSettingsSymptomIconOptions(formIcon),
		}

		if rowState.SymptomID == symptom.ID {
			row.ErrorMessage = errorLocalizer(rowState.ErrorMessage)
			row.SuccessMessage = statusLocalizer(rowState.SuccessStatus)
		}

		rows = append(rows, row)
	}

	return rows
}

func settingsSymptomRowsInclude(rows []settingsSymptomRowView, symptomID uint) bool {
	for _, row := range rows {
		if row.Symptom.ID == symptomID {
			return true
		}
	}
	return false
}

func buildSettingsSymptomIconOptions(current string) []settingsSymptomIconOption {
	selected := defaultSymptomDraftIcon(current)
	options := make([]settingsSymptomIconOption, 0, len(settingsSymptomIconCatalog)+1)
	if !settingsSymptomIconInCatalog(selected) {
		options = append(options, settingsSymptomIconOption{
			Value:    selected,
			Selected: true,
			IsCustom: true,
		})
	}
	for _, value := range settingsSymptomIconCatalog {
		options = append(options, settingsSymptomIconOption{
			Value:    value,
			Selected: value == selected,
		})
	}
	return options
}

func settingsSymptomIconInCatalog(value string) bool {
	for _, option := range settingsSymptomIconCatalog {
		if option == value {
			return true
		}
	}
	return false
}

func sanitizeDraftName(raw string) string {
	return strings.ToValidUTF8(raw, "")
}
