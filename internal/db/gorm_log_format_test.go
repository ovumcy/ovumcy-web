package db

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/logstamp"
)

// Not parallel: the log format is process state.
func TestASVS_V16_2_4_DatabaseLoggerWritesOneJSONObjectWithoutColourCodes(t *testing.T) {
	logOnce := func() string {
		var output bytes.Buffer
		newDatabaseLogger(&output).Error(t.Context(), "failed: %v", errors.New("no row for owner@example.com\nforged line"))
		return output.String()
	}

	if text := logOnce(); !strings.Contains(text, "\x1b[") {
		t.Fatalf("the text line lost its colours, so the JSON assertion below proves nothing: %q", text)
	}

	logstamp.SetJSON(true)
	t.Cleanup(func() { logstamp.SetJSON(false) })
	line := logOnce()

	var entry struct{ Stream, Message string }
	if strings.Count(line, "\n") != 1 || json.Unmarshal([]byte(line), &entry) != nil {
		t.Fatalf("not one JSON object on one line: %q", line)
	}
	if entry.Stream != "db" || strings.Contains(entry.Message, "\x1b") || !strings.Contains(entry.Message, "failed: ") {
		t.Fatalf("unexpected database entry: %+v", entry)
	}
	if strings.Contains(line, "owner@example.com") {
		t.Fatalf("the JSON entry carries the address the text line masks: %q", line)
	}
}
