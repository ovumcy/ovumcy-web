package logstamp

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"
	"time"
)

func TestWriterStampsEachEntryInUTCWithAZoneMarker(t *testing.T) {
	var out bytes.Buffer
	zone := time.FixedZone("UTC+3", 3*60*60)
	logger := log.New(Writer{Out: &out, Now: func() time.Time {
		return time.Date(2026, 12, 15, 21, 4, 5, 0, zone)
	}}, "", 0)

	logger.Print("security event: kind=\"auth.logout\"")

	if got, want := out.String(), "2026-12-15T18:04:05Z security event: kind=\"auth.logout\"\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("sink closed") }

func TestWriterUsesTheWallClockWhenNoClockIsInjected(t *testing.T) {
	var out bytes.Buffer
	before := time.Now().UTC().Truncate(time.Second)

	if n, err := (Writer{Out: &out}).Write([]byte("line\n")); err != nil || n != len("line\n") {
		t.Fatalf("Write = %d, %v", n, err)
	}

	stamp, _, _ := strings.Cut(out.String(), " ")
	parsed, err := time.Parse(time.RFC3339, stamp)
	if err != nil || parsed.Before(before) || parsed.Location() != time.UTC {
		t.Fatalf("stamp %q (%v) is not a current UTC RFC 3339 time", stamp, err)
	}
}

func TestWriterReportsTheSinkError(t *testing.T) {
	if n, err := (Writer{Out: failingWriter{}}).Write([]byte("line\n")); err == nil || n != 0 {
		t.Fatalf("Write = %d, %v; want 0 and the sink error", n, err)
	}
}
