package services

import "testing"

// A spreadsheet skips leading blanks and invisible characters before it reads
// a formula, and some locales accept full-width operators: the guard reads past
// the same characters, so none of these opens as a formula. The byte escapes
// spell U+00A0, U+200B, U+FEFF, U+3000, U+FF1D and U+FF20.
func TestSanitizeCSVTextCellNeutralizesAFormulaBehindInvisibleLeadingCharacters(t *testing.T) {
	for _, value := range []string{
		"=1+1",
		"  =1+1",
		"\xc2\xa0=HYPERLINK(\"x\")",
		"\xe2\x80\x8b=1+1",
		"\xef\xbb\xbf@SUM(A1)",
		"\xe3\x80\x80+1",
		"\x00-1",
		"\xef\xbc\x9d1+1",
		"\xef\xbc\xa0SUM(A1)",
		"\t=1",
	} {
		if got := sanitizeCSVTextCell(value); got != "'"+value {
			t.Fatalf("%q exported as %q, want it neutralized", value, got)
		}
	}
	for _, value := range []string{"", "headache", " cramps", "1+1", "a=b", "   ", "\xe2\x80\x8b\xef\xbb\xbf"} {
		if got := sanitizeCSVTextCell(value); got != value {
			t.Fatalf("%q exported as %q, want it unchanged", value, got)
		}
	}
}

// A ';'-separated import (the de/fr spreadsheet default) splits a joined list
// cell back into its items, so an item behind the first one is a cell start too.
func TestSanitizeCSVTextListNeutralizesEveryItemNotOnlyTheFirst(t *testing.T) {
	cases := []struct {
		items []string
		want  string
	}{
		{[]string{"headache", "=HYPERLINK(\"x\")"}, "headache;' =HYPERLINK(\"x\")"},
		{[]string{"a", "+1", "\xe2\x80\x8b@SUM(A1)"}, "a;' +1;' \xe2\x80\x8b@SUM(A1)"},
		{[]string{"=1", "b"}, "'=1; b"},
		{[]string{"\xe2\x80\x8b", "-1"}, "\xe2\x80\x8b;' -1"},
		{[]string{"cramps", "a=b"}, "cramps; a=b"},
		// An item or a note with its own ';' splits there too.
		{[]string{"a;=1+1"}, "a;'=1+1"},
		{nil, ""},
	}
	for _, tc := range cases {
		if got := sanitizeCSVTextList(tc.items); got != tc.want {
			t.Fatalf("%q exported as %q, want %q", tc.items, got, tc.want)
		}
	}
	if got := sanitizeCSVTextCell(`x;=HYPERLINK("http://a","b")`); got != `x;'=HYPERLINK("http://a","b")` {
		t.Fatalf("a note's formula after ';' exported as %q", got)
	}
}
