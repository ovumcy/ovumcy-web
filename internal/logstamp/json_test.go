package logstamp

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func useJSON(t *testing.T) {
	t.Helper()
	SetJSON(true)
	t.Cleanup(func() { SetJSON(false) })
}

// decodeLine holds a written entry to the contract: one newline-terminated
// line, valid UTF-8, one object and nothing after it.
func decodeLine(t *testing.T, line string) map[string]any {
	t.Helper()
	if !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 || !utf8.ValidString(line) {
		t.Fatalf("not exactly one UTF-8 line: %q", line)
	}
	decoder := json.NewDecoder(strings.NewReader(line))
	entry := map[string]any{}
	if err := decoder.Decode(&entry); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		t.Fatalf("data after the object in %q", line)
	}
	return entry
}

func TestASVS_V16_2_4_JSONEntriesCarryTheMessageUnderTheirStream(t *testing.T) {
	useJSON(t)
	zone := time.FixedZone("UTC+3", 3*60*60)
	now := func() time.Time { return time.Date(2026, 12, 15, 21, 4, 5, 0, zone) }

	for _, testCase := range []struct{ stream, want, message string }{
		{"", "app", "started <a&b>\nsecond \x1b[31m line \xff"},
		{StreamDB, "db", `security event: action="forged"`},
	} {
		var out bytes.Buffer
		log.New(Writer{Out: &out, Now: now, Stream: testCase.stream}, "", 0).Print(testCase.message)

		got := decodeLine(t, out.String())
		want := map[string]any{
			"time":    "2026-12-15T18:04:05Z",
			"stream":  testCase.want,
			"message": strings.ToValidUTF8(testCase.message, "\uFFFD"),
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
		if !strings.HasPrefix(out.String(), `{"time":"2026-12-15T18:04:05Z","stream":"`+testCase.want+`"`) {
			t.Errorf("time and stream do not lead the object: %q", out.String())
		}
	}
}

func TestASVS_V16_2_4_JSONSecurityEventFieldsEqualTheInput(t *testing.T) {
	useJSON(t)
	values := map[string]string{
		"action": `quote " and \ back`,
		"path":   "a\nb|c=d e\"f",
		"reason": "Ünïcode — мир <&>",
		"stream": "app",
	}
	var out bytes.Buffer
	log.New(Writer{Out: &out}, "", 0).Printf("security event: action=%q path=%q reason=%q stream=%q",
		values["action"], values["path"], values["reason"], values["stream"])

	got := decodeLine(t, out.String())
	event := map[string]any{}
	for key, value := range values {
		event[key] = value
	}
	if got["stream"] != "audit" || got["message"] != "security event" || !reflect.DeepEqual(got["event"], event) {
		t.Fatalf("got %v, want the audit entry carrying %v", got, event)
	}
}

// A line the reader cannot take whole stays an application line, whole.
func TestASVS_V16_2_4_JSONUnreadableSecurityEventKeepsTheWholeMessage(t *testing.T) {
	useJSON(t)
	for name, message := range map[string]string{
		"no pairs":           `security event: nothing here`,
		"empty key":          `security event: ="x"`,
		"key with a space":   `security event: a b="x"`,
		"unquoted value":     `security event: action=x`,
		"other quoting":      "security event: action=`x`",
		"unterminated":       `security event: action="x`,
		"bad escape":         `security event: action="\q"`,
		"repeated key":       `security event: action="x" action="y"`,
		"no separator":       `security event: action="x"outcome="y"`,
		"trailing separator": `security event: action="x" `,
		"trailing word":      `security event: action="x" tail`,
	} {
		var out bytes.Buffer
		log.New(Writer{Out: &out}, "", 0).Print(message)

		got := decodeLine(t, out.String())
		if got["stream"] != "app" || got["message"] != message || got["event"] != nil {
			t.Errorf("%s: got %v, want the application line %q", name, got, message)
		}
	}
}

func TestASVS_V16_2_4_JSONAccessLineFields(t *testing.T) {
	line := AccessLine(time.Date(2026, 12, 15, 18, 4, 5, 999, time.UTC), 404, 1500*time.Microsecond,
		"GET", `/x/"stream":"audit"`, "")

	got := decodeLine(t, string(line))
	want := map[string]any{
		"time": "2026-12-15T18:04:05Z", "stream": "access", "status": float64(404),
		"latency": "1.5ms", "method": "GET", "path": `/x/"stream":"audit"`, "error": "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestASVS_V16_2_4_TextModeLeavesASecurityEventAsItWas(t *testing.T) {
	var out bytes.Buffer
	now := func() time.Time { return time.Date(2026, 12, 15, 18, 4, 5, 0, time.UTC) }
	log.New(Writer{Out: &out, Now: now, Stream: StreamDB}, "", 0).Print("security event: action=\"a\"\x1b[0m")

	if got, want := out.String(), "2026-12-15T18:04:05Z security event: action=\"a\"\x1b[0m\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestASVS_V16_2_4_ParseFormatAcceptsTwoValuesAndRefusesTheRest(t *testing.T) {
	for value, want := range map[string]bool{"": false, "  ": false, "text": false, "TEXT": false, "json": true, "JSON": true, " Json ": true} {
		if got, err := ParseFormat(value); err != nil || got != want {
			t.Errorf("ParseFormat(%q) = %t, %v; want %t", value, got, err, want)
		}
	}
	for _, value := range []string{"jsonl", "plain", "1"} {
		_, err := ParseFormat(value)
		if err == nil || err.Error() != `invalid LOG_FORMAT="`+value+`": expected text or json` {
			t.Errorf("ParseFormat(%q) error = %v", value, err)
		}
	}
}
