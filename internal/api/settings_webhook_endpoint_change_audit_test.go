package api

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var webhookEndpointChangePattern = regexp.MustCompile(`action="settings.webhook_update".*endpoint_change="([a-z]+)"`)

// The webhook save audits what it did to the stored endpoint — first endpoint,
// replacement, removal, or toggles only — so a review can tell an endpoint
// being pointed somewhere new from an unrelated preference change. The URL
// itself never reaches the line.
func TestWebhookSaveAuditsWhatItDidToTheStoredEndpoint(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	ctx := newSettingsSecurityTestContextWithOptions(t, "webhook-audit@example.com", onboardingTestAppOptions{enableCSRF: true, auditLogEnabled: true})
	var out bytes.Buffer
	log.SetOutput(&out)

	save := func(form url.Values) {
		t.Helper()
		response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/webhook", form, nil)
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusSeeOther {
			t.Fatalf("webhook save answered %d, want 303", response.StatusCode)
		}
	}
	steps := []struct {
		name string
		form url.Values
		want string
	}{
		{"first endpoint", url.Values{"webhook_enabled": {"true"}, "webhook_url": {"https://ntfy.example/first-topic?token=tk_first"}}, "set"},
		{"toggles only", url.Values{"webhook_enabled": {"true"}, "webhook_notify_period": {"true"}}, "unchanged"},
		{"new endpoint over the stored one", url.Values{"webhook_enabled": {"true"}, "webhook_url": {"https://ntfy.example/second-topic?token=tk_second"}}, "replace"},
		{"withdrawal", url.Values{"webhook_remove_url": {"true"}}, "remove"},
		{"endpoint again after the withdrawal", url.Values{"webhook_enabled": {"true"}, "webhook_url": {"https://ntfy.example/third-topic"}}, "set"},
	}
	for _, step := range steps {
		out.Reset()
		save(step.form)
		match := webhookEndpointChangePattern.FindStringSubmatch(out.String())
		if match == nil || match[1] != step.want {
			t.Fatalf("%s: endpoint_change = %v, want %q (line: %q)", step.name, match, step.want, out.String())
		}
		for _, leaked := range []string{"ntfy.example", "tk_first", "tk_second", "topic"} {
			if strings.Contains(out.String(), leaked) {
				t.Fatalf("%s: the audit line carries %q: %q", step.name, leaked, out.String())
			}
		}
	}
}
