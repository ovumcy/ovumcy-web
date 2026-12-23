package main

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// A scheduled notify run reads its own environment, so one that is weaker than
// the server's must leave a trace: exactly one warning, and only then.
func TestNotifySaysWhenPrivateAddressesAreAllowed(t *testing.T) {
	for _, tc := range []struct {
		name, registration, value string
		warned                    bool
	}{
		{"off", "open", "false", true},
		{"off, closed registration", "closed", "false", true},
		{"unset, closed registration", "closed", "", true},
		{"unset, open registration", "open", "", false},
		{"unset, registration unset", "", "", false},
		{"on, closed registration", "closed", "true", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setValidBootEnv(t)
			t.Setenv("REGISTRATION_MODE", tc.registration)
			t.Setenv("WEBHOOK_BLOCK_PRIVATE_ADDRESSES", tc.value)

			original := log.Writer()
			var logged bytes.Buffer
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(original) })

			blocked := false
			handled, err := tryRunCLICommandWithHandlers([]string{"notify"}, cliCommandHandlers{
				runNotify: func(_ db.Config, _ string, _ string, _ *time.Location, blockPrivate bool, _ services.WebhookURLPolicy, _ bool, _ []string) error {
					blocked = blockPrivate
					return nil
				},
			})
			if !handled || err != nil {
				t.Fatalf("notify did not run: handled %t, err %v", handled, err)
			}
			if blocked == tc.warned {
				t.Fatalf("the pass got blockPrivate=%t", blocked)
			}
			want := 0
			if tc.warned {
				want = 1
			}
			if got := strings.Count(logged.String(), "WARNING: this run may send reminders to private"); got != want {
				t.Fatalf("%d warnings, want %d; log=%q", got, want, logged.String())
			}
		})
	}
}
