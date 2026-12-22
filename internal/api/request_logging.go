package api

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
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

	return truncateLogPath(escapeLogControlCharacters(sanitizeRequestLogPath(rawPath)))
}

// maxLoggedRawPathBytes bounds a raw path in a log line. The client chooses its
// length up to the request header limit, and the container log is capped in
// size, so without a bound a few requests evict the lines worth keeping.
const maxLoggedRawPathBytes = 1024

// truncateLogPath takes an already sanitized path: cutting before the masking
// could leave the head of a token too short to be recognised as one.
func truncateLogPath(path string) string {
	if len(path) <= maxLoggedRawPathBytes {
		return path
	}
	end := maxLoggedRawPathBytes
	for end > 0 && !utf8.RuneStart(path[end]) {
		end--
	}
	return path[:end] + "...(truncated)"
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
	return logsafe.EscapeControl(value)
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
		return logsafe.MaskOpaqueTokens(segment)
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

// SafeLogError renders a chain error for the request log with PII/secret-shaped
// substrings masked and control characters escaped, mirroring
// SafeRequestLogPath for the ${request_path} tag. Handlers currently return
// only nil or generic *fiber.Error values, so this is defense-in-depth: a
// future handler that returns a raw error cannot leak an email, an opaque
// token, a recovery code or a submitted code into the always-on Fiber request
// log, nor forge a line with an embedded CR/LF. The redactor itself lives in
// logsafe so the lower layers print their errors through the same rules.
func SafeLogError(err error) string {
	return logsafe.Error(err)
}
