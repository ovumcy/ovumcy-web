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

// importPayloadEnvelope is what the file carries besides its entries.
type importPayloadEnvelope struct {
	// LastPeriodStart is the export's additive, optional onboarding start. It is
	// kept raw so a file from an older release (field absent) and a malformed
	// value both leave the restore of the days untouched.
	LastPeriodStart json.RawMessage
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

var errImportNotStringList = errors.New("import value is not a list of strings")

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

// decodeImportPayload reads the file's entries and its onboarding start. An
// over-cap file is refused at entry MaxImportEntries+1, before the rest of the
// list is read.
func decodeImportPayload(raw []byte) (importPayloadEnvelope, []importEntry, error) {
	// Settles the syntax of the whole document, so an error below can only be a
	// value of the wrong type.
	if !json.Valid(raw) {
		return importPayloadEnvelope{}, nil, ErrImportMalformed
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil || (opening != nil && opening != json.Delim('{')) {
		return importPayloadEnvelope{}, nil, ErrImportMalformed
	}

	var envelope importPayloadEnvelope
	var entries []importEntry
	for opening != nil && decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return importPayloadEnvelope{}, nil, ErrImportMalformed
		}
		// Keys match without case, as they do in a decode into a struct.
		name, _ := token.(string)
		if strings.EqualFold(name, "entries") {
			if entries, err = decodeImportEntries(decoder); err != nil {
				return importPayloadEnvelope{}, nil, err
			}
			continue
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return importPayloadEnvelope{}, nil, ErrImportMalformed
		}
		if strings.EqualFold(name, "last_period_start") {
			envelope.LastPeriodStart = value
		}
	}
	return envelope, entries, nil
}

// decodeImportEntries reads the list the decoder stands at. An entry of the
// wrong shape does not stop the count, so an over-cap file is told it is too
// large whatever its entries hold.
func decodeImportEntries(decoder *json.Decoder) ([]importEntry, error) {
	opening, err := decoder.Token()
	if err != nil || (opening != nil && opening != json.Delim('[')) {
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
