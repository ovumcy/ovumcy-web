package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"unicode/utf8"
)

// The restore file is decoded one entry at a time, where it stands in the body,
// and its two word lists are reduced while they are read, so what a restore
// holds in memory follows the size of its body, never the number of values in
// it. An array element costs two bytes in the file and dozens once decoded: a
// 16 MiB body of them, a few KiB when compressed, used to take most of a small
// server's memory before the entry count was looked at. Every value read here
// has already passed the syntax check of the decode of the whole body.

// maxImportStringBytes is past what any accepted value takes in the file: the
// longest, a note of MaxDayNotesLength characters, takes at most 12 bytes for
// each when it is written as escapes.
const maxImportStringBytes = 64 << 10

// maxImportNamesCompared bounds the set that finds a day's repeated symptom
// names. It is past the number of symptoms an account can have.
const maxImportNamesCompared = 1024

type importPayloadEnvelope struct {
	Entries        importList[importEntry]         `json:"entries"`
	CustomSymptoms importList[ExportCustomSymptom] `json:"custom_symptoms"`
	// LastPeriodStart is the export's additive, optional onboarding start. It is
	// kept raw so a file from an older release (field absent) and a malformed
	// value both leave the restore of the days untouched.
	LastPeriodStart json.RawMessage `json:"last_period_start"`
}

// importList decodes a list where it stands in the file, without a copy of it.
// err is why its items are refused; it is kept, not returned, because of a
// repeated key only the last value counts.
type importList[T any] struct {
	items []T
	err   error
}

func (list *importList[T]) UnmarshalJSON(raw []byte) error {
	if raw[0] != '[' && raw[0] != 'n' {
		return errImportNotList
	}
	list.items, list.err = decodeImportItems[T](raw)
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
	return walkImportStrings(raw, func(word string) {
		word = strings.TrimSpace(word)
		if word == "" || unknown {
			return
		}
		key := normalizeDayCycleFactorKey(word)
		if key == "" {
			unknown = true
			*factors = append(*factors, word)
			return
		}
		if _, ok := selected[key]; !ok {
			selected[key] = struct{}{}
			*factors = append(*factors, key)
		}
	})
}

// importSymptomNames is a day's custom symptom names in file order, spaced as
// they are stored and one to a line, so that short names take no more room than
// in the file. refused says that a name too long for any symptom was left out.
type importSymptomNames struct {
	lines   string
	refused bool
}

func (names *importSymptomNames) UnmarshalJSON(raw []byte) error {
	*names = importSymptomNames{}
	var lines strings.Builder
	seen := make(map[string]struct{})
	err := walkImportStrings(raw, func(name string) {
		name = normalizeSymptomSpacing(name)
		if len(name) > maxNormalizedSymptomBytes {
			names.refused = true
			return
		}
		if _, again := seen[name]; again || name == "" {
			return
		}
		if len(seen) < maxImportNamesCompared {
			seen[name] = struct{}{}
		}
		if lines.Len() > 0 {
			lines.WriteByte('\n')
		}
		lines.WriteString(name)
	})
	names.lines = lines.String()
	return err
}

// each calls visit with every name in file order until visit returns false.
func (names importSymptomNames) each(visit func(name string) bool) {
	if names.lines == "" {
		return
	}
	for name := range strings.SplitSeq(names.lines, "\n") {
		if !visit(name) {
			return
		}
	}
}

var (
	errImportNotList       = errors.New("import value is not a list")
	errImportNotStringList = errors.New("import value is not a list of strings")
)

// walkImportStrings reads a JSON list of strings value by value. As in a plain
// decode into []string, null stands for an empty list and for an empty string.
func walkImportStrings(raw []byte, visit func(string)) error {
	if raw[0] == 'n' {
		return nil
	}
	if raw[0] != '[' {
		return errImportNotStringList
	}
	for element := range importListElements(raw) {
		value, err := importString(bytes.TrimSpace(element))
		if err != nil {
			return err
		}
		visit(value)
	}
	return nil
}

// importString decodes one JSON string, or null. Text that holds no escape and
// no invalid byte is taken as it stands, which a list of millions needs.
func importString(raw []byte) (string, error) {
	switch raw[0] {
	case 'n':
		return "", nil
	case '"':
	default:
		return "", errImportNotStringList
	}
	if text := raw[1 : len(raw)-1]; bytes.IndexByte(text, '\\') < 0 && utf8.Valid(text) {
		return string(text), nil
	}
	var value string
	err := json.Unmarshal(raw, &value)
	return value, err
}

// importListElements yields the elements of a JSON list as they stand in it.
func importListElements(list []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		start, depth := 1, 0
		for i := 1; i < len(list); i++ {
			switch list[i] {
			case '"':
				i = importStringEnd(list, i+1)
			case '[', '{':
				depth++
			case ']', '}':
				depth--
			case ',':
				if depth > 0 {
					continue
				}
				if !yield(list[start:i]) {
					return
				}
				start = i + 1
			}
		}
		if last := list[start : len(list)-1]; len(bytes.TrimSpace(last)) > 0 {
			yield(last)
		}
	}
}

// importStringEnd returns the index of the quote that ends the JSON string whose
// text starts at from.
func importStringEnd(raw []byte, from int) int {
	for raw[from] != '"' {
		if raw[from] == '\\' {
			from++
		}
		from++
	}
	return from
}

// boundImportStrings shortens every string of a JSON value that is longer than
// maxImportStringBytes: text of invalid bytes or of many words takes several
// times its size when it is decoded. Such a string keeps its start and gets an
// ending that holds it past every length and word rule, so a note is cut as
// any long one, a word stays unknown and a symptom name stays too long. Space
// around it is dropped first and does not count.
func boundImportStrings(value []byte) []byte {
	if len(value) <= maxImportStringBytes {
		return value
	}
	var bounded []byte
	copied := 0
	for i := 0; i < len(value); i++ {
		if value[i] != '"' {
			continue
		}
		start := i + 1
		i = importStringEnd(value, start)
		if i-start <= maxImportStringBytes {
			continue
		}
		bounded = append(bounded, value[copied:start]...)
		text := bytes.TrimSpace(value[start:i])
		if len(text) <= maxImportStringBytes {
			bounded = append(bounded, text...)
		} else {
			bounded = append(bounded, importStringStart(text)...)
			bounded = append(bounded, strings.Repeat("_", maxNormalizedSymptomBytes+1)...)
		}
		copied = i
	}
	if copied == 0 {
		return value
	}
	return append(bounded, value[copied:]...)
}

// importStringStart cuts a JSON string's text just past maxImportStringBytes,
// never inside an escape.
func importStringStart(text []byte) []byte {
	end := 0
	for end < maxImportStringBytes {
		switch {
		case text[end] != '\\':
			end++
		case text[end+1] == 'u':
			end += 6
		default:
			end += 2
		}
	}
	return text[:end]
}

// decodedImport is what a restore reads of a file; the onboarding start is still
// raw.
type decodedImport struct {
	onboardingStart json.RawMessage
	entries         []importEntry
	customSymptoms  []ExportCustomSymptom
}

func decodeImportPayload(raw []byte) (decodedImport, error) {
	var envelope importPayloadEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return decodedImport{}, ErrImportMalformed
	}
	if envelope.Entries.err != nil {
		return decodedImport{}, envelope.Entries.err
	}
	if envelope.CustomSymptoms.err != nil {
		return decodedImport{}, envelope.CustomSymptoms.err
	}
	entries := envelope.Entries.items
	for index := range entries {
		entries[index].ExportJSONEntry.CycleFactors = entries[index].CycleFactors
	}
	return decodedImport{
		onboardingStart: boundImportStrings(envelope.LastPeriodStart),
		entries:         entries,
		customSymptoms:  envelope.CustomSymptoms.items,
	}, nil
}

// decodeImportItems refuses an over-cap list at item MaxImportEntries+1, before
// the rest of it is read. An item of the wrong shape does not stop the count, so
// an over-cap file is told it is too large whatever its items hold.
func decodeImportItems[T any](list []byte) ([]T, error) {
	if list[0] == 'n' {
		return nil, nil
	}
	var items []T
	malformed := false
	for element := range importListElements(list) {
		if len(items) == MaxImportEntries {
			return nil, ErrImportTooLarge
		}
		var item T
		if err := json.Unmarshal(boundImportStrings(element), &item); err != nil {
			malformed = true
		}
		items = append(items, item)
	}
	if malformed {
		return nil, ErrImportMalformed
	}
	return items, nil
}
