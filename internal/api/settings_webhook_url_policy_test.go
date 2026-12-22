package api

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The test app keeps the production default policy, so the form and the JSON
// API are both refused a new http or odd-port address and store nothing.
func TestASVS_V1_3_6_WebhookSaveByFormAndJSONRefusesADisallowedAddress(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "webhook-url-policy@example.com")

	for _, testCase := range []struct{ address, want string }{
		{"http://ntfy.example/topic", "webhook url scheme not allowed"},
		{"https://ntfy.example:8080/topic", "webhook url port not allowed"},
	} {
		form := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/webhook", url.Values{
			"webhook_enabled": {"true"},
			"webhook_url":     {testCase.address},
		}, map[string]string{"Accept": "application/json"})
		json := webhookJSONRequestWithCSRF(t, ctx, `{"webhook_enabled":true,"webhook_url":"`+testCase.address+`"}`, map[string]string{"Accept": "application/json"})

		for name, response := range map[string]*http.Response{"form": form, "json": json} {
			body, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), testCase.want) {
				t.Errorf("%s %s: status %d body %q, want 400 %q", name, testCase.address, response.StatusCode, body, testCase.want)
			}
		}

		// The browser answer: the address is a working one, so it is not sent back.
		fragment := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/webhook", url.Values{
			"webhook_enabled": {"true"},
			"webhook_url":     {testCase.address + "?auth=echo-canary"},
		}, map[string]string{"HX-Request": "true"})
		body, err := io.ReadAll(fragment.Body)
		_ = fragment.Body.Close()
		if err != nil {
			t.Fatalf("read fragment: %v", err)
		}
		if !strings.Contains(string(body), "settings-webhook-url") || strings.Contains(string(body), "echo-canary") {
			t.Errorf("%s: the fragment must render the form without the typed address", testCase.address)
		}

		reloaded := reloadUserForWebhook(t, ctx, ctx.user.ID)
		if reloaded.WebhookEnabled || reloaded.WebhookURL != "" {
			t.Fatalf("%s: a refused save persisted a webhook", testCase.address)
		}
	}
}
