package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestHelpFlagPrintsUsageWithoutBooting pins that asking for usage never reaches
// the server boot: with no handler wired and an environment that would fail any
// config or database access, the flag is still handled and prints the usage.
func TestHelpFlagPrintsUsageWithoutBooting(t *testing.T) {
	t.Setenv("DB_DRIVER", "not-a-driver")
	t.Setenv("SECRET_KEY", "")
	for _, flag := range []string{"--help", "-h"} {
		t.Run(flag, func(t *testing.T) {
			var out bytes.Buffer
			previous := helpOutput
			helpOutput = &out
			t.Cleanup(func() { helpOutput = previous })

			handled, err := tryRunCLICommandWithHandlers([]string{flag}, cliCommandHandlers{})
			if err != nil || !handled {
				t.Fatalf("%s must be handled without error, got (%t, %v)", flag, handled, err)
			}
			if !strings.Contains(out.String(), "usage: ovumcy") || !strings.Contains(out.String(), "reset-password") {
				t.Fatalf("%s must print the usage, got %q", flag, out.String())
			}
		})
	}
}
