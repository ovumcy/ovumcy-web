package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestEgressLedgerRendersTheLastFailureMergedOnAnOpenInstance renders a stored
// failure (WEB-612) on both sides of WEBHOOK_BLOCK_PRIVATE_ADDRESSES: the time
// and the stored reason where private addresses are allowed, the time and only
// the generic reason where they are blocked, so the page cannot tell an owner
// whether an internal name exists.
func TestEgressLedgerRendersTheLastFailureMergedOnAnOpenInstance(t *testing.T) {
	failedAt := time.Date(2026, 8, 14, 9, 30, 0, 0, time.UTC)
	cases := []struct {
		name    string
		block   bool
		stored  string
		wantKey string
	}{
		{"private addresses allowed", false, "unreachable", "settings.egress.webhook.failure_reason.not_delivered"},
		{"private addresses blocked", true, "address_refused", "settings.egress.webhook.failure_reason.not_delivered"},
		{"a stored value outside the vocabulary", false, "status_503", "settings.egress.webhook.failure_reason.not_delivered"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			owner := newSettingsSecurityTestContextWithOptions(t, "egress-failure-"+emailSafeRowName(testCase.name)+"@example.com", onboardingTestAppOptions{
				enableCSRF:                   true,
				outboundDeliveryEnabled:      true,
				webhookBlockPrivateAddresses: testCase.block,
			})
			seedEgressRow(t, owner.database, owner.user.ID, egressRenderRow{
				webhookURLPlaintext: "https://ntfy.example.test/topic",
				webhookEnabled:      true,
				notifyPeriod:        true,
			})
			if err := owner.database.Model(&models.User{}).Where("id = ?", owner.user.ID).Updates(map[string]any{
				"webhook_last_failed_at":      failedAt,
				"webhook_last_failure_reason": testCase.stored,
			}).Error; err != nil {
				t.Fatalf("seed the failure: %v", err)
			}

			body := fetchPageBody(t, owner.app, "/settings", owner.authCookie)
			assertAttributePresent(t, body, "data-egress-webhook-failed-at")
			assertAttributeValue(t, body, "data-egress-failure-reason-key", testCase.wantKey)
			if !strings.Contains(body, failedAt.Format("2006-01-02")) {
				t.Fatal("the failure time did not reach the page")
			}
			if testCase.wantKey != "settings.egress.webhook.failure_reason."+testCase.stored && strings.Contains(body, "failure_reason."+testCase.stored) {
				t.Fatalf("the stored reason %q reached the page unmerged", testCase.stored)
			}
		})
	}
}
