package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestPasswordResetRedeemBrowserSurfaceRedirectsToRecoveryCode pins the claim
// docs/openapi.yaml makes for POST /api/v1/password-resets/redeem's `303`
// response: the browser surface lands on `/recovery-code`, not `/login`. The
// handler answers through the same respondRecoveryCodeNextStep/redirectToPath
// path the JSON body's `next_path` names — see
// TestResetPasswordJSONSuccessDoesNotExposeRecoveryCode for that half — so a
// spec that kept naming `/login` here would mislead every non-JSON client
// into polling the wrong page for the one-time code.
func TestPasswordResetRedeemBrowserSurfaceRedirectsToRecoveryCode(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "redeem-browser-redirect@example.com", "StrongPass1", true)
	recoveryCode := mustSetRecoveryCodeForUser(t, database, user.ID)
	resetCookie := requestResetCookieByRecoveryCode(t, app, resetPasswordCookieName, user.Email, recoveryCode, "StrongPass1")

	form := url.Values{
		"password":         {"EvenStronger2"},
		"confirm_password": {"EvenStronger2"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets/redeem", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Deliberately no Accept: application/json — this is the browser surface
	// the spec's 303 response describes.
	request.Header.Set("Cookie", resetPasswordCookieName+"="+resetCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusSeeOther)
	if location := response.Header.Get("Location"); location != "/recovery-code" {
		t.Fatalf("Location = %q, want /recovery-code (docs/openapi.yaml's own claim for this response)", location)
	}
	if cookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName); cookie == "" {
		t.Fatal("expected a sealed recovery-code reveal cookie alongside the redirect")
	}
}

// TestPasswordResetRedeemHTMXSurfaceAnswersHXRedirectNotJSON pins the third
// success shape docs/openapi.yaml has to account for. respondRecoveryCodeNextStep
// ends in redirectToPath, which answers an htmx request with 200 + HX-Redirect
// and Fiber's plain-text status body — not the 303 a plain browser gets, and
// not the NextStepResponse the 200 declares. The spec says so on both
// recovery-code operations; without this guard the sentence is unheld prose,
// and a client generated from the declared 200 (required: ok, next_step,
// next_path) would be entitled to reject a legitimate htmx response.
func TestPasswordResetRedeemHTMXSurfaceAnswersHXRedirectNotJSON(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "redeem-htmx-surface@example.com", "StrongPass1", true)
	recoveryCode := mustSetRecoveryCodeForUser(t, database, user.ID)
	resetCookie := requestResetCookieByRecoveryCode(t, app, resetPasswordCookieName, user.Email, recoveryCode, "StrongPass1")

	form := url.Values{
		"password":         {"EvenStronger2"},
		"confirm_password": {"EvenStronger2"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets/redeem", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Cookie", resetPasswordCookieName+"="+resetCookie)

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	if redirect := response.Header.Get("HX-Redirect"); redirect != "/recovery-code" {
		t.Fatalf("HX-Redirect = %q, want /recovery-code", redirect)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if got := string(body); got != "OK" {
		t.Fatalf("htmx body = %q, want the plain-text %q docs/openapi.yaml claims for this surface (never the JSON NextStepResponse)", got, "OK")
	}
	if cookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName); cookie == "" {
		t.Fatal("expected a sealed recovery-code reveal cookie alongside the HX-Redirect")
	}
}

// forcedOIDCResetCookieFromUnverifiableTOTPCallback is
// forcedOIDCResetCookieFromCallback's sibling for the OTHER reason a forced
// reset reaches CompleteOIDCLogin: RequiresPasswordReset=true with
// MustChangePassword=false is exactly what an enrolled-but-unverifiable TOTP
// secret produces (oidc_login_service.go), so the stub is set directly
// rather than derived from the persisted user's MustChangePassword flag. The
// caller now passes in a user carrying the matching TOTPEnabled=true so the
// result mirrors what CompleteOIDCLogin would actually assemble for that
// account, not just the bool the handler reads off it.
func forcedOIDCResetCookieFromUnverifiableTOTPCallback(t *testing.T, app *fiber.App, stub *stubOIDCWorkflowService, user models.User) string {
	t.Helper()

	startResponse := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
	stateCookie := responseCookie(startResponse.Cookies(), secureWireName(t, oidcStateCookieName))
	if stateCookie == nil {
		t.Fatal("expected OIDC state cookie from start flow")
	}

	stub.result = services.OIDCLoginResult{
		User:                  user,
		RequiresPasswordReset: true,
		RequiresTOTP:          false,
	}

	callbackRequest := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(url.Values{
		"state": {stub.lastStartState},
		"code":  {"provider-code"},
	}.Encode()))
	callbackRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	callbackRequest.Header.Set("Cookie", withOIDCBinder(t, startResponse, stateCookie.String()))

	callbackResponse := mustAppResponse(t, app, callbackRequest)
	assertStatusCode(t, callbackResponse, http.StatusSeeOther)
	if location := callbackResponse.Header.Get("Location"); location != "/reset-password" {
		t.Fatalf("expected the OIDC callback to route the forced-reset user to /reset-password, got %q", location)
	}

	cookieValue := responseCookieValue(callbackResponse.Cookies(), secureWireName(t, resetPasswordCookieName))
	if cookieValue == "" {
		t.Fatal("expected the OIDC callback to seal a reset-password cookie for a forced-reset user")
	}
	return cookieValue
}
