package api

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var oidcCallbackCausePattern = regexp.MustCompile(`action="auth.oidc_callback".*?cause="([a-z_]+)"`)

// oidcCallbackAuditCause returns the cause of the one auth.oidc_callback line in
// text, "" when the line carries none.
func oidcCallbackAuditCause(t *testing.T, text string) string {
	t.Helper()
	if got := strings.Count(text, `action="auth.oidc_callback"`); got != 1 {
		t.Fatalf("auth.oidc_callback lines = %d, want 1: %q", got, text)
	}
	if match := oidcCallbackCausePattern.FindStringSubmatch(text); match != nil {
		return match[1]
	}
	return ""
}

// Every refusal the callback can tell apart carries its own cause on the audit
// line, and the reply stays byte for byte the generic one: the cause is for the
// operator, never an oracle for the visitor.
func TestOIDCCallbackAuditsEachExchangeRefusalUnderItsOwnCause(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	var baseline bytes.Buffer
	log.SetOutput(&baseline)
	generic := runOIDCCallbackWithAuthError(t, services.ErrOIDCAuthenticationFailed, true)
	if cause := oidcCallbackAuditCause(t, baseline.String()); cause != "" {
		t.Fatalf("an unclassified refusal carries cause %q", cause)
	}
	if generic.authError == "" {
		t.Fatal("expected a flash auth_error from the generic refusal")
	}

	cases := map[string]error{
		"expired":              security.ErrOIDCIDTokenExpired,
		"nonce":                security.ErrOIDCIDTokenNonceMismatch,
		"audience":             security.ErrOIDCIDTokenAudienceMismatch,
		"foreign_audience":     security.ErrOIDCIDTokenForeignAudience,
		"issuer_mismatch":      security.ErrOIDCIDTokenIssuerMismatch,
		"signature_invalid":    security.ErrOIDCIDTokenSignatureInvalid,
		"exchange":             security.ErrOIDCTokenExchangeFailed,
		"provider_unreachable": security.ErrOIDCProviderUnreachable,
		"discovery_invalid":    security.ErrOIDCDiscoveryInvalid,
		"malformed":            security.ErrOIDCIDTokenMalformed,
	}
	for cause, sentinel := range cases {
		var out bytes.Buffer
		log.SetOutput(&out)
		reply := runOIDCCallbackWithAuthError(t, errors.Join(services.ErrOIDCAuthenticationFailed, sentinel), true)
		if got := oidcCallbackAuditCause(t, out.String()); got != cause {
			t.Errorf("%v: audit cause = %q, want %q", sentinel, got, cause)
		}
		if reply != generic {
			t.Errorf("%s: reply differs from the generic refusal: %+v vs %+v", cause, reply, generic)
		}
	}

	var invalid bytes.Buffer
	log.SetOutput(&invalid)
	runOIDCCallbackWithAuthError(t, services.ErrOIDCCallbackInvalid, true)
	if got := oidcCallbackAuditCause(t, invalid.String()); got != "code_missing" {
		t.Errorf("a callback without a code: cause = %q, want code_missing", got)
	}
}

// Two different causes get the same reply down to the byte (status, location,
// cookies and body): the visitor cannot read the cause the operator can.
func TestOIDCCallbackReplyIsByteIdenticalAcrossCauses(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(&bytes.Buffer{})

	signature := runOIDCCallbackWithAuthError(t, errors.Join(services.ErrOIDCAuthenticationFailed, security.ErrOIDCIDTokenSignatureInvalid), true)
	unreachable := runOIDCCallbackWithAuthError(t, errors.Join(services.ErrOIDCAuthenticationFailed, security.ErrOIDCProviderUnreachable), true)
	if signature.status == 0 || signature.location == "" || signature.setCookies == "" {
		t.Fatalf("the compared reply is empty, the comparison proves nothing: %+v", signature)
	}
	if signature != unreachable {
		t.Fatalf("replies differ between causes: %+v vs %+v", signature, unreachable)
	}
}

// The refusals decided before the exchange: no state cookie, a state that is not
// the cookie's, and an error the provider put on the callback itself.
func TestOIDCCallbackAuditsEachPreExchangeRefusalUnderItsOwnCause(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	run := func(t *testing.T, withCookie bool, callback func(state string) url.Values) string {
		t.Helper()
		stub := newStubOIDCWorkflowService(true)
		stub.authURL = "https://id.example.com/authorize"
		app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{cookieSecure: true, oidcService: stub, auditLogEnabled: true})
		startResponse := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
		stateCookie := responseCookie(startResponse.Cookies(), secureWireName(t, oidcStateCookieName))
		if stateCookie == nil {
			t.Fatal("expected OIDC state cookie from start flow")
		}
		request := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(callback(stub.lastStartState).Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if withCookie {
			request.Header.Set("Cookie", withOIDCBinder(t, startResponse, stateCookie.String()))
		}
		var out bytes.Buffer
		log.SetOutput(&out)
		mustAppResponse(t, app, request)
		return oidcCallbackAuditCause(t, out.String())
	}

	cases := []struct {
		cause      string
		withCookie bool
		callback   func(state string) url.Values
	}{
		{"state_missing", false, func(state string) url.Values { return url.Values{"state": {state}, "code": {"c"}} }},
		{"state_mismatch", true, func(string) url.Values { return url.Values{"state": {"another-state"}, "code": {"c"}} }},
		{"provider_error", true, func(state string) url.Values {
			return url.Values{"state": {state}, "error": {"access_denied"}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.cause, func(t *testing.T) {
			if got := run(t, tc.withCookie, tc.callback); got != tc.cause {
				t.Fatalf("cause = %q, want %q", got, tc.cause)
			}
		})
	}
}
