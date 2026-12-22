package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

// totpGateRequest sends one request with the given session and returns the
// status, the Location header and the body.
func totpGateRequest(t *testing.T, app *fiber.App, method, path, cookie string, form url.Values) (*http.Response, string) {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	request.Header.Set("Cookie", cookie)
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response := mustAppResponse(t, app, request)
	return response, mustReadBodyString(t, response.Body)
}

func newOnboardingTestAppWithHandler(t *testing.T) (*fiber.App, *gorm.DB, *Handler) {
	t.Helper()
	var built *Handler
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{onHandler: func(handler *Handler) { built = handler }})
	return app, database, built
}

func totpSecretFromSetupPage(t *testing.T, body string) string {
	t.Helper()
	match := regexp.MustCompile(`data-totp-manual-secret[^>]*>([A-Z2-7 ]+)<`).FindStringSubmatch(body)
	if match == nil {
		t.Fatal("setup page shows no manual secret")
	}
	return strings.ReplaceAll(match[1], " ", "")
}

// The sweep takes its routes from the router, so a route added later behind
// AuthRequired is covered without naming it here.
func TestASVS_V6_3_3_EveryProtectedRouteRefusesAnAccountWithoutTwoFactor(t *testing.T) {
	app, database, handler := newOnboardingTestAppWithHandler(t)
	user := createOnboardingTestUser(t, database, "totp-gate-sweep@example.com", "StrongPass1!", true)
	cookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")
	handler.SetRequireTOTP(true)

	// The setup path, spelled out: anything else answering past the gate is a
	// widened exemption.
	exempt := map[string]bool{
		"GET /settings/2fa":                           true,
		"PUT /api/v1/users/current/2fa":               true,
		"POST /api/v1/users/current/password/step-up": true,
		"POST /logout":                                true,
		"DELETE /api/v1/sessions/current":             true,
	}

	// A protected route is one that answers a guest asking for JSON with the
	// sign-in refusal.
	swept := 0
	for _, route := range app.GetRoutes(true) {
		path := strings.NewReplacer(":date", "2026-01-02", ":id", "1", ":token.ics", "x.ics").Replace(route.Path)
		method := route.Method
		if method == http.MethodHead || method == http.MethodOptions || exempt[method+" "+route.Path] {
			continue
		}
		guest := httptest.NewRequest(method, path, nil)
		guest.Header.Set("Accept", "application/json")
		anonymous := mustAppResponse(t, app, guest)
		if refusal := mustReadBodyString(t, anonymous.Body); anonymous.StatusCode != http.StatusUnauthorized || !strings.Contains(refusal, `"error":"unauthorized"`) {
			continue
		}
		swept++
		response, body := totpGateRequest(t, app, method, path, cookie, nil)
		if strings.HasPrefix(path, "/api/") {
			// HEAD-less API answer: the refusal and nothing else.
			if response.StatusCode != http.StatusForbidden || !strings.Contains(body, "two-factor setup required") {
				t.Errorf("%s %s: got %d %q, want 403 two-factor setup required", method, path, response.StatusCode, body)
			}
			continue
		}
		if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/settings/2fa" {
			t.Errorf("%s %s: got %d Location %q, want 303 /settings/2fa", method, path, response.StatusCode, response.Header.Get("Location"))
		}
	}
	if swept < 40 {
		t.Fatalf("swept only %d protected routes; the sweep has gone blind", swept)
	}
}

func TestASVS_V6_3_3_AnOpenSessionIsGatedAndFinishesSetup(t *testing.T) {
	for _, onboarded := range []bool{true, false} {
		app, database, handler := newOnboardingTestAppWithHandler(t)
		user := createOnboardingTestUser(t, database, "totp-gate-journey@example.com", "StrongPass1!", onboarded)
		cookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")

		if response, _ := totpGateRequest(t, app, http.MethodGet, "/api/v1/users/current", cookie, nil); response.StatusCode == http.StatusForbidden && onboarded {
			t.Fatalf("requirement off: got %d, want the account untouched", response.StatusCode)
		}
		handler.SetRequireTOTP(true)
		if response, body := totpGateRequest(t, app, http.MethodGet, "/api/v1/users/current", cookie, nil); !strings.Contains(body, "two-factor setup required") {
			t.Fatalf("onboarded=%t: the open session was not gated: %d %q", onboarded, response.StatusCode, body)
		}

		page, body := totpGateRequest(t, app, http.MethodGet, "/settings/2fa", cookie, nil)
		if page.StatusCode != http.StatusOK || !strings.Contains(body, "data-settings-2fa-required") || !strings.Contains(body, `action="/logout"`) {
			t.Fatalf("onboarded=%t: setup page: %d, want 200 with the notice and a sign-out", onboarded, page.StatusCode)
		}
		setupCookie := responseCookieValue(page.Cookies(), totpSetupCookieName)
		if setupCookie == "" {
			t.Fatal("setup page minted no setup cookie")
		}
		secret := totpSecretFromSetupPage(t, body)
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("GenerateCode: %v", err)
		}
		// The no-JS form: a POST carrying _method.
		enrolled, enrollBody := totpGateRequest(t, app, http.MethodPost, "/api/v1/users/current/2fa",
			cookie+"; "+totpSetupCookieName+"="+setupCookie,
			url.Values{"_method": {"PUT"}, "code": {code}, "password": {"StrongPass1!"}})
		want := "/settings"
		if !onboarded {
			want = "/onboarding"
		}
		if enrolled.StatusCode != http.StatusSeeOther || enrolled.Header.Get("Location") != want {
			t.Fatalf("onboarded=%t: enable: %d Location %q %q, want 303 %s", onboarded, enrolled.StatusCode, enrolled.Header.Get("Location"), enrollBody, want)
		}
		renewed := authCookieName + "=" + responseCookieValue(enrolled.Cookies(), authCookieName)
		if after, afterBody := totpGateRequest(t, app, http.MethodGet, want, renewed, nil); after.StatusCode != http.StatusOK {
			t.Fatalf("onboarded=%t: %s after setup: %d %q", onboarded, want, after.StatusCode, afterBody)
		}
		var stored models.User
		if err := database.First(&stored, user.ID).Error; err != nil || !stored.TOTPEnabled {
			t.Fatalf("totp not enabled after setup (err %v)", err)
		}
	}
}

func TestASVS_V6_3_3_AnSSOOnlyAccountSetsItsPasswordOnTheSetupPage(t *testing.T) {
	app, database, handler := newOnboardingTestAppWithHandler(t)
	user := createOnboardingTestUser(t, database, "totp-gate-sso@example.com", "StrongPass1!", true)
	cookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1!")
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("local_auth_enabled", false).Error; err != nil {
		t.Fatalf("make the account SSO-only: %v", err)
	}

	_, off := totpGateRequest(t, app, http.MethodGet, "/settings/2fa", cookie, nil)
	if strings.Contains(off, "data-settings-local-password-form") || strings.Contains(off, "data-settings-2fa-required") {
		t.Fatal("requirement off: the setup page must stay as before")
	}
	handler.SetRequireTOTP(true)
	_, body := totpGateRequest(t, app, http.MethodGet, "/settings/2fa", cookie, nil)
	for _, want := range []string{"data-settings-local-password-form", `action="/api/v1/users/current/password/step-up"`, `action="/logout"`} {
		if !strings.Contains(body, want) {
			t.Errorf("gated SSO-only setup page lacks %s", want)
		}
	}
	if strings.Contains(body, `href="/settings#`) {
		t.Error("gated setup page links to the closed settings page")
	}
}
