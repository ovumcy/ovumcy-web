package api

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/pquerna/otp/totp"
)

func wantAuditAccountRef(t *testing.T, email string) string {
	t.Helper()
	ref, err := security.AuditAccountRef([]byte(testAppSecretKey), email)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// ASVS V16.2.1: every second-factor line says whose account it is, a refusal
// that never loads the account included, and says "unknown" when the request
// carries no grant to name one, or one whose account is gone.
func TestASVS_V16_2_1_SecondFactorEventsNameTheAccount(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true})
	user := createOnboardingTestUser(t, database, "second-factor-ref@example.com", "StrongPass1", true)
	secret := setupTOTPForUser(t, database, user.ID, []byte(testAppSecretKey))
	pending := sealTOTPPendingCookieForTest(t, []byte(testAppSecretKey), user.ID, false)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	log.SetOutput(&out)
	submit := func(cookie, code string) {
		response := doTOTPChallengeRequest(t, app, cookie, code, "")
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
	}
	submit(pending, "not-a-code")
	submit(pending, code)
	submit("", code)
	submit(sealTOTPPendingCookieForTest(t, []byte(testAppSecretKey), user.ID+1000, false), code)
	log.SetOutput(originalWriter)

	securityEventLine(t, out.String(), "auth.2fa", "success")
	ref := wantAuditAccountRef(t, user.Email)
	if got, want := auditLineRefs(out.String(), "auth.2fa"), []string{ref, ref, auditAccountUnknown, auditAccountUnknown}; !slices.Equal(got, want) {
		t.Fatalf("auth.2fa account_ref = %v, want %v\n%s", got, want, out.String())
	}
	if strings.Contains(out.String(), user.Email) {
		t.Fatalf("a log line carries the address: %s", out.String())
	}
}

// ASVS V16.2.1: the provider callback names the account once the exchange has
// resolved one, on success and on refusal; the start, and a callback refused
// before or without an account, say it is unknown.
func TestASVS_V16_2_1_ProviderSignInEventsNameTheAccountOrSayItIsUnknown(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	const email = "provider-ref@example.com"
	ref := wantAuditAccountRef(t, email)
	account := models.User{ID: 77, Email: email, Role: models.RoleOwner, OnboardingCompleted: true, AuthSessionVersion: 1}
	cases := map[string]struct {
		result  services.OIDCLoginResult
		authErr error
		noState bool
		want    string
	}{
		"success":                       {result: services.OIDCLoginResult{User: account}, want: ref},
		"second factor asked":           {result: services.OIDCLoginResult{User: account, RequiresTOTP: true}, want: ref},
		"link needs confirming":         {result: services.OIDCLoginResult{User: account, RefusedAccountEmail: email}, authErr: services.ErrOIDCLinkRequiresConfirmation, want: ref},
		"an address two accounts share": {authErr: services.ErrOIDCLinkRequiresConfirmation, want: auditAccountUnknown},
		"the account is refused":        {result: services.OIDCLoginResult{RefusedAccountEmail: email}, authErr: services.ErrOIDCAccountUnavailable, want: ref},
		"no account":                    {authErr: errors.Join(services.ErrOIDCAccountUnavailable, services.ErrAuthRegistrationDisabled), want: auditAccountUnknown},
		"no state cookie":               {result: services.OIDCLoginResult{User: account}, noState: true, want: auditAccountUnknown},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			stub := newStubOIDCWorkflowService(true)
			stub.authURL = "https://id.example.com/authorize"
			stub.result, stub.authErr = tc.result, tc.authErr
			app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{cookieSecure: true, oidcService: stub, auditLogEnabled: true})
			seedStubSignInAccount(t, database, tc.result.User)

			var out bytes.Buffer
			log.SetOutput(&out)
			start := mustAppResponse(t, app, newOwnPageSSOStart(http.MethodGet))
			state := responseCookie(start.Cookies(), secureWireName(t, oidcStateCookieName))
			if state == nil {
				t.Fatal("the start set no state cookie")
			}
			callback := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(url.Values{"state": {stub.lastStartState}, "code": {"provider-code"}}.Encode()))
			callback.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if !tc.noState {
				callback.Header.Set("Cookie", withOIDCBinder(t, start, state.String()))
			}
			mustAppResponse(t, app, callback)
			log.SetOutput(originalWriter)

			if got := auditLineRefs(out.String(), "auth.oidc_start"); !slices.Equal(got, []string{auditAccountUnknown}) {
				t.Fatalf("auth.oidc_start account_ref = %v, want one %q", got, auditAccountUnknown)
			}
			if got := auditLineRefs(out.String(), "auth.oidc_callback"); !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("auth.oidc_callback account_ref = %v, want one %q\n%s", got, tc.want, out.String())
			}
			if strings.Contains(out.String(), email) {
				t.Fatalf("a log line carries the address: %s", out.String())
			}
		})
	}
}

// The other sign-in events keep their form: one that names an address and yet
// has no reference stays without the field instead of claiming "unknown".
func TestOnlyTheAddresslessSignInStepsStateAnUnknownAccount(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true})
	var out bytes.Buffer
	log.SetOutput(&out)
	postAuthForm(t, app, "/api/v1/sessions", url.Values{"email": {"not-an-address"}, "password": {"WrongPass1"}})
	log.SetOutput(originalWriter)

	if got := auditLineRefs(out.String(), "auth.login"); len(got) != 1 || got[0] == auditAccountUnknown {
		t.Fatalf("auth.login account_ref = %q, want one line and no %q", got, auditAccountUnknown)
	}
}
