// Package logsafe renders an error or a free-form value for a log line without
// letting it carry a credential-shaped substring or start a forged line. It is
// a leaf package so the request logger, the services and the database layer
// all print an error through the same redactor.
package logsafe

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	emailPattern = regexp.MustCompile(`[^\s@]+@[^\s@]+`)
	// opaqueTokenPattern masks long random-looking values: the 48-char
	// calendar-feed token and the 32-char base32 TOTP secret both clear the
	// 24-char floor. The floor exists to keep ordinary words, ids and route
	// components readable, which is also why it cannot be lowered to reach the
	// short secrets below — those get their own shape-specific rules instead.
	opaqueTokenPattern = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)
	// recoveryCodePattern masks a three-group recovery code, the length issued
	// before codes grew to seven groups: OVUM-XXXX-XXXX-XXXX (19 chars, below
	// the opaque floor) plus the separator-free and mixed-separator forms the
	// input normalizer also accepts. A seven-group code is 32 characters or
	// more in each of those forms, so opaqueTokenPattern, which runs first,
	// masks it whole. The "OVUM" literal is what keeps the rule targeted — a bare
	// 12-symbol alphanumeric body is shape-identical to an ordinary identifier,
	// so matching it without the prefix would redact routine diagnostic text.
	// The prefix is deliberately not anchored on a word boundary: matching a
	// code that is glued to a preceding word over-masks, which is the safe
	// direction, while an anchor would let that same input through verbatim.
	recoveryCodePattern = regexp.MustCompile(`(?i)OVUM-?[A-Za-z0-9]{4}-?[A-Za-z0-9]{4}-?[A-Za-z0-9]{4}`)
	// spacedRecoveryCodePattern finds a code of either length whose groups are
	// typed with spaces, which the input normalizer accepts too. The first
	// submatch is the first three groups, the second whatever could be the
	// remaining four. The match also takes in the token characters glued to
	// either end, so it never leaves the opaque rule a run cut below its floor.
	// A code with a space inside a group of four is not recognised, and the last
	// of seven groups stays readable when a letter or digit is glued to it.
	spacedRecoveryCodePattern = regexp.MustCompile(`(?i)[a-z0-9_-]*OVUM((?:[\s-]*[a-z0-9]{4}){3})((?:[\s-]*(?:[a-z0-9]{4}){1,4}\b){0,4})[a-z0-9_-]*`)
	// submittedCodePattern masks a submitted one-time code: a standalone run
	// of exactly six digits, the length this app pins TOTP codes to (the
	// challenge field declares pattern="[0-9]{6}" and validation uses the RFC
	// 6238 six-digit default). Both the delimiters and the exact length are
	// load-bearing for diagnostic value: an HTTP status (3 digits), a port (up
	// to 5), a year or date component (up to 4), and any longer id, byte count
	// or epoch timestamp (7 or more) all stay readable.
	submittedCodePattern = regexp.MustCompile(`\b[0-9]{6}\b`)
)

// MaskOpaqueTokens replaces every long random-looking run with ":token".
func MaskOpaqueTokens(value string) string {
	return opaqueTokenPattern.ReplaceAllString(value, ":token")
}

// maskSpacedRecoveryCodes replaces a recovery code typed with spaces by
// ":code". A match with no space in its first three groups is a whole code
// followed by ordinary words, which the later rules mask without the words,
// unless enough symbols follow to make it a seven-group code with a space
// inside it.
func maskSpacedRecoveryCodes(value string) string {
	return spacedRecoveryCodePattern.ReplaceAllStringFunc(value, func(match string) string {
		groups := spacedRecoveryCodePattern.FindStringSubmatch(match)
		if strings.ContainsFunc(groups[1], unicode.IsSpace) || spaceInsideLastFourGroups(groups[2]) {
			return ":code"
		}
		return match
	})
}

// spaceInsideLastFourGroups reports whether rest holds the 16 symbols that end
// a seven-group code, with a space before the last of them.
func spaceInsideLastFourGroups(rest string) bool {
	symbols, spaced := 0, false
	for _, char := range rest {
		switch {
		case unicode.IsSpace(char):
			spaced = true
		case char != '-':
			symbols++
		}
		if symbols == 16 {
			return spaced
		}
	}
	return false
}

// EscapeControl renders everything that has no visible form of its own as an
// escape, so a value printed with %s stays on one line and reads as it is:
// control characters, the line and paragraph separators some viewers break a
// line at, invisible format characters, and bytes that are not UTF-8.
func EscapeControl(value string) string {
	if utf8.ValidString(value) && !strings.ContainsFunc(value, invisible) {
		return value
	}
	var builder strings.Builder
	for len(value) > 0 {
		char, size := utf8.DecodeRuneInString(value)
		switch {
		case char == utf8.RuneError && size == 1:
			fmt.Fprintf(&builder, "\\x%02x", value[0])
		case !invisible(char):
			builder.WriteRune(char)
		case char <= unicode.MaxLatin1:
			fmt.Fprintf(&builder, "\\x%02x", char)
		case char <= 0xffff:
			fmt.Fprintf(&builder, "\\u%04x", char)
		default:
			fmt.Fprintf(&builder, "\\U%08x", char)
		}
		value = value[size:]
	}
	return builder.String()
}

func invisible(char rune) bool { return !unicode.IsGraphic(char) }

// BootError renders the error of a fatal boot or CLI line: trimmed, emails
// masked, control characters escaped. It applies none of the opaque-token,
// recovery-code or six-digit-code masks. These errors come from the
// application, the schema and the driver, and no request value reaches them;
// the operator needs the migration, index and env names they carry, many of
// which are long enough for the token mask to erase.
func BootError(err error) string {
	if err == nil {
		return ""
	}
	return EscapeControl(emailPattern.ReplaceAllString(strings.TrimSpace(err.Error()), ":email"))
}

// Error renders an error for a log line with PII/secret-shaped substrings
// masked and every control character escaped, so an error text carrying a
// decoded CR/LF (a driver error echoing a value, a wrapped input) cannot start
// a forged line.
//
// Rule order is load-bearing. The two long-value rules run before the two
// short-value ones, because a short rule firing inside a long match would split
// that match into fragments which no longer meet the long rule's own length
// floor — and those fragments would then be written out verbatim. Masking the
// long shapes first makes them unconditional, and every placeholder written by
// an earlier rule is inert for the rules that follow. The spaced-code rule runs
// before them all: the opaque rule would take the unspaced part of a code and
// leave the rest. The control-character escape runs last, over the interior of
// the message: the trim above only reaches its ends.
func Error(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	msg = emailPattern.ReplaceAllString(msg, ":email")
	msg = maskSpacedRecoveryCodes(msg)
	msg = opaqueTokenPattern.ReplaceAllString(msg, ":token")
	msg = recoveryCodePattern.ReplaceAllString(msg, ":code")
	msg = submittedCodePattern.ReplaceAllString(msg, ":code")
	return EscapeControl(msg)
}
