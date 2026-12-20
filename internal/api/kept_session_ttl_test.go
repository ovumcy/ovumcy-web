package api

import (
	"testing"
	"time"
)

// A re-issue keeps what is left of the replaced session, never more than the
// ceiling, and a session that ended while the request ran is not re-issued.
func TestKeptSessionTTLNeverOutlivesTheReplacedSession(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ceiling := 7 * 24 * time.Hour
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }

	cases := map[string]struct {
		expiresAt *time.Time
		wantTTL   time.Duration
		wantOK    bool
	}{
		"unreadable dates take the ceiling": {nil, ceiling, true},
		"remaining below the ceiling":       {at(time.Hour), time.Hour, true},
		"remaining above the ceiling":       {at(30 * 24 * time.Hour), ceiling, true},
		"ended during the request":          {at(-time.Second), 0, false},
		"ending exactly now":                {at(0), 0, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ttl, ok := keptSessionTTL(tc.expiresAt, now, ceiling)
			if ttl != tc.wantTTL || ok != tc.wantOK {
				t.Fatalf("keptSessionTTL = (%v, %v), want (%v, %v)", ttl, ok, tc.wantTTL, tc.wantOK)
			}
		})
	}
}
