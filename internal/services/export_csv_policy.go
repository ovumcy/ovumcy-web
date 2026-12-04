package services

import (
	"strings"
	"unicode"
)

func sanitizeCSVTextList(items []string) string {
	return sanitizeCSVTextCell(strings.Join(items, "; "))
}

// sanitizeCSVTextCell neutralizes a formula at the start of the cell and after
// every ';': a spreadsheet that imports with ';' as its separator (the de/fr
// default) splits the cell there, and each piece then starts a cell of its own.
func sanitizeCSVTextCell(value string) string {
	if value == "" {
		return ""
	}

	pieces := strings.Split(value, ";")
	for index, piece := range pieces {
		if hasDangerousCSVPrefix(piece) {
			pieces[index] = "'" + piece
		}
	}
	return strings.Join(pieces, ";")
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
