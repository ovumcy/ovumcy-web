package main

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func TestTryRunCLICommandWithHandlersDispatchesSetupCode(t *testing.T) {
	setValidBootEnv(t)
	t.Setenv("SECRET_KEY", strongTestKey)
	t.Setenv("REGISTRATION_MODE", "")

	var got []string
	handled, err := tryRunCLICommandWithHandlers([]string{"setup-code", "extra"}, cliCommandHandlers{
		runSetupCode: func(databaseConfig db.Config, mode services.RegistrationMode, secretKey string, args []string) error {
			got = append([]string{string(databaseConfig.Driver), string(mode), secretKey}, args...)
			return nil
		},
	})
	if !handled || err != nil {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if want := []string{string(db.DriverSQLite), string(services.RegistrationModeFirstOwner), strongTestKey, "extra"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("the handler did not receive the resolved mode, key and arguments (%d values)", len(got))
	}

	if handled, err := tryRunCLICommandWithHandlers([]string{"setup-code"}, cliCommandHandlers{}); !handled || err == nil {
		t.Fatalf("a missing handler: handled=%t err=%v", handled, err)
	}
	for name, testCase := range map[string]struct{ env, value, want string }{
		"database": {"DB_DRIVER", "nothing", "invalid database config"},
		"mode":     {"REGISTRATION_MODE", "sometimes", "REGISTRATION_MODE"},
		"key":      {"SECRET_KEY", "", "invalid SECRET_KEY:"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(testCase.env, testCase.value)
			handled, err := tryRunCLICommandWithHandlers([]string{"setup-code"}, cliCommandHandlers{
				runSetupCode: func(db.Config, services.RegistrationMode, string, []string) error {
					t.Fatal("the command ran on an unusable setting")
					return nil
				},
			})
			if !handled || err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("handled=%t err=%v, want %q", handled, err, testCase.want)
			}
		})
	}
}

// The start names the command that prints the setup code, and only where the
// sign-up asks for one; the code itself is a usable secret and stays out of the
// log.
func TestLogStartupNamesTheSetupCodeCommandAndNeverTheCode(t *testing.T) {
	code, err := security.SetupCode([]byte(strongTestKey))
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}
	for _, mode := range []services.RegistrationMode{services.RegistrationModeFirstOwner, services.RegistrationModeOpen, services.RegistrationModeClosed} {
		originalWriter := log.Writer()
		var output bytes.Buffer
		log.SetOutput(&output)
		logStartup(runtimeConfig{Location: time.UTC, Port: "8080", RegistrationMode: mode, WebhookBlockPrivate: true, SecretKey: strongTestKey})
		log.SetOutput(originalWriter)

		if got := strings.Contains(output.String(), "ovumcy setup-code"); got != (mode == services.RegistrationModeFirstOwner) {
			t.Errorf("mode %q: the start names the command=%t", mode, got)
		}
		if strings.Contains(output.String(), code) || strings.Contains(output.String(), strings.ReplaceAll(code, "-", "")) {
			t.Errorf("mode %q: the start logged the setup code", mode)
		}
	}
}
