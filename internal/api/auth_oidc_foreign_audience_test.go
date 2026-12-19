package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestOIDCCallbackForeignAudienceRefusalIsTheGenericOneAndAuditsItsCause pins
// the sign-in callback's answer to an ID token whose aud names another party:
// the reply is the generic SSO failure, identical to any other exchange
// failure, and only the operator's audit line names the cause.
func TestOIDCCallbackForeignAudienceRefusalIsTheGenericOneAndAuditsItsCause(t *testing.T) {
	type reply struct {
		status   int
		location string
		flash    FlashPayload
		auth     bool
		audit    string
	}
	callback := func(t *testing.T, authErr error) reply {
		t.Helper()
		stub := newStubOIDCWorkflowService(true)
		stub.authURL = "https://id.example.com/authorize"
		stub.authErr = authErr
		app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
			cookieSecure:    true,
			oidcService:     stub,
			auditLogEnabled: true,
		})
		startResponse := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
		stateCookie := responseCookie(startResponse.Cookies(), secureWireName(t, oidcStateCookieName))
		if stateCookie == nil {
			t.Fatal("expected OIDC state cookie from start flow")
		}
		request := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(url.Values{
			"state": {stub.lastStartState},
			"code":  {"provider-code"},
		}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Cookie", withOIDCBinder(t, startResponse, stateCookie.String()))

		response, logOutput := captureAuditedRequest(t, app, request)
		flash := responseCookie(response.Cookies(), secureWireName(t, exemptFlashCookieName))
		if flash == nil {
			t.Fatal("expected a flash cookie carrying the refusal")
		}
		authCookie := responseCookie(response.Cookies(), secureWireName(t, authCookieName))
		return reply{
			status:   response.StatusCode,
			location: response.Header.Get("Location"),
			flash:    decodeExemptFlashCookieForTest(t, flash.Value),
			auth:     authCookie != nil && strings.TrimSpace(authCookie.Value) != "",
			audit:    logOutput,
		}
	}

	foreign := callback(t, errors.Join(services.ErrOIDCAuthenticationFailed, security.ErrOIDCIDTokenForeignAudience))
	generic := callback(t, services.ErrOIDCAuthenticationFailed)

	if foreign.status != http.StatusSeeOther || foreign.location != "/login" || foreign.auth {
		t.Fatalf("expected a 303 to /login with no session, got %d %q auth=%v", foreign.status, foreign.location, foreign.auth)
	}
	if foreign.flash.AuthError != authOIDCAuthenticationFailedErrorSpec().Key {
		t.Fatalf("expected the generic SSO failure flash, got %q", foreign.flash.AuthError)
	}
	foreign.flash.ExpiresAt, generic.flash.ExpiresAt = time.Time{}, time.Time{}
	if foreign.status != generic.status || foreign.location != generic.location || foreign.flash != generic.flash {
		t.Fatalf("foreign-audience reply differs from the generic failure: %+v vs %+v", foreign, generic)
	}
	if !strings.Contains(foreign.audit, `action="auth.oidc_callback"`) || !strings.Contains(foreign.audit, `cause="foreign_audience"`) {
		t.Fatalf("expected the callback audit line to carry cause=foreign_audience, got %q", foreign.audit)
	}
	if strings.Contains(generic.audit, "foreign_audience") {
		t.Fatalf("a plain exchange failure must not be audited as foreign_audience: %q", generic.audit)
	}
	if strings.Contains(foreign.audit, "names an audience") {
		t.Fatalf("audit line carries the raw refusal text: %q", foreign.audit)
	}
}

// TestOIDCCallbackAuditsAnIssuerMismatchAndABadSignatureWithTheirOwnCause pins
// the operator-facing half of the other two verification refusals: the reply
// stays the generic SSO failure, and the audit line names the cause class (and
// only that class, never the refusal text) so an impersonated or misconfigured
// provider no longer reads as an outage.
func TestOIDCCallbackAuditsAnIssuerMismatchAndABadSignatureWithTheirOwnCause(t *testing.T) {
	cases := []struct {
		name     string
		sentinel error
		cause    string
		leak     string
	}{
		{name: "issuer mismatch", sentinel: security.ErrOIDCIDTokenIssuerMismatch, cause: "issuer_mismatch", leak: "does not match the configured issuer"},
		{name: "signature invalid", sentinel: security.ErrOIDCIDTokenSignatureInvalid, cause: "signature_invalid", leak: "did not verify"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newStubOIDCWorkflowService(true)
			stub.authURL = "https://id.example.com/authorize"
			stub.authErr = errors.Join(services.ErrOIDCAuthenticationFailed, tc.sentinel)
			app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
				cookieSecure:    true,
				oidcService:     stub,
				auditLogEnabled: true,
			})
			startResponse := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
			stateCookie := responseCookie(startResponse.Cookies(), secureWireName(t, oidcStateCookieName))
			if stateCookie == nil {
				t.Fatal("expected OIDC state cookie from start flow")
			}
			request := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(url.Values{
				"state": {stub.lastStartState},
				"code":  {"provider-code"},
			}.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.Header.Set("Cookie", withOIDCBinder(t, startResponse, stateCookie.String()))

			response, audit := captureAuditedRequest(t, app, request)
			if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/login" {
				t.Fatalf("expected a 303 to /login, got %d %q", response.StatusCode, response.Header.Get("Location"))
			}
			if !strings.Contains(audit, `action="auth.oidc_callback"`) || !strings.Contains(audit, `cause="`+tc.cause+`"`) {
				t.Fatalf("expected the audit line to carry cause=%s, got %q", tc.cause, audit)
			}
			if strings.Contains(audit, tc.leak) {
				t.Fatalf("audit line carries the raw refusal text: %q", audit)
			}
		})
	}
}
