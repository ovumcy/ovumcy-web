package services

import (
	"slices"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// A password is stored and compared exactly as typed. Until this rule, every
// write and every compare trimmed edge whitespace first, so a password that
// began or ended with a space was silently stored as a different, shorter one.
// Accounts written back then hold a hash of the TRIMMED value, and the owner who
// signs in with the same padding still has to reach them: the compare sites try
// the raw input first and, only when it carries edge whitespace, its trimmed
// form as a legacy fallback.

// passwordCandidates lists the values a typed password may have been stored as:
// the input itself, then — only when it differs and is not empty — its trimmed
// form, which is what a hash written before passwords stopped being trimmed
// holds. The list depends on the input alone, never on an account, which is what
// lets the timing equalizers spend the same number of comparisons for an address
// with no account as the real compare spends for one.
func passwordCandidates(input string) []string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" || trimmed == input {
		return []string{input}
	}
	return []string{input, trimmed}
}

// matchPasswordHash compares every candidate against storedHash and reports the
// first that matches (the raw input outranks its trimmed form). Every candidate
// is compared even after a match, so the work a request spends is a function of
// the input alone: a recovery reset that is refused for its code must not cost
// less because the password already matched, and a success must not tell the
// raw form from the legacy one by latency.
//
// The matched value, not the input, is what a stale-cost rehash has to hash:
// hashing the raw input of a legacy account would store the padded form and
// lock the owner out of the trimmed one it has always used.
func matchPasswordHash(storedHash string, input string) (string, bool) {
	matched, found := "", false
	for _, candidate := range passwordCandidates(input) {
		err := bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(candidate))
		// bcrypt compares only the first 72 bytes, so a longer candidate would
		// match any password it starts with. No stored password is that long.
		if err == nil && !found && len(candidate) <= maxPasswordBytes {
			matched, found = candidate, true
		}
	}
	return matched, found
}

// passwordsShareCandidate reports whether one password is a stored form the
// other would sign in with: the same value, or one is the other's trimmed form.
func passwordsShareCandidate(current string, next string) bool {
	return slices.Contains(passwordCandidates(current), next) ||
		slices.Contains(passwordCandidates(next), current)
}
