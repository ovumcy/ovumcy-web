package api

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/gofiber/fiber/v3"
)

// SafeRequestLogPath returns a privacy-safe request path for logs.
// It prefers the matched route template and falls back to a sanitized raw path.
// Control characters are escaped in either form: the log lines print the path
// with %s, so a decoded newline in a request path must not start a forged line.
func SafeRequestLogPath(c fiber.Ctx) string {
	if c == nil {
		return "/"
	}

	rawPath := strings.TrimSpace(c.Path())
	if route := c.Route(); route != nil {
		routePath := strings.TrimSpace(route.Path)
		if routePath == "/*" || routePath == "*" {
			return routePath
		}
		// fiber's unmatched-request fallback route carries the raw path in Path
		// and no handlers; only a registered route's Path is a template. A
		// middleware mounted on a prefix ("/api/v1") is a registered route too and
		// carries the HTTP method, so it is told apart by not covering the whole
		// path, not by its method.
		if routePath != "" && len(route.Handlers) > 0 && routeTemplateCoversPath(routePath, rawPath) {
			return escapeLogControlCharacters(sanitizeLogPathSegments(routePath, sanitizeRequestLogSegment))
		}
	}

	return escapeLogControlCharacters(sanitizeRequestLogPath(rawPath))
}

// routeTemplateCoversPath reports whether template names the whole request path
// segment for segment, as an endpoint route does and a mounted prefix does not.
// A parameter segment (":name") and a "*" / "+" segment match any value; a
// trailing "*" or "+" also covers the rest of the path. A template this cannot
// prove covers the path sends the caller to the sanitized raw path, which is
// always safe: only the generalization of ids is lost.
func routeTemplateCoversPath(template, path string) bool {
	templateSegments := strings.Split(template, "/")
	pathSegments := strings.Split(path, "/")
	for index, segment := range templateSegments {
		last := index == len(templateSegments)-1
		if last && (segment == "*" || segment == "+") && len(pathSegments) > index {
			return true
		}
		if index >= len(pathSegments) {
			return false
		}
		switch {
		case strings.HasPrefix(segment, ":"), segment == "*", segment == "+":
		case !strings.EqualFold(segment, pathSegments[index]):
			return false
		}
	}
	return len(templateSegments) == len(pathSegments)
}

// escapeLogControlCharacters renders every control character as a visible
// escape, so a value printed with %s stays on one line.
func escapeLogControlCharacters(value string) string {
	if !strings.ContainsFunc(value, unicode.IsControl) {
		return value
	}
	var builder strings.Builder
	for _, char := range value {
		switch {
		case !unicode.IsControl(char):
			builder.WriteRune(char)
		case char < 0x100:
			fmt.Fprintf(&builder, "\\x%02x", char)
		default:
			fmt.Fprintf(&builder, "\\u%04x", char)
		}
	}
	return builder.String()
}

// sanitizeRequestLogPath masks a raw request path. Unlike a route template, a
// raw path is request data: a ':'-prefixed segment ("/calendar/feed/:<token>.ics")
// is not a parameter name and must not pass through verbatim.
func sanitizeRequestLogPath(path string) string {
	return sanitizeLogPathSegments(path, sanitizeRawRequestLogSegment)
}

func sanitizeRawRequestLogSegment(segment string) string {
	// Colons and spaces together: a space between two colons must not leave a
	// ':' for sanitizeRequestLogSegment's own TrimSpace to expose.
	return sanitizeRequestLogSegment(strings.TrimLeftFunc(segment, func(char rune) bool {
		return char == ':' || unicode.IsSpace(char)
	}))
}

func sanitizeLogPathSegments(path string, sanitizeSegment func(string) string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "/"
	}

	segments := strings.Split(path, "/")
	for index, segment := range segments {
		if index == 0 {
			continue
		}
		segments[index] = sanitizeSegment(segment)
	}

	sanitized := strings.Join(segments, "/")
	if sanitized == "" {
		return "/"
	}
	if !strings.HasPrefix(sanitized, "/") {
		return "/" + sanitized
	}
	return sanitized
}

func sanitizeRequestLogSegment(segment string) string {
	segment = strings.TrimSpace(segment)
	switch {
	case segment == "":
		return ""
	case strings.HasPrefix(segment, ":"):
		return segment
	case segment == "*":
		return segment
	case isDateRequestLogSegment(segment):
		return ":date"
	case isNumericRequestLogSegment(segment), isUUIDRequestLogSegment(segment):
		return ":id"
	case strings.Contains(segment, "@"):
		return ":email"
	case isOpaqueTokenDotICSSegment(segment):
		// The calendar-feed URL carries its bearer token as "<token>.ics" in a
		// single path segment. The matched-route template already logs this as
		// ":token.ics" (its segment starts with ':'), but this raw-path fallback
		// must mask it too: the trailing ".ics" contains a '.', which
		// isOpaqueRequestLogSegment rejects, so without this case the token VALUE
		// would leak verbatim on the (route-template-unavailable) fallback path.
		return ":token.ics"
	case isOpaqueRequestLogSegment(segment):
		return ":token"
	default:
		// A near-miss of the feed URL ("<token>.ics.bak", "<token>;x") is no
		// route and no whole-segment token, yet still carries the token value.
		return logOpaqueTokenPattern.ReplaceAllString(segment, ":token")
	}
}

func isDateRequestLogSegment(segment string) bool {
	if len(segment) != len("2006-01-02") {
		return false
	}
	for index, char := range segment {
		switch index {
		case 4, 7:
			if char != '-' {
				return false
			}
		default:
			if char < '0' || char > '9' {
				return false
			}
		}
	}
	return true
}

func isNumericRequestLogSegment(segment string) bool {
	if segment == "" {
		return false
	}
	for _, char := range segment {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func isUUIDRequestLogSegment(segment string) bool {
	if len(segment) != 36 {
		return false
	}
	for index, char := range segment {
		switch index {
		case 8, 13, 18, 23:
			if char != '-' {
				return false
			}
		default:
			switch {
			case char >= '0' && char <= '9':
			case char >= 'a' && char <= 'f':
			case char >= 'A' && char <= 'F':
			default:
				return false
			}
		}
	}
	return true
}

// isOpaqueTokenDotICSSegment reports whether segment is an opaque bearer token
// immediately followed by a ".ics" suffix — the shape a calendar-feed URL takes
// in a single raw-path segment ("<token>.ics"). It strips the suffix and reuses
// the same opaque-token test applied to a bare token segment, so the redaction
// threshold is identical whether or not the ".ics" suffix is present.
func isOpaqueTokenDotICSSegment(segment string) bool {
	// Case-folded like IsCalendarFeedRequest: the feed limiter admits ".ICS",
	// so the mask must too, or its 429 path logs the token verbatim.
	const suffix = ".ics"
	if len(segment) < len(suffix) || !strings.EqualFold(segment[len(segment)-len(suffix):], suffix) {
		return false
	}
	return isOpaqueRequestLogSegment(segment[:len(segment)-len(suffix)])
}

func isOpaqueRequestLogSegment(segment string) bool {
	if len(segment) < 24 {
		return false
	}
	for _, char := range segment {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'z':
		case char >= 'A' && char <= 'Z':
		case char == '-', char == '_':
		default:
			return false
		}
	}
	return true
}

var (
	logEmailPattern = regexp.MustCompile(`[^\s@]+@[^\s@]+`)
	// logOpaqueTokenPattern masks long random-looking values: the 48-char
	// calendar-feed token and the 32-char base32 TOTP secret both clear the
	// 24-char floor. The floor exists to keep ordinary words, ids and route
	// components readable, which is also why it cannot be lowered to reach the
	// short secrets below — those get their own shape-specific rules instead.
	logOpaqueTokenPattern = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)
	// logRecoveryCodePattern masks a recovery code: the issued
	// OVUM-XXXX-XXXX-XXXX form (19 chars, below the opaque floor) plus the
	// separator-free and mixed-separator forms the input normalizer also
	// accepts. The "OVUM" literal is what keeps the rule targeted — a bare
	// 12-symbol alphanumeric body is shape-identical to an ordinary identifier,
	// so matching it without the prefix would redact routine diagnostic text.
	// The prefix is deliberately not anchored on a word boundary: matching a
	// code that is glued to a preceding word over-masks, which is the safe
	// direction, while an anchor would let that same input through verbatim.
	logRecoveryCodePattern = regexp.MustCompile(`(?i)OVUM-?[A-Za-z0-9]{4}-?[A-Za-z0-9]{4}-?[A-Za-z0-9]{4}`)
	// logSubmittedCodePattern masks a submitted one-time code: a standalone run
	// of exactly six digits, the length this app pins TOTP codes to (the
	// challenge field declares pattern="[0-9]{6}" and validation uses the RFC
	// 6238 six-digit default). Both the delimiters and the exact length are
	// load-bearing for diagnostic value: an HTTP status (3 digits), a port (up
	// to 5), a year or date component (up to 4), and any longer id, byte count
	// or epoch timestamp (7 or more) all stay readable.
	logSubmittedCodePattern = regexp.MustCompile(`\b[0-9]{6}\b`)
)

// SafeLogError renders a chain error for the request log with PII/secret-shaped
// substrings masked, mirroring SafeRequestLogPath for the ${request_path} tag.
// Handlers currently return only nil or generic *fiber.Error values (verified:
// no handler returns a raw fmt.Errorf carrying user input), so this is
// defense-in-depth: a future handler that does cannot leak an email, an opaque
// token, a recovery code or a submitted code into the always-on Fiber request
// log.
//
// Rule order is load-bearing. The two long-value rules run before the two
// short-value ones, because a short rule firing inside a long match would split
// that match into fragments which no longer meet the long rule's own length
// floor — and those fragments would then be written out verbatim. Masking the
// long shapes first makes them unconditional, and every placeholder written by
// an earlier rule is inert for the rules that follow.
func SafeLogError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	msg = logEmailPattern.ReplaceAllString(msg, ":email")
	msg = logOpaqueTokenPattern.ReplaceAllString(msg, ":token")
	msg = logRecoveryCodePattern.ReplaceAllString(msg, ":code")
	msg = logSubmittedCodePattern.ReplaceAllString(msg, ":code")
	return msg
}
