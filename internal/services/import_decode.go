package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// The restore file is decoded one entry at a time and its two word lists are
// reduced or left as raw JSON while they are read, so what a restore holds in
// memory follows the size of its body, never the number of values in it. An
// array element costs two bytes in the file and dozens once decoded: a 16 MiB
// body of them, a few KiB when compressed, used to take most of a small
// server's memory before the entry count was looked at.

type importPayloadEnvelope struct {
	Entries importEntryList `json:"entries"`
	// LastPeriodStart is the export's additive, optional onboarding start. It is
	// kept raw so a file from an older release (field absent) and a malformed
	// value both leave the restore of the days untouched.
	LastPeriodStart json.RawMessage `json:"last_period_start"`
}

// importEntryList decodes the list where it stands in the file, without a copy
// of it. err is why its entries are refused; it is kept, not returned, because
// of a repeated key only the last value counts.
type importEntryList struct {
	entries []importEntry
	err     error
}

func (list *importEntryList) UnmarshalJSON(raw []byte) error {
	if raw[0] != '[' && raw[0] != 'n' {
		return errImportNotList
	}
	list.entries, list.err = decodeImportEntries(raw)
	return nil
}

// importEntry is one exported day whose two lists decode in bounded memory. The
// outer fields take their JSON names from the embedded entry's.
type importEntry struct {
	ExportJSONEntry
	CycleFactors  importCycleFactors `json:"cycle_factors"`
	OtherSymptoms importSymptomNames `json:"other_symptoms"`
}

// importCycleFactors keeps each known key once and, of the unknown words, only
// the first: one is enough for importEntryVocabularyValid to refuse the record.
type importCycleFactors []string

func (factors *importCycleFactors) UnmarshalJSON(raw []byte) error {
	*factors = nil
	selected := make(map[string]struct{})
	unknown := false
	return walkImportStrings(raw, func(word string) bool {
		word = strings.TrimSpace(word)
		if word == "" || unknown {
			return true
		}
		key := normalizeDayCycleFactorKey(word)
		if key == "" {
			unknown = true
			*factors = append(*factors, word)
			return true
		}
		if _, ok := selected[key]; !ok {
			selected[key] = struct{}{}
			*factors = append(*factors, key)
		}
		return true
	})
}

// importSymptomNames is a day's custom symptom names, checked to be a list of
// strings but left as the file spells it: each reads it where it is needed.
type importSymptomNames json.RawMessage

func (names *importSymptomNames) UnmarshalJSON(raw []byte) error {
	*names = nil
	named := false
	if err := walkImportStrings(raw, func(name string) bool {
		named = named || strings.TrimSpace(name) != ""
		return true
	}); err != nil {
		return err
	}
	if named {
		*names = bytes.Clone(raw)
	}
	return nil
}

// each calls visit with every name in file order until visit returns false.
func (names importSymptomNames) each(visit func(name string) bool) {
	if len(names) > 0 {
		_ = walkImportStrings(names, visit)
	}
}

var (
	errImportNotList       = errors.New("import value is not a list")
	errImportNotStringList = errors.New("import value is not a list of strings")
)

// walkImportStrings reads a JSON list of strings value by value. As in a plain
// decode into []string, null stands for an empty list and for an empty string.
func walkImportStrings(raw []byte, visit func(string) bool) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil {
		return err
	}
	if opening == nil {
		return nil
	}
	if opening != json.Delim('[') {
		return errImportNotStringList
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		value, isString := token.(string)
		if !isString && token != nil {
			return errImportNotStringList
		}
		if !visit(value) {
			return nil
		}
	}
	return nil
}

// decodeImportPayload returns the file's onboarding start, still raw, and its
// entries.
func decodeImportPayload(raw []byte) (json.RawMessage, []importEntry, error) {
	var envelope importPayloadEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, nil, ErrImportMalformed
	}
	if envelope.Entries.err != nil {
		return nil, nil, envelope.Entries.err
	}
	return envelope.LastPeriodStart, envelope.Entries.entries, nil
}

// decodeImportEntries refuses an over-cap list at entry MaxImportEntries+1,
// before the rest of it is read. An entry of the wrong shape does not stop the
// count, so an over-cap file is told it is too large whatever its entries hold.
func decodeImportEntries(list []byte) ([]importEntry, error) {
	decoder := json.NewDecoder(bytes.NewReader(list))
	opening, err := decoder.Token()
	if err != nil {
		return nil, ErrImportMalformed
	}
	if opening == nil {
		return nil, nil
	}

	var entries []importEntry
	malformed := false
	for decoder.More() {
		if len(entries) == MaxImportEntries {
			return nil, ErrImportTooLarge
		}
		var entry importEntry
		if err := decoder.Decode(&entry); err != nil {
			malformed = true
		}
		entry.ExportJSONEntry.CycleFactors = entry.CycleFactors
		entries = append(entries, entry)
	}
	if malformed {
		return nil, ErrImportMalformed
	}
	if _, err := decoder.Token(); err != nil {
		return nil, ErrImportMalformed
	}
	return entries, nil
}
