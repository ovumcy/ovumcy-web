package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestProfileUpdateHTMXAnswersTheStatusFragmentOnly pins the htmx answer to a
// display-name save now that the header names no account: the status fragment
// alone, with no out-of-band swap (its target no longer exists, and htmx reports
// a missing OOB target as an error), no echo of the name or the email, and no
// legacy identity header. The name itself is stored unmangled, Cyrillic included,
// and a blank submission clears it.
func TestProfileUpdateHTMXAnswersTheStatusFragmentOnly(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "profile-htmx-owner@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	for _, step := range []struct {
		submitted string
		stored    string
	}{
		{submitted: "Катя", stored: "Катя"},
		{submitted: "   ", stored: ""},
	} {
		form := url.Values{"display_name": {step.submitted}}
		request := httptest.NewRequest(http.MethodPatch, "/api/v1/users/current/profile", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Cookie", authCookie)
		bindDayWriteForTest(t, request, user.ID)
		request.Header.Set("HX-Request", "true")
		request.Header.Set("Accept-Language", "en")

		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("profile update request failed: %v", err)
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close()
			t.Fatalf("expected status 200 for htmx profile update %q, got %d", step.submitted, response.StatusCode)
		}
		if identity := strings.TrimSpace(response.Header.Get("X-Ovumcy-Profile-Identity")); identity != "" {
			t.Fatalf("did not expect legacy identity header, got %q", identity)
		}
		rendered := mustReadBodyString(t, response.Body)
		_ = response.Body.Close()

		if strings.Contains(rendered, "hx-swap-oob") {
			t.Fatalf("did not expect an out-of-band swap in the profile answer, got %q", rendered)
		}
		if strings.TrimSpace(step.stored) != "" && strings.Contains(rendered, step.stored) {
			t.Fatalf("did not expect the display name echoed in the profile answer, got %q", rendered)
		}
		if strings.Contains(rendered, "profile-htmx-owner") {
			t.Fatalf("did not expect the email in the profile answer, got %q", rendered)
		}
		if !strings.Contains(rendered, "status-ok") {
			t.Fatalf("expected the settings status fragment, got %q", rendered)
		}

		var stored models.User
		if err := database.First(&stored, user.ID).Error; err != nil {
			t.Fatalf("load user: %v", err)
		}
		if stored.DisplayName != step.stored {
			t.Fatalf("expected stored display name %q after submitting %q, got %q", step.stored, step.submitted, stored.DisplayName)
		}
	}
}
