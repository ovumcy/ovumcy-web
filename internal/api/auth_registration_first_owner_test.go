package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestRegisterFirstOwnerModeAcceptsOnlyTheFirstAccount pins WEB-616 over HTTP:
// under the unset mode the first sign-up lands and the next is refused with
// the closed-registration reply.
func TestRegisterFirstOwnerModeAcceptsOnlyTheFirstAccount(t *testing.T) {
	app, database := newOnboardingTestAppWithRegistrationMode(t, services.RegistrationModeFirstOwner)

	register := func(email string) *http.Response {
		t.Helper()
		form := url.Values{
			"email":            {email},
			"password":         {"StrongPass1"},
			"confirm_password": {"StrongPass1"},
			"consent":          {"true"},
			"setup_code":       {testAppSetupCode(t)},
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(form.Encode()))
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("register request failed: %v", err)
		}
		t.Cleanup(func() { _ = response.Body.Close() })
		return response
	}

	page := func(path string) string {
		t.Helper()
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(body)
	}
	const signupCTA = "data-auth-signup-cta"
	if !strings.Contains(page("/login"), signupCTA) || strings.Contains(page("/register"), "data-registration-disabled") {
		t.Fatalf("an empty first-owner instance must offer sign-up")
	}

	if first := register("first-owner@example.com"); first.StatusCode >= http.StatusBadRequest {
		t.Fatalf("first sign-up on an empty instance: status %d", first.StatusCode)
	}
	if strings.Contains(page("/login"), signupCTA) || !strings.Contains(page("/register"), "data-registration-disabled") {
		t.Fatalf("once an account exists the pages must read closed")
	}

	second := register("stranger@example.com")
	if second.StatusCode != http.StatusForbidden {
		t.Fatalf("second sign-up: expected 403, got %d", second.StatusCode)
	}
	if got := readAPIError(t, second.Body); got != "registration disabled" {
		t.Fatalf("second sign-up: expected registration disabled, got %q", got)
	}

	var count int64
	if err := database.Model(&models.User{}).Count(&count).Error; err != nil {
		t.Fatalf("count users: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly the first account, got %d", count)
	}
}
