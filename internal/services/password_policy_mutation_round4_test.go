package services

import (
	"slices"
	"strings"
	"testing"
)

// A value with nothing before or after its @ is not an address, so it forbids no
// words of its own.
func TestMR4AnIncompleteAddressGivesNoForbiddenWords(t *testing.T) {
	without := passwordContextWords("")
	for _, email := range []string{"@mailbox.example", "janet@"} {
		if got := passwordContextWords(email); !slices.Equal(got, without) {
			t.Errorf("%q gives the words %v, want %v", email, got, without)
		}
	}
}

func TestMR4AWordOfTheShortestLengthIsForbidden(t *testing.T) {
	word := strings.Repeat("x", minContextWordRunes)
	if got := passwordContextWords(word + "@mailbox.example"); !slices.Contains(got, word) {
		t.Errorf("the words %v do not hold %q, which is %d characters long", got, word, minContextWordRunes)
	}
	if got := passwordContextWords(word[1:] + "@mailbox.example"); slices.Contains(got, word[1:]) {
		t.Errorf("the words %v hold %q, which is shorter than %d characters", got, word[1:], minContextWordRunes)
	}
}
