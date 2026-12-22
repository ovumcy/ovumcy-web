package services

import (
	"errors"
	"net/url"
	"strings"
	"sync/atomic"
	"unicode"
)

// ErrWeakPassword is the length failure: fewer than the minimum number of
// characters. The policy has no composition rule — no required upper-case
// letter, lower-case letter or digit — so length is the only way to be weak.
var ErrWeakPassword = errors.New("weak password")

// ErrPasswordTooLong is the length failure, kept SEPARATE from ErrWeakPassword
// on purpose. While both refusals shared one sentinel, the single message had
// to recite every requirement even when exactly one of them was broken, and the
// recital could not name the only fact that helps here — that the limit is
// counted in bytes. Whoever pasted a long non-Latin passphrase was told to add
// an uppercase letter it already had.
var ErrPasswordTooLong = errors.New("password too long")

// ErrPasswordTooCommon refuses a password that is on the common-password list
// (OVW-012). It has its own message: the weak one recites a length rule this
// password already meets.
var ErrPasswordTooCommon = errors.New("password too common")

// ErrPasswordContextWord refuses a password that contains a word specific to
// this account or instance: the product name, the account's email local part
// or domain label, or the host the instance is served from. It wraps
// ErrPasswordTooCommon so every layer that maps the common-password refusal
// answers it with the same owner-facing message, which names both causes;
// callers that must tell the two apart test for this sentinel first.
var ErrPasswordContextWord error = passwordContextWordError{}

// passwordContextWordError is the concrete type behind ErrPasswordContextWord.
type passwordContextWordError struct{}

func (passwordContextWordError) Error() string { return "password contains a context word" }

// Is makes a context-word refusal match ErrPasswordTooCommon under errors.Is.
func (passwordContextWordError) Is(target error) bool { return target == ErrPasswordTooCommon }

// maxPasswordBytes mirrors bcrypt's hard input limit: GenerateFromPassword
// rejects anything longer than 72 bytes, which without this guard surfaced
// as an opaque internal error instead of a stable validation error.
const maxPasswordBytes = 72

// minPasswordRunes is the shortest accepted password, counted in code points.
const minPasswordRunes = 8

// minContextWordRunes is the shortest context word that is matched as a
// substring. A shorter word ("al", "jo") sits inside so many unrelated
// passwords that matching it would refuse nearly anything.
const minContextWordRunes = 4

// productContextWord is the product name every instance shares.
const productContextWord = "ovumcy"

// instanceHost holds the lower-case host (without port) the instance is served
// from, taken from PUBLIC_BASE_URL. Empty means unset. It is process-wide
// because the password policy is reached from the web services and the CLI
// alike, and each of them configures it once at start-up.
var instanceHost atomic.Value

// ConfigurePasswordPolicyInstanceHost records the host of PUBLIC_BASE_URL as a
// context word. An empty or unparsable value clears it.
func ConfigurePasswordPolicyInstanceHost(publicBaseURL string) {
	host := ""
	if strings.TrimSpace(publicBaseURL) != "" {
		if parsed, err := url.Parse(strings.TrimSpace(publicBaseURL)); err == nil {
			host = strings.ToLower(parsed.Hostname())
		}
	}
	instanceHost.Store(host)
}

func configuredInstanceHost() string {
	host, _ := instanceHost.Load().(string)
	return host
}

// ValidatePasswordStrength is the whole password policy. There is deliberately
// NO composition rule (no required upper-case, lower-case or digit): length
// and what a password is not allowed to be carry the strength. A password must:
//
//   - have at least minPasswordRunes code points and at most maxPasswordBytes
//     bytes. The two ends are counted in deliberately DIFFERENT units, because
//     the reasons behind them differ: the minimum is what a person perceives as
//     typing eight characters, the maximum is bcrypt's input limit, which knows
//     nothing about code points. A passphrase in a non-Latin script therefore
//     reaches the maximum at roughly half the character count of a Latin one,
//     and emoji sooner still. Owner-facing copy must say so — every locale's
//     auth.password_requirements and auth.error.password_too_long carry the
//     qualifier that letters outside the Latin alphabet count as several.
//   - reach that minimum without the padding at either end (visiblePasswordSpan):
//     "123456" between two spaces is six characters to anyone guessing it.
//   - hold a visible character: one made of padding only is refused as too common.
//   - not be on the embedded common-password list (case-insensitive, padding
//     ignored for the comparison only).
//   - not contain a context word: the product name, the email's local part and
//     domain label, or the instance host (see passwordContextWords). email may
//     be empty when the caller has no account address; the product name and
//     the instance host still apply.
//
// PRECEDENCE, for a password that breaks more than one rule at once: too long
// beats padding only beats too short beats too common beats context word. Too
// long can meet too short only through padding; without it the longest UTF-8
// rune is four bytes, so seven runes reach 28 bytes at most.
//
// Regression: TestValidatePasswordStrengthDistinguishesTooLongFromWeak.
func ValidatePasswordStrength(password string, email string) error {
	if len([]rune(password)) < minPasswordRunes {
		return ErrWeakPassword
	}
	if len(password) > maxPasswordBytes {
		return ErrPasswordTooLong
	}
	span := visiblePasswordSpan(password)
	if span == "" {
		return ErrPasswordTooCommon
	}
	if len([]rune(span)) < minPasswordRunes {
		return ErrWeakPassword
	}
	if isCommonPassword(password) {
		return ErrPasswordTooCommon
	}
	if passwordContainsContextWord(password, email) {
		return ErrPasswordContextWord
	}
	return nil
}

// visiblePasswordSpan is the password from its first to its last visible
// character. It is only judged: what is stored and compared keeps the padding.
func visiblePasswordSpan(password string) string {
	return strings.TrimFunc(password, isInvisiblePasswordRune)
}

// brailleBlank renders as an empty cell, yet Unicode classes it as a symbol.
const brailleBlank = '\u2800'

// isInvisiblePasswordRune reports whether r shows nothing where it stands:
// whitespace, control and format characters, and the code points renderers are
// told to ignore.
func isInvisiblePasswordRune(r rune) bool {
	return r == brailleBlank || unicode.IsSpace(r) ||
		unicode.In(r, unicode.Cc, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// passwordContainsContextWord reports whether the lower-cased password holds
// any of the context words.
func passwordContainsContextWord(password string, email string) bool {
	lowered := strings.ToLower(password)
	for _, word := range passwordContextWords(email) {
		if strings.Contains(lowered, word) {
			return true
		}
	}
	return false
}

// passwordContextWords lists the lower-case words a password may not contain:
// the product name; the email's local part (whole, and each alphanumeric run
// of it) and its domain labels except the final one (the public suffix); the
// instance host (whole, and its labels except the final one). Words shorter
// than minContextWordRunes are dropped, except the product name.
func passwordContextWords(email string) []string {
	words := []string{productContextWord}
	if local, domain, ok := splitEmailForContext(email); ok {
		words = appendContextWord(words, local)
		words = appendContextRuns(words, local)
		words = appendContextWord(words, domain)
		words = appendContextLabels(words, domain)
	}
	if host := configuredInstanceHost(); host != "" {
		words = appendContextWord(words, host)
		words = appendContextLabels(words, host)
	}
	return words
}

func splitEmailForContext(email string) (local string, domain string, ok bool) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(normalized, "@")
	if at <= 0 || at == len(normalized)-1 {
		return "", "", false
	}
	return normalized[:at], normalized[at+1:], true
}

func appendContextWord(words []string, word string) []string {
	if len([]rune(word)) < minContextWordRunes {
		return words
	}
	return append(words, word)
}

// appendContextRuns adds each run of letters and digits in value, so
// "jane.doe+tag" contributes "jane", "doe" (dropped as short) and "tag"
// (dropped as short) beside the whole local part.
func appendContextRuns(words []string, value string) []string {
	for _, run := range strings.FieldsFunc(value, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		words = appendContextWord(words, run)
	}
	return words
}

// appendContextLabels adds every dot-separated label of a host or domain
// except the last: the last is the public suffix ("com"), which says nothing
// about this account or instance.
func appendContextLabels(words []string, host string) []string {
	labels := strings.Split(host, ".")
	for _, label := range labels[:len(labels)-1] {
		words = appendContextWord(words, label)
	}
	return words
}
