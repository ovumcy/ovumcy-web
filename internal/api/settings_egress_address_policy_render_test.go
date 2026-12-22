package api

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestSettingsShowWhyAWebhookIsNotDelivered is WEB-610 (#1491) on the rendered
// page: an endpoint the address guard refuses, and the guard itself, are named
// on the owner's settings instead of a bare "No accepted delivery is recorded".
func TestSettingsShowWhyAWebhookIsNotDelivered(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		endpoint   string
		block      bool
		wantKey    string
		wantPolicy bool
	}{
		{"lan literal refused", "http://192.168.1.20:8080/message", true, "settings.egress.state.webhook.refused_address", false},
		{"loopback name refused", "http://localhost:8080/hook", true, "settings.egress.state.webhook.refused_address", false},
		{"lan hostname noted", "http://gotify.lan/message", true, "settings.egress.state.webhook.armed", true},
		{"lan literal allowed", "http://192.168.1.20:8080/message", false, "settings.egress.state.webhook.armed", false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "egress.db")})
			if err != nil {
				t.Fatalf("open sqlite: %v", err)
			}
			sqlDB, err := database.DB()
			if err != nil {
				t.Fatalf("open sql db: %v", err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			manager, err := i18n.NewManager("en")
			if err != nil {
				t.Fatalf("init i18n: %v", err)
			}
			handler, err := NewHandler(testAppSecretKey, time.UTC, manager, false, newTestHandlerDependencies(database, manager, onboardingTestAppOptions{
				outboundDeliveryEnabled:      true,
				webhookBlockPrivateAddresses: testCase.block,
				// The address policy is the subject here, not the scheme and port one.
				webhookURLPolicy: services.WebhookURLPolicy{AllowHTTP: true, AnyPort: true},
			}))
			if err != nil {
				t.Fatalf("init handler: %v", err)
			}

			owner := createEgressLedgerUser(t, database, "web610-"+emailSafeRowName(testCase.name)+"@example.com", models.RoleOwner)
			seedEgressRow(t, database, owner.ID, egressRenderRow{
				webhookURLPlaintext: testCase.endpoint,
				webhookEnabled:      true,
				notifyPeriod:        true,
			})

			body := renderSettingsBodyForEgressTest(t, handler, owner)
			assertAttributeValue(t, body, "data-egress-state-key", testCase.wantKey)
			if got := strings.Contains(body, "data-egress-webhook-policy"); got != testCase.wantPolicy {
				t.Fatalf("policy note rendered=%t, want %t", got, testCase.wantPolicy)
			}
			if testCase.wantPolicy && !strings.Contains(body, "WEBHOOK_BLOCK_PRIVATE_ADDRESSES") {
				t.Fatal("the policy note must name the setting that controls it")
			}
		})
	}
}
