package services

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxSymptomNameLength = 40
	maxSymptomIconLength = 16
	defaultSymptomIcon   = "✨"
	defaultSymptomColor  = "#E8799F"
)

var (
	hexSymptomColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
)

func normalizeSymptomNameInput(raw string) (string, error) {
	name := normalizeSymptomSpacing(raw)
	if name == "" {
		return "", ErrSymptomNameRequired
	}
	if utf8.RuneCountInString(name) > maxSymptomNameLength {
		return "", ErrSymptomNameTooLong
	}
	if containsInvalidPlainTextLabelRune(name) {
		return "", ErrSymptomNameInvalidCharacters
	}
	return name, nil
}

func normalizeSymptomNameKey(raw string) string {
	return strings.ToLower(normalizeSymptomSpacing(raw))
}

// maxNormalizedSymptomBytes is past every name the length rule accepts now or
// accepted in an earlier release (80 characters).
const maxNormalizedSymptomBytes = 1024

// normalizeSymptomSpacing goes word by word and stops past
// maxNormalizedSymptomBytes: a restore passes names of any length here, and a
// list of the words of a long one takes many times its size. What is left of
// such a name is still too long for the length rule.
func normalizeSymptomSpacing(raw string) string {
	var spaced strings.Builder
	for word := range strings.FieldsSeq(strings.ToValidUTF8(raw, "")) {
		if spaced.Len() > 0 {
			spaced.WriteByte(' ')
		}
		spaced.WriteString(strings.ToValidUTF8(word[:min(len(word), maxNormalizedSymptomBytes+utf8.UTFMax)], ""))
		if spaced.Len() > maxNormalizedSymptomBytes {
			break
		}
	}
	return spaced.String()
}

// normalizeSymptomIconInput trims and validates a custom symptom icon. Empty
// input falls back to the default icon. Like the name and display-name label
// policy, markup-like ("<"/">") and control characters are rejected (not
// stripped), and the icon is length-bounded. Errors reuse the symptom-name
// error values so this rarely-hit (API-only) edge needs no new i18n keys.
func normalizeSymptomIconInput(raw string) (string, error) {
	icon := strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	if icon == "" {
		return defaultSymptomIcon, nil
	}
	if utf8.RuneCountInString(icon) > maxSymptomIconLength {
		return "", ErrSymptomNameTooLong
	}
	// "?" is the glyph the interface paints for an icon it cannot show, so a
	// stored "?" would be indistinguishable from a broken one.
	if icon == "?" || containsInvalidPlainTextLabelRune(icon) {
		return "", ErrSymptomNameInvalidCharacters
	}
	return icon, nil
}

func normalizeSymptomColorInput(raw string) (string, error) {
	color := strings.TrimSpace(strings.ToUpper(strings.ToValidUTF8(raw, "")))
	if color == "" {
		return "", ErrInvalidSymptomColor
	}
	if !hexSymptomColorPattern.MatchString(color) {
		return "", ErrInvalidSymptomColor
	}
	return color, nil
}

func resolveSymptomColorInput(raw string, fallback string) (string, error) {
	color := strings.TrimSpace(strings.ToUpper(strings.ToValidUTF8(raw, "")))
	if color == "" {
		color = strings.TrimSpace(strings.ToUpper(strings.ToValidUTF8(fallback, "")))
	}
	if color == "" {
		color = defaultSymptomColor
	}
	return normalizeSymptomColorInput(color)
}
