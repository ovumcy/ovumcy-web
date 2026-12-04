package services

import (
	"strings"
	"unicode"
)

// sanitizeCSVTextList guards each item before the "; " join as well as the
// joined cell: a spreadsheet that imports with ';' as its separator (the
// de/fr default) splits the cell back into items, and each one then starts a
// cell of its own.
func sanitizeCSVTextList(items []string) string {
	guarded := make([]string, len(items))
	for index, item := range items {
		guarded[index] = sanitizeCSVTextCell(item)
	}
	return sanitizeCSVTextCell(strings.Join(guarded, "; "))
}

func sanitizeCSVTextCell(value string) string {
	if value == "" {
		return ""
	}

	if hasDangerousCSVPrefix(value) {
		return "'" + value
	}
	return value
}

// hasDangerousCSVPrefix reads past every leading space, invisible format
// character and non-breaking space a spreadsheet skips before it decides a
// cell is a formula, and checks the first visible character, full-width
// operators included.
func hasDangerousCSVPrefix(value string) bool {
	for _, char := range value {
		switch char {
		case '=', '+', '-', '@', '\t', '\r', '\n', '＝', '＋', '－', '＠':
			return true
		}
		if unicode.IsSpace(char) || unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
			continue
		}
		return false
	}
	return false
}
