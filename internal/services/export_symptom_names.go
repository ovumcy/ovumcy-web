package services

import (
	"context"
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// errExportSymptomNameReused ends an export whose later days name a new symptom
// that took a name the file already gave to another one. The file knows symptoms
// by name alone, so a restore would make the two one.
var errExportSymptomNameReused = errors.New("a new symptom took a name the export already uses")

// exportSymptomNames holds one name for each symptom of a file. The first name
// read stays for the whole file: its parts are read at different moments, and a
// symptom renamed between two of them would restore as two symptoms. Hiding a
// symptom changes nothing here, and a removed one keeps the name it had.
type exportSymptomNames struct {
	byID map[uint]string
	used map[string]struct{}
}

// ExportCustomSymptom is one of the person's own symptoms in the JSON export: a
// day names its symptoms, and this says what each looks like.
type ExportCustomSymptom struct {
	Name   string `json:"name"`
	Icon   string `json:"icon"`
	Color  string `json:"color"`
	Hidden bool   `json:"hidden"`
}

func exportCustomSymptoms(catalogue []models.SymptomType) []ExportCustomSymptom {
	var own []ExportCustomSymptom
	for _, symptom := range catalogue {
		if !symptom.IsBuiltin {
			own = append(own, ExportCustomSymptom{Name: symptom.Name, Icon: symptom.Icon, Color: symptom.Color, Hidden: !symptom.IsActive()})
		}
	}
	return own
}

// readExportSymptomNames returns the names and the person's own symptoms from
// one read, so that the list and the days of a file spell a name alike.
func readExportSymptomNames(ctx context.Context, symptoms ExportSymptomReader, userID uint) (*exportSymptomNames, []ExportCustomSymptom, error) {
	catalogue, err := symptoms.FetchSymptoms(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	names := &exportSymptomNames{byID: make(map[uint]string, len(catalogue)), used: make(map[string]struct{}, len(catalogue))}
	for _, symptom := range catalogue {
		names.add(symptom)
	}
	return names, exportCustomSymptoms(catalogue), nil
}

func (names *exportSymptomNames) add(symptom models.SymptomType) {
	names.byID[symptom.ID] = symptom.Name
	names.used[normalizeSymptomNameKey(symptom.Name)] = struct{}{}
}

// addNamedBy adds the symptoms that logs carry and the names lack: those created
// since the export was opened. The catalogue is read again only for them.
func (names *exportSymptomNames) addNamedBy(ctx context.Context, symptoms ExportSymptomReader, userID uint, logs []models.DailyLog) error {
	missing := make(map[uint]struct{})
	for _, entry := range logs {
		for _, id := range uniqueSymptomIDs(entry.SymptomIDs) {
			if _, known := names.byID[id]; !known {
				missing[id] = struct{}{}
			}
		}
	}
	if len(missing) == 0 {
		return nil
	}
	catalogue, err := symptoms.FetchSymptoms(ctx, userID)
	if err != nil {
		return err
	}
	for _, symptom := range catalogue {
		if _, wanted := missing[symptom.ID]; !wanted {
			continue
		}
		if _, taken := names.used[normalizeSymptomNameKey(symptom.Name)]; taken {
			return errExportSymptomNameReused
		}
		names.add(symptom)
	}
	return nil
}
