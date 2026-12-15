// Package logstamp prefixes each log line with an RFC 3339 UTC timestamp, so
// a line read on another host or after a DST change still names its instant.
// The standard library's log flags can print only local or UTC time without a
// zone marker.
package logstamp

import (
	"io"
	"time"
)

// Writer stamps every Write; log.Logger issues exactly one Write per entry.
type Writer struct {
	Out io.Writer
	Now func() time.Time
}

func (w Writer) Write(p []byte) (int, error) {
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	line := make([]byte, 0, len(time.RFC3339)+1+len(p))
	line = now().UTC().AppendFormat(line, time.RFC3339)
	line = append(line, ' ')
	line = append(line, p...)
	if _, err := w.Out.Write(line); err != nil {
		return 0, err
	}
	return len(p), nil
}
