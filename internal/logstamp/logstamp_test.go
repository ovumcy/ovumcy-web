package logstamp

import (
	"bytes"
	"log"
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
