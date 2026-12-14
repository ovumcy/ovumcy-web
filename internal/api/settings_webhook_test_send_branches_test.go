package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

type branchTestSource struct{ err error }

func (source branchTestSource) LoadSettingsByID(context.Context, uint) (models.User, error) {
	return models.User{WebhookURL: "sealed"}, source.err
}

type branchTestDecryptor struct{}

func (branchTestDecryptor) DecryptWebhookURL(uint, string) (string, error) {
	return "https://ntfy.example.test/branch", nil
}

type branchTestCopy struct{}

func (branchTestCopy) Disclaimer(string) string      { return "not medical advice" }
func (branchTestCopy) Message(string, string) string { return "copy" }

// newWebhookTestBranchApp mounts the handler alone, with the test service
// wired to stubs, so the branches a full app cannot reach are driven directly.
func newWebhookTestBranchApp(t *testing.T, injectUser bool, sourceErr error, deliverErr error) *fiber.App {
	t.Helper()
	handler, _ := newDataAccessTestHandler(t)
	handler.webhookTestSvc = services.NewWebhookTestService(branchTestSource{err: sourceErr}, branchTestDecryptor{},
		&capturingTestDeliverer{err: deliverErr}, branchTestCopy{}, true, true)
	app := fiber.New()
	if injectUser {
		app.Use(func(c fiber.Ctx) error {
			c.Locals(contextUserKey, &models.User{ID: 1, Role: models.RoleOwner, CycleLength: 28, PeriodLength: 5})
			return c.Next()
		})
	}
	app.Post("/api/v1/users/current/webhook/test", handler.SendWebhookTestMessage)
	return app
}

func webhookTestBranchRequest(headers map[string]string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/webhook/test", strings.NewReader(""))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	return request
}

func TestWebhookTestHandlerRefusesWithoutAUser(t *testing.T) {
	app := newWebhookTestBranchApp(t, false, nil, nil)
	response := mustAppResponse(t, app, webhookTestBranchRequest(map[string]string{"Accept": "application/json"}))
	assertStatusCode(t, response, http.StatusUnauthorized)
}

func TestWebhookTestHandlerMapsALoadFailureToTheInternalTail(t *testing.T) {
	app := newWebhookTestBranchApp(t, true, errors.New("database is closed"), nil)
	response := mustAppResponse(t, app, webhookTestBranchRequest(map[string]string{"Accept": "application/json"}))
	assertStatusCode(t, response, http.StatusInternalServerError)
	if body := mustReadBodyString(t, response.Body); !strings.Contains(body, "failed to send webhook test") {
		t.Fatalf("body=%q, want the internal tail", body)
	}
}

// closingTestDeliverer closes the database while the send is on the wire, so
// the card rebuilt after it cannot be read.
type closingTestDeliverer struct{ close func() }

func (deliverer *closingTestDeliverer) Deliver(context.Context, string, services.WebhookPayload) error {
	deliverer.close()
	return nil
}

func TestWebhookTestHandlerAnswersALedgerFailureAfterTheSend(t *testing.T) {
	deliverer := &closingTestDeliverer{}
	owner := newSettingsSecurityTestContextWithOptions(t, "webhook-test-ledger-failure@example.com", onboardingTestAppOptions{
		enableCSRF:              true,
		outboundDeliveryEnabled: true,
		webhookTestDeliverer:    deliverer,
	})
	seedEgressRow(t, owner.database, owner.user.ID, egressRenderRow{
		webhookURLPlaintext: webhookTestStoredEndpoint,
		webhookEnabled:      true,
		notifyPeriod:        true,
	})
	deliverer.close = func() {
		sqlDB, err := owner.database.DB()
		if err != nil {
			t.Errorf("acquire sql db: %v", err)
			return
		}
		_ = sqlDB.Close()
	}
	response := settingsFormRequestWithCSRF(t, owner, http.MethodPost, "/api/v1/users/current/webhook/test", nil, map[string]string{"HX-Request": "true"})
	if response.StatusCode < http.StatusInternalServerError {
		t.Fatalf("status=%d, want a 5xx when the card cannot be rebuilt", response.StatusCode)
	}
}

func TestWebhookTestHandlerWithoutJavaScriptFlashesTheOutcome(t *testing.T) {
	cases := []struct {
		name       string
		deliverErr error
	}{
		{name: "delivered"},
		{name: "not delivered", deliverErr: failingTestDeliveryError{}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			app := newWebhookTestBranchApp(t, true, nil, testCase.deliverErr)
			response := mustAppResponse(t, app, webhookTestBranchRequest(map[string]string{"Accept": "text/html"}))
			if response.StatusCode != http.StatusSeeOther && response.StatusCode != http.StatusFound {
				t.Fatalf("status=%d, want a redirect to /settings", response.StatusCode)
			}
			if location := response.Header.Get("Location"); location != "/settings" {
				t.Fatalf("location=%q, want /settings", location)
			}
			if !strings.Contains(response.Header.Get("Set-Cookie"), "flash") {
				t.Fatalf("no flash cookie set: %q", response.Header.Get("Set-Cookie"))
			}
		})
	}
}
