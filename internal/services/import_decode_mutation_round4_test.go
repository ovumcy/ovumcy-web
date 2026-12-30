package services

import (
	"encoding/json"
	"strings"
	"testing"
)

// Only a string over the limit is shortened. One that takes exactly the limit,
// and a short one far into the file, come back byte for byte, spaces included.
func TestMR4AStringWithinTheLimitIsLeftAsItIs(t *testing.T) {
	atLimit := " " + strings.Repeat("a", maxImportStringBytes-2) + " "
	value := `["` + atLimit + `"," b "]`
	if got := string(boundImportStrings([]byte(value))); got != value {
		t.Fatalf("%d bytes came back as %d, want the value unchanged", len(value), len(got))
	}
}

// Space around a string does not count, so text of exactly the limit is whole.
func TestMR4SpaceAroundAStringDoesNotCount(t *testing.T) {
	text := strings.Repeat("a", maxImportStringBytes)
	if got, want := string(boundImportStrings([]byte(`["  `+text+`  "]`))), `["`+text+`"]`; got != want {
		t.Fatalf("got %d bytes, want the %d of the text without the space around it", len(got), len(want))
	}
}

// Escaped spaces are longer than the limit in the file and nothing once decoded:
// the ending alone keeps the shortened name past every length rule.
func TestMR4AShortenedNameStaysTooLong(t *testing.T) {
	value := `["` + strings.Repeat(`\u0020`, maxImportStringBytes/6+2) + `x"]`
	var names importSymptomNames
	if err := json.Unmarshal(boundImportStrings([]byte(value)), &names); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !names.refused || names.lines != "" {
		t.Fatalf("refused = %t, %d bytes kept; want the name refused", names.refused, len(names.lines))
	}
}
