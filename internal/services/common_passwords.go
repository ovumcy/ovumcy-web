package services

import (
	_ "embed"
	"strings"
)

// commonPasswordsList is the weak-password denylist: the most frequent
// passwords of a public breach corpus that are at least eight characters long
// (the policy minimum, which a password must reach without its padding, so a
// shorter entry could never be what refuses it), followed by a
// curated part this project keeps for guesses the corpus cut-off misses. It is
// compiled into the binary — nothing is fetched at runtime. Source and licence
// are recorded in docs/security/auth-policy-and-rate-limits.md.
//
//go:embed common_passwords.txt
var commonPasswordsList string

// commonPasswords holds the denylist entries, lowercase. A candidate is matched
// case-insensitively, with padding trimmed for the comparison only.
var commonPasswords = func() map[string]struct{} {
	set := make(map[string]struct{})
	for _, entry := range strings.Fields(commonPasswordsList) {
		set[strings.ToLower(entry)] = struct{}{}
	}
	return set
}()

// isCommonPassword ignores padding (visiblePasswordSpan), so a listed password
// is refused whatever whitespace or invisible characters surround it.
func isCommonPassword(password string) bool {
	_, found := commonPasswords[strings.ToLower(visiblePasswordSpan(password))]
	return found
}
