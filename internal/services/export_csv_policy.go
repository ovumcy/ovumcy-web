package services

import "unicode"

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
