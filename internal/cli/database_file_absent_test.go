package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Every command meant for an existing instance refuses a SQLite path with no
// file behind it and creates nothing there.
func TestOperatorCommandsRefuseASQLitePathWithNoFile(t *testing.T) {
	t.Parallel()

	const fencePath = "/fence/ovumcy.fence"
	commands := map[string]func(config db.Config, output *bytes.Buffer) error{
		"users list": func(config db.Config, output *bytes.Buffer) error {
			return runUsersCommand(config, []string{"list"}, "", strings.NewReader(""), output)
		},
		"users set-email": func(config db.Config, output *bytes.Buffer) error {
			return runUsersCommand(config, []string{"set-email", "--id", "1", "second@example.com"}, "", strings.NewReader(""), output)
		},
		"users delete": func(config db.Config, output *bytes.Buffer) error {
			return runUsersCommand(config, []string{"delete", "owner@example.com", "--yes"}, fencePath, strings.NewReader(""), output)
		},
		"reset-password": func(config db.Config, output *bytes.Buffer) error {
			return runResetPasswordCommand(config, []string{"owner@example.com"}, fencePath, func() ([]byte, error) { return []byte("StrongPass2"), nil }, output)
		},
		"link-oidc-identity": func(config db.Config, output *bytes.Buffer) error {
			return runLinkOIDCIdentityCommand(config, validLinkOIDCIdentityConfig(), fencePath, []string{"owner@example.com", "--issuer", "https://idp.example.com", "--subject", "absent-file"}, output)
		},
		"webhook show": func(config db.Config, output *bytes.Buffer) error {
			return runWebhookCommand(config, testWebhookSecretKey, permissiveWebhookPolicy(), []string{"show", "owner@example.com"}, strings.NewReader(""), output)
		},
		"notify": func(config db.Config, output *bytes.Buffer) error {
			return runNotifyOperatorCommand(config, fencePath, testNotifySecretKey, "en", time.UTC, false, permissiveWebhookPolicy(), false, nil, output)
		},
		"reencrypt-fields": func(config db.Config, output *bytes.Buffer) error {
			return runReencryptFieldsCommand(config, "", rotatedCLIValue, "", nil, output)
		},
		"setup-code": func(config db.Config, output *bytes.Buffer) error {
			return runSetupCodeCommand(config, "", services.RegistrationModeFirstOwner, setupCodeTestKey, nil, output)
		},
		"repair": func(config db.Config, output *bytes.Buffer) error {
			return runRepairCommand(config, []string{"symptom-names"}, output)
		},
	}
	for name, run := range commands {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			directory := filepath.Join(t.TempDir(), "typo")
			config := db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(directory, "ovumcy.db")}

			var output bytes.Buffer
			if err := run(config, &output); !errors.Is(err, db.ErrSQLiteFileAbsent) {
				t.Fatalf("the command answered %v, want the absent-file refusal", err)
			}
			if _, err := os.Stat(directory); err == nil {
				t.Fatal("the refused command created something at the mistyped path")
			}
		})
	}
}

// `users create` alone may run before the server's first start.
func TestUsersCreateMayOpenADatabaseThatDoesNotExistYet(t *testing.T) {
	t.Parallel()

	config := db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "new.db")}
	var output bytes.Buffer
	// An unusable fence stops the command later, once the database is open.
	err := runUsersCommand(config, []string{"create", "first@example.com"}, "", strings.NewReader("StrongPass1\n"), &output)
	if errors.Is(err, db.ErrSQLiteFileAbsent) {
		t.Fatalf("users create was refused over the absent file: %v", err)
	}
	if _, err := os.Stat(config.SQLitePath); err != nil {
		t.Fatalf("users create did not open the new database: %v", err)
	}
}

// A stored name reaches the operator's terminal with nothing in it that the
// terminal would act on.
func TestRepairPlanEscapesControlCharactersInANameItPrints(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	writeSymptomDuplicatePlan(&output, []models.SymptomMerge{{
		UserID:   1,
		Survivor: models.SymptomType{ID: 10, Name: "Cramps\x1b[2J\tactive\r\n9"},
		Absorbed: []models.SymptomType{{ID: 11, Name: "Crampes d\u2019\u00e9t\u00e9"}},
	}})
	if strings.ContainsAny(output.String(), "\x1b\r") {
		t.Fatalf("the plan prints a raw control character: %q", output.String())
	}
	for _, want := range []string{`Cramps\x1b[2J\x09active\x0d\x0a9`, "Crampes d\u2019\u00e9t\u00e9"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("the plan lacks %q: %q", want, output.String())
		}
	}
}
