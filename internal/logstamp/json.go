package logstamp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The stream names of a JSON entry.
const (
	StreamApp    = "app"
	StreamAudit  = "audit"
	StreamAccess = "access"
	StreamDB     = "db"
)

const securityEventMessage = "security event"

// jsonMode is set once at start, before anything logs; text is the default.
var jsonMode atomic.Bool

// ParseFormat reads the two accepted spellings of a log format. Empty means
// text, the default.
func ParseFormat(value string) (isJSON bool, err error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "text":
		return false, nil
	case "json":
		return true, nil
	default:
		return false, fmt.Errorf("invalid LOG_FORMAT=%q: expected text or json", value)
	}
}

// SetJSON selects the output format of every Writer in the process.
func SetJSON(enabled bool) { jsonMode.Store(enabled) }

// JSON reports whether the process writes its log lines as JSON objects.
func JSON() bool { return jsonMode.Load() }

// header is the pair of fields every entry starts with.
type header struct {
	Time   string `json:"time"`
	Stream string `json:"stream"`
}

type messageEntry struct {
	header
	Message string `json:"message"`
}

type auditEntry struct {
	header
	Message string            `json:"message"`
	Event   map[string]string `json:"event"`
}

type accessEntry struct {
	header
	Status  int    `json:"status"`
	Latency string `json:"latency"`
	Method  string `json:"method"`
	Path    string `json:"path"`
	Error   string `json:"error"`
}

func newHeader(now time.Time, stream string) header {
	return header{Time: now.UTC().Format(time.RFC3339), Stream: stream}
}

// AccessLine renders one request-log entry. The caller passes values already
// masked for the log; nothing is masked here.
func AccessLine(now time.Time, status int, latency time.Duration, method, path, errText string) []byte {
	return encodeLine(accessEntry{
		header:  newHeader(now, StreamAccess),
		Status:  status,
		Latency: latency.String(),
		Method:  method,
		Path:    path,
		Error:   errText,
	})
}

// entryLine renders one logger entry. An application entry that is a whole
// security event goes to the audit stream with its pairs as fields.
func entryLine(now time.Time, stream string, p []byte) []byte {
	message := strings.TrimSuffix(string(p), "\n")
	if stream == "" {
		stream = StreamApp
	}
	if stream == StreamApp {
		if pairs, found := strings.CutPrefix(message, securityEventMessage+": "); found {
			if event, ok := parsePairs(pairs); ok {
				return encodeLine(auditEntry{
					header:  newHeader(now, StreamAudit),
					Message: securityEventMessage,
					Event:   event,
				})
			}
		}
	}
	return encodeLine(messageEntry{header: newHeader(now, stream), Message: message})
}

// parsePairs reads space-separated key="value" pairs, the values quoted as %q
// quotes them. It answers false for anything it cannot read whole, a repeated
// key included, so that no part of a line is ever dropped.
func parsePairs(text string) (map[string]string, bool) {
	pairs := map[string]string{}
	for {
		key, rest, found := strings.Cut(text, "=")
		if !found || key == "" || strings.ContainsAny(key, ` "`) || !strings.HasPrefix(rest, `"`) {
			return nil, false
		}
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, false
		}
		value, err := strconv.Unquote(quoted)
		if _, repeated := pairs[key]; repeated || err != nil {
			return nil, false
		}
		pairs[key] = value
		if rest = rest[len(quoted):]; rest == "" {
			return pairs, true
		}
		if text, found = strings.CutPrefix(rest, " "); !found {
			return nil, false
		}
	}
}

// encodeLine writes one object and its newline. The entry types hold only
// strings and integers, which cannot fail to encode; invalid UTF-8 is replaced
// and control characters are escaped.
func encodeLine(entry any) []byte {
	var line bytes.Buffer
	encoder := json.NewEncoder(&line)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(entry)
	return line.Bytes()
}
