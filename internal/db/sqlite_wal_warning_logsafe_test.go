package db

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// ASVS V16.4.1: the WAL warning prints the driver's own text, so an embedded
// line break must leave as an escape and never start a second log line.
func TestASVS_V16_4_1_WALWarningEscapesDriverLineBreaks(t *testing.T) {
	var logged []string
	warnIncompleteSQLiteJournalTruncate(errors.New("checkpoint failed: boom\nsecurity event: forged"), func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	if len(logged) != 1 || strings.ContainsAny(logged[0], "\r\n") {
		t.Fatalf("expected one single-line warning, got %q", logged)
	}
}
