package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var settingsSessionSignOutAction = regexp.MustCompile(`/api/v1/users/current/sessions/([0-9a-f]{64})`)

func settingsPageSessionHashes(t *testing.T, ctx settingsSecurityTestContext, cookieHeader string) (string, []string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", cookieHeader)
	response, err := ctx.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("settings page: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	var hashes []string
	for _, match := range settingsSessionSignOutAction.FindAllStringSubmatch(string(body), -1) {
		hashes = append(hashes, match[1])
	}
	return string(body), hashes
}

// ASVS V7.5.2, V7.2.4, V7.1.2 (WEB-647): the settings page lists the account's
// signed-in devices, a password-confirmed sign-out ends exactly that device, a
// wrong password ends nothing, and another owner's id is a 404.
func TestSettingsSignedInDevicesListAndSignOutOneDevice(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-one@example.com")
	otherDevice := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	assertAuthCookieOpensDashboard(t, ctx, otherDevice, "other device before sign-out")

	body, hashes := settingsPageSessionHashes(t, ctx, ctx.authCookie)
	if len(hashes) != 1 {
		t.Fatalf("settings page offers %d sign-out forms, want exactly one (the other device; this device has none)", len(hashes))
	}
	if !regexp.MustCompile(`data-settings-session-current`).MatchString(body) {
		t.Fatal("the page does not mark this device")
	}

	wrong := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+hashes[0], url.Values{"password": {"not-the-password"}}, map[string]string{"Accept": "application/json"})
	_ = wrong.Body.Close()
	if wrong.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sign-out with a wrong password = %d, want 401", wrong.StatusCode)
	}
	assertAuthCookieOpensDashboard(t, ctx, otherDevice, "other device after a refused sign-out")

	foreign := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/0000000000000000000000000000000000000000000000000000000000000000", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = foreign.Body.Close()
	if foreign.StatusCode != http.StatusNotFound {
		t.Fatalf("sign-out of an unknown id = %d, want 404", foreign.StatusCode)
	}

	ok := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+hashes[0], url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = ok.Body.Close()
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("sign-out with the password = %d, want 200", ok.StatusCode)
	}
	assertAuthCookieIsRevoked(t, ctx, otherDevice, "other device after sign-out")
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "this device after signing the other out")

	again := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+hashes[0], url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = again.Body.Close()
	if again.StatusCode != http.StatusNotFound {
		t.Fatalf("second sign-out of the same device = %d, want 404", again.StatusCode)
	}
}

// ASVS V7.5.2: sign out all other devices keeps this one.
func TestSettingsSignOutAllOtherDevicesKeepsThisOne(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-others@example.com")
	second := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	third := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")

	wrong := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions", url.Values{"password": {"nope"}}, map[string]string{"Accept": "application/json"})
	_ = wrong.Body.Close()
	if wrong.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sign-out-others with a wrong password = %d, want 401", wrong.StatusCode)
	}
	assertAuthCookieOpensDashboard(t, ctx, second, "second device after a refused sign-out-others")

	ok := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = ok.Body.Close()
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("sign-out-others = %d, want 200", ok.StatusCode)
	}
	assertAuthCookieIsRevoked(t, ctx, second, "second device")
	assertAuthCookieIsRevoked(t, ctx, third, "third device")
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "this device")
}

// ASVS V7.5.2: a hash that belongs to another owner revokes nothing of theirs.
func TestSettingsSignOutRefusesAnotherOwnersSessionHash(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-mine@example.com")
	victim := createOnboardingTestUser(t, ctx.database, "sessions-victim@example.com", "StrongPass1", true)
	victimCookie := loginAndExtractAuthCookieWithCSRF(t, ctx.app, victim.Email, "StrongPass1")
	assertAuthCookieOpensDashboard(t, ctx, victimCookie, "victim before")

	var rows []models.AuthSession
	if err := ctx.database.Where("user_id = ?", victim.ID).Find(&rows).Error; err != nil || len(rows) == 0 {
		t.Fatalf("victim has no registry row (err %v): sign-in must register the session", err)
	}
	response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+rows[0].SIDHash, url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("sign-out of another owner's session = %d, want 404", response.StatusCode)
	}
	assertAuthCookieOpensDashboard(t, ctx, victimCookie, "victim after")
}
