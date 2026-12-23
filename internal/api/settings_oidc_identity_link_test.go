package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/crypto/bcrypt"
)

// TestMapOIDCIdentityLinkReauthError unit-tests every branch of the pure
// mapper directly: cheaper and more precise than driving a full HTTP
// round-trip for each outcome, especially for the cross-user-claim and
// generic-unavailable arms that a step-up flow cannot easily provoke
// end-to-end.
func TestMapOIDCIdentityLinkReauthError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want APIErrorSpec
	}{
		{name: "stale reauth maps to stale", err: services.ErrOIDCReauthStale, want: settingsOIDCReauthStaleErrorSpec()},
		// Its own key, although it wraps the stale sentinel: on a provider that
		// omits auth_time the stale copy's "try again" is a loop with no exit.
		{name: "missing auth_time maps to its own refusal", err: services.ErrOIDCReauthAuthTimeMissing, want: settingsOIDCReauthAuthTimeMissingErrorSpec()},
		{name: "cross-user claim maps to claimed", err: services.ErrOIDCLinkFailed, want: settingsOIDCIdentityLinkClaimedErrorSpec()},
		// WEB-433 H5: a holder sign-in refuses gets sign-in's own reply.
		{name: "claim by an account sign-in refuses maps to sign-in's reply", err: services.ErrOIDCAccountUnavailable, want: authOIDCAccountUnavailableErrorSpec()},
		// WEB-480: not sign-in's 500 reset-token key; the refusal is permanent.
		{name: "claim by a holder whose forced reset cannot be issued maps to account unavailable", err: services.ErrPasswordResetTokenInvalidPasswordState, want: authOIDCAccountUnavailableErrorSpec()},
		// WEB-621: a holder sign-in refuses for a dead second factor.
		{name: "claim by a holder whose second factor cannot be checked maps to account unavailable", err: services.ErrAuthSecondFactorUnavailable, want: authOIDCAccountUnavailableErrorSpec()},
		{name: "sessions revoked since the step-up began maps to session create", err: services.ErrAuthSessionVersionChanged, want: authSessionCreateErrorSpec()},
		{name: "oidc disabled maps to unavailable", err: services.ErrOIDCDisabled, want: authOIDCUnavailableErrorSpec()},
		{name: "oidc unavailable maps to unavailable", err: services.ErrOIDCUnavailable, want: authOIDCUnavailableErrorSpec()},
		{name: "identity resolve failed maps to unavailable", err: services.ErrOIDCIdentityResolveFailed, want: authOIDCUnavailableErrorSpec()},
		{name: "unknown error falls back to authentication failed", err: errors.New("unmapped exchange error"), want: authOIDCAuthenticationFailedErrorSpec()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := mapOIDCIdentityLinkReauthError(tt.err)
			if got.Key != tt.want.Key {
				t.Fatalf("expected error key %q, got %q", tt.want.Key, got.Key)
			}
			if got.Status != tt.want.Status {
				t.Fatalf("expected status %d, got %d", tt.want.Status, got.Status)
			}
			// WEB-483: an auth-form target on a Settings route renders nowhere.
			if got.Target == APIErrorTargetAuthForm {
				t.Fatalf("expected no auth-form target on the Settings link, got %q", got.Target)
			}
		})
	}
}

// TestOIDCIdentityLinkConfirmRefusalLandsOnSettings pins where a refused
// confirm renders (WEB-483): a browser form submit gets the /settings flash
// and never the sign-in page's channel, and an HTMX submit gets the 200
// status fragment.
func TestOIDCIdentityLinkConfirmRefusalLandsOnSettings(t *testing.T) {
	t.Parallel()

	refusals := map[string]struct {
		confirmErr error
		// disabledAtConfirm turns OIDC off between the step-up and the confirm,
		// reaching the handler's own guard instead of ConfirmAndLinkIdentity.
		disabledAtConfirm bool
	}{
		"role refused":                  {confirmErr: services.ErrOIDCAccountUnavailable},
		"forced reset cannot be issued": {confirmErr: services.ErrPasswordResetTokenInvalidPasswordState},
		"second factor unavailable":     {confirmErr: services.ErrAuthSecondFactorUnavailable},
		"identity store unreachable":    {confirmErr: services.ErrOIDCIdentityResolveFailed},
		"unmapped":                      {confirmErr: errors.New("unmapped confirm error")},
		"oidc disabled at confirm":      {disabledAtConfirm: true},
	}
	for name, tc := range refusals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want := mapOIDCIdentityLinkReauthError(services.ErrOIDCDisabled).Key
			if tc.confirmErr != nil {
				want = mapOIDCIdentityLinkReauthError(tc.confirmErr).Key
			}

			fixture := newOIDCStepupFixture(t, "settings-oidc-link-confirm-refusal-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "refused-subject"}
			fixture.oidcStub.confirmLinkErr = tc.confirmErr
			parkPendingLink := func() string {
				fixture.oidcStub.enabled = true
				pending := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
				fixture.oidcStub.enabled = !tc.disabledAtConfirm
				return pending
			}
			sendConfirm := func(pendingCookie string, htmx bool) *http.Response {
				csrfCookie, csrfToken := fixture.settingsCSRF(t)
				request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/oidc/link/confirm", strings.NewReader(url.Values{"csrf_token": {csrfToken}}.Encode()))
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				if htmx {
					request.Header.Set("HX-Request", "true")
				} else {
					request.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
				}
				request.Header.Set("Cookie", joinCookieHeader(settingsCookieHeader(fixture.authCookie, csrfCookie), pendingCookie))
				return mustAppResponse(t, fixture.app, request)
			}

			response := sendConfirm(parkPendingLink(), false)
			_ = response.Body.Close()
			if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/settings" {
				t.Fatalf("expected a 303 to /settings, got %d to %q", response.StatusCode, response.Header.Get("Location"))
			}
			flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
			if flashCookie == nil {
				t.Fatal("expected a refusal flash")
			}
			if payload := decodeFlashCookieForTest(t, flashCookie.Value); payload.SettingsError != want || payload.AuthError != "" {
				t.Fatalf("expected settings error %q and no auth error, got settings=%q auth=%q", want, payload.SettingsError, payload.AuthError)
			}
			// A storage fault keeps the confirmation for a retry; every other
			// refusal spends it.
			spent := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName))
			if keeps := errors.Is(tc.confirmErr, services.ErrOIDCIdentityResolveFailed); keeps != (spent == nil) || (spent != nil && strings.TrimSpace(spent.Value) != "") {
				t.Fatalf("expected the pending link kept=%t, got %v", keeps, spent)
			}
			if tc.disabledAtConfirm && fixture.oidcStub.lastConfirmLinkUserID != 0 {
				t.Fatalf("a confirm refused before the link must link nothing, linked for user %d", fixture.oidcStub.lastConfirmLinkUserID)
			}

			htmx := sendConfirm(parkPendingLink(), true)
			body := mustReadBodyString(t, htmx.Body)
			flashKey := `data-flash-key="` + services.AuthErrorTranslationKey(want) + `"`
			if htmx.StatusCode != http.StatusOK || !strings.Contains(body, flashKey) {
				t.Fatalf("expected an HTMX status fragment carrying %s, got %d: %q", flashKey, htmx.StatusCode, body)
			}
		})
	}
}

// End-to-end coverage of the Settings identity-link step-up (issue #701): the
// authenticated replacement for the public /auth/oidc/link-confirm route,
// removed for good in WEB-77 (see auth_oidc_regressions_test.go).
//
// Reuses the oidcStepupFixture built for the local-password step-up: it wires
// a stubbed provider whose reauth verdict the test controls and an
// authenticated owner session, both of which this flow also needs.

const linkFixturePassword = "StrongPass1"

// giveLinkFixtureAPassword turns the fixture's OIDC-only owner into one with a
// local password: linking a new identity requires the current local password
// as fresh proof of the account holder, on top of the provider re-auth.
func giveLinkFixtureAPassword(t *testing.T, fixture *oidcStepupFixture) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(linkFixturePassword), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash fixture password: %v", err)
	}
	if err := fixture.database.Model(&models.User{}).Where("id = ?", fixture.user.ID).Updates(map[string]any{
		"password_hash":      string(hash),
		"local_auth_enabled": true,
	}).Error; err != nil {
		t.Fatalf("set fixture password: %v", err)
	}
}

func postOIDCIdentityLinkStepupStart(t *testing.T, fixture *oidcStepupFixture) *http.Response {
	t.Helper()
	giveLinkFixtureAPassword(t, fixture)
	return postOIDCIdentityLinkStepupStartWithPassword(t, fixture, linkFixturePassword)
}

func postOIDCIdentityLinkStepupStartWithPassword(t *testing.T, fixture *oidcStepupFixture, password string) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{"csrf_token": {csrfToken}, "password": {password}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/oidc/link/step-up", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	return mustAppResponse(t, fixture.app, request)
}

// linkMovesSessionVersion has the fixture's stub answer a confirm as a link that
// was written: the account moves to the next session version, so this device
// needs a re-issued session.
func linkMovesSessionVersion(t *testing.T, fixture *oidcStepupFixture) {
	t.Helper()
	fixture.oidcStub.identityLinkWrite = func(userID uint, sessionVersion int) {
		if err := fixture.database.Model(&models.User{}).Where("id = ?", userID).
			UpdateColumn("auth_session_version", sessionVersion).Error; err != nil {
			t.Errorf("move the session version with the link: %v", err)
		}
	}
}

// readOIDCLinkPendingCookie returns the "name=value" pair of the pending link
// a step-up callback parked.
func readOIDCLinkPendingCookie(t *testing.T, response *http.Response) string {
	t.Helper()
	cookie := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName))
	if cookie == nil || strings.TrimSpace(cookie.Value) == "" {
		t.Fatal("expected the callback to park the identity in the pending-link cookie")
	}
	return cookie.Name + "=" + cookie.Value
}

// postOIDCIdentityLinkConfirm sends the interstitial's confirm form for the
// fixture's session, with or without the CSRF token.
func postOIDCIdentityLinkConfirm(t *testing.T, fixture *oidcStepupFixture, authCookie string, pendingCookie string, withCSRF bool) *http.Response {
	t.Helper()
	return postOIDCIdentityLinkInterstitialForm(t, fixture, "/api/v1/users/current/oidc/link/confirm", authCookie, pendingCookie, withCSRF)
}

// postOIDCIdentityLinkInterstitialForm sends one of the interstitial's two
// forms, confirm or cancel, as a browser form submit.
func postOIDCIdentityLinkInterstitialForm(t *testing.T, fixture *oidcStepupFixture, path string, authCookie string, pendingCookie string, withCSRF bool) *http.Response {
	t.Helper()
	return postOIDCIdentityLinkInterstitialFormAccepting(t, fixture, path, authCookie, pendingCookie, withCSRF, noJSBrowserAccept)
}

// postOIDCIdentityLinkInterstitialFormAccepting is the same submit under the
// given Accept; "*/*" is a script's fetch of the same form.
func postOIDCIdentityLinkInterstitialFormAccepting(t *testing.T, fixture *oidcStepupFixture, path string, authCookie string, pendingCookie string, withCSRF bool, accept string) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := loadSettingsCSRFContextNamed(t, fixture.app, authCookie, CSRFCookieWireName(fixture.cookieSecure))
	form := url.Values{}
	if withCSRF {
		form.Set("csrf_token", csrfToken)
	}
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", accept)
	request.Header.Set("Cookie", joinCookieHeader(settingsCookieHeader(authCookie, csrfCookie), pendingCookie))
	return mustAppResponse(t, fixture.app, request)
}

// runOIDCIdentityLinkCallback starts the link step-up and returns the
// callback's response, which parks the identity without linking it.
func runOIDCIdentityLinkCallback(t *testing.T, fixture *oidcStepupFixture) *http.Response {
	t.Helper()
	startResponse := postOIDCIdentityLinkStepupStart(t, fixture)
	t.Cleanup(func() { _ = startResponse.Body.Close() })
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)
	callbackResponse := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
	t.Cleanup(func() { _ = callbackResponse.Body.Close() })
	return callbackResponse
}

// confirmOIDCIdentityLinkThroughStepup runs the whole flow — start, callback,
// the owner's confirm — and returns the confirm's response.
func confirmOIDCIdentityLinkThroughStepup(t *testing.T, fixture *oidcStepupFixture) *http.Response {
	t.Helper()
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
	response := postOIDCIdentityLinkConfirm(t, fixture, fixture.authCookie, pendingCookie, true)
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

// TestOIDCIdentityLinkStepupStartRefusesWithoutALiveSession pins (a): the
// settings route is behind AuthRequired/OwnerOnly like every other
// usersCurrent route, so a request carrying no session must be refused before
// anything is minted.
func TestOIDCIdentityLinkStepupStartRefusesWithoutALiveSession(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-no-session@example.com")

	// A genuine CSRF cookie+token pair, so the refusal below is provably
	// AuthRequired's and not the CSRF middleware's — the auth cookie is the
	// only thing missing from this request.
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{"csrf_token": {csrfToken}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/oidc/link/step-up", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", csrfCookie.String())
	response := mustAppResponse(t, fixture.app, request)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no session, got %d", response.StatusCode)
	}
	for _, cookie := range response.Cookies() {
		if cookie.Name == secureWireName(t, oidcStepupCookieName) && cookie.Value != "" {
			t.Fatal("expected no step-up cookie to be minted for an unauthenticated request")
		}
	}
	if fixture.oidcStub.lastReauthState != "" {
		t.Fatal("expected no reauth to have been started without a session")
	}
}

// TestOIDCIdentityLinkStepupStartRefusesWhenOIDCIsDisabled covers the branch
// StartOIDCIdentityLinkStepup takes when the provider is not configured at
// all — the same reason the Settings card itself is hidden in that case
// (TestSettingsPageShowsOIDCLinkCardOnlyWhenOIDCIsEnabled), pinned here at
// the endpoint a client could still reach directly.
func TestOIDCIdentityLinkStepupStartRefusesWhenOIDCIsDisabled(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-provider-disabled@example.com")
	fixture.oidcStub.enabled = false

	response := postOIDCIdentityLinkStepupStart(t, fixture)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == http.StatusOK {
		t.Fatal("expected the start to refuse when the provider is disabled")
	}
	if fixture.oidcStub.lastReauthState != "" {
		t.Fatal("expected no reauth to have been started when the provider is disabled")
	}
}

// TestOIDCIdentityLinkStepupStartSurfacesAProviderFailure covers the branch
// where StartReauth itself fails (provider unreachable): the step-up cookie
// must not be left behind arming a flow the owner can never complete.
func TestOIDCIdentityLinkStepupStartSurfacesAProviderFailure(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-start-failure@example.com")
	fixture.oidcStub.reauthStartErr = services.ErrOIDCUnavailable

	response := postOIDCIdentityLinkStepupStart(t, fixture)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == http.StatusOK {
		t.Fatal("expected the start to fail when the provider is unreachable")
	}
	for _, cookie := range response.Cookies() {
		if cookie.Name == secureWireName(t, oidcStepupCookieName) && cookie.Value != "" {
			t.Fatal("expected no usable step-up cookie after a failed start")
		}
	}
}

// TestOIDCIdentityLinkStepupStartReturnsAnInterstitialForBrowsers covers the
// non-JSON arm: a settings form submit cannot redirect straight to the
// provider, because the page's CSP pins form-action to 'self' across the
// redirect chain.
func TestOIDCIdentityLinkStepupStartReturnsAnInterstitialForBrowsers(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-start-browser@example.com")
	giveLinkFixtureAPassword(t, fixture)

	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{"csrf_token": {csrfToken}, "password": {linkFixturePassword}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/oidc/link/step-up", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "text/html")
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))

	response := mustAppResponse(t, fixture.app, request)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with an interstitial for a browser submit, got %d", response.StatusCode)
	}
	body := mustReadBodyString(t, response.Body)
	if !strings.Contains(body, fixture.oidcStub.reauthURL) {
		t.Fatalf("expected the interstitial to carry the provider URL, got %q", body)
	}
}

// TestOIDCIdentityLinkStepupCallbackRefusesAMismatchedState pins the state
// check on the callback: a step-up cookie presented with someone else's state
// parameter must not authorize the link it names.
func TestOIDCIdentityLinkStepupCallbackRefusesAMismatchedState(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-state-mismatch@example.com")

	startResponse := postOIDCIdentityLinkStepupStart(t, fixture)
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)

	callbackResponse := postOIDCStepupCallback(t, fixture, stepupCookie, "not-the-state-that-was-minted", "callback-code")
	defer func() { _ = callbackResponse.Body.Close() }()

	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatal("a mismatched state must link nothing")
	}
}

// TestOIDCIdentityLinkStepupCallbackRefusesAProviderError covers the arm
// where the provider reports a failure in the callback itself.
func TestOIDCIdentityLinkStepupCallbackRefusesAProviderError(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-provider-error@example.com")

	startResponse := postOIDCIdentityLinkStepupStart(t, fixture)
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	form := url.Values{"state": {state}, "code": {""}, "error": {"access_denied"}}
	request := httptest.NewRequest(http.MethodPost, "/auth/oidc/callback", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, stepupCookie))
	response := mustAppResponse(t, fixture.app, request)
	defer func() { _ = response.Body.Close() }()

	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatal("a provider error must link nothing")
	}
}

// TestOIDCIdentityLinkStepupCallbackRefusesWithoutTheStepupFactor pins (b): a
// callback presenting no step-up cookie at all — the case of a session that
// never actually completed the fresh provider re-authentication — must not
// link anything, even carrying a live owner session and a state value the
// provider genuinely issued.
func TestOIDCIdentityLinkStepupCallbackRefusesWithoutTheStepupFactor(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-no-stepup@example.com")

	startResponse := postOIDCIdentityLinkStepupStart(t, fixture)
	defer func() { _ = startResponse.Body.Close() }()
	if startResponse.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from the step-up start, got %d", startResponse.StatusCode)
	}
	state := extractStepupCallbackState(t, fixture)

	// The callback below carries the auth session but deliberately NOT the
	// sealed step-up cookie the start response set — the ordinary-login path
	// (no stepupState at all) is what CompleteOIDCLogin falls through to, and
	// with no matching /auth/oidc/start state cookie either it must refuse.
	form := url.Values{"state": {state}, "code": {"callback-code"}}
	request := httptest.NewRequest(http.MethodPost, "/auth/oidc/callback", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", fixture.authCookie)
	response := mustAppResponse(t, fixture.app, request)
	defer func() { _ = response.Body.Close() }()

	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatalf("expected ConfirmAndLinkIdentity to never run without the step-up cookie, but it ran for user id %d", fixture.oidcStub.lastConfirmLinkUserID)
	}
}

// TestOIDCIdentityLinkStepupCallbackRefusesAStaleReauth extends (b) to the
// case where the step-up cookie IS presented but the provider's proof of a
// fresh authentication is stale — the same freshness gate the erasure and
// local-password step-ups enforce.
func TestOIDCIdentityLinkStepupCallbackRefusesAStaleReauth(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-stale@example.com")

	startResponse := postOIDCIdentityLinkStepupStart(t, fixture)
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	fixture.oidcStub.identityLinkReauthErr = services.ErrOIDCReauthStale

	callbackResponse := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
	defer func() { _ = callbackResponse.Body.Close() }()

	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatal("a stale reauth must never persist a link")
	}
	flashCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		t.Fatal("expected a flash cookie carrying the refusal")
	}
	// On SettingsError, not AuthError: /settings reads only the settings channel,
	// so the auth channel would carry this refusal to a page it never reaches.
	if payload := decodeFlashCookieForTest(t, flashCookie.Value); payload.SettingsError != settingsOIDCReauthStaleErrorSpec().Key {
		t.Fatalf("expected the stale-reauth refusal %q on the settings flash channel, got %q (auth channel holds %q)", settingsOIDCReauthStaleErrorSpec().Key, payload.SettingsError, payload.AuthError)
	}
}

// TestOIDCIdentityLinkStepupCallbackAnswersAHolderSignInStopsShortOf: where
// services.SignInStop stops sign-in for the holder, the step-up callback
// flashes the account-unavailable key and parks nothing to confirm (WEB-480).
func TestOIDCIdentityLinkStepupCallbackAnswersAHolderSignInStopsShortOf(t *testing.T) {
	t.Parallel()

	for name, stop := range map[string]error{
		"role refused":                  services.ErrOIDCAccountUnavailable,
		"forced reset cannot be issued": services.ErrPasswordResetTokenInvalidPasswordState,
	} {
		fixture := newOIDCStepupFixture(t, "settings-oidc-link-holder-stop@example.com")
		startResponse := postOIDCIdentityLinkStepupStart(t, fixture)
		stepupCookie := readStepupCookie(t, startResponse)
		_ = startResponse.Body.Close()
		state := extractStepupCallbackState(t, fixture)
		fixture.oidcStub.identityLinkReauthErr = stop

		callbackResponse := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
		_ = callbackResponse.Body.Close()

		if callbackResponse.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: expected a redirect, got %d", name, callbackResponse.StatusCode)
		}
		if cookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); cookie != nil && strings.TrimSpace(cookie.Value) != "" {
			t.Fatalf("%s: a refused claim must park no pending link", name)
		}
		flashCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, flashCookieName))
		if flashCookie == nil {
			t.Fatalf("%s: expected a flash cookie carrying the refusal", name)
		}
		if got, want := decodeFlashCookieForTest(t, flashCookie.Value).SettingsError, authOIDCAccountUnavailableErrorSpec().Key; got != want {
			t.Fatalf("%s: expected settings flash %q, got %q", name, want, got)
		}
	}
}

// TestOIDCIdentityLinkStepupCallbackRefusesAForeignSession is the identity-
// binding counterpart to the erasure flow's own test of the same name: a
// step-up cookie minted for one owner, presented alongside another owner's
// session, must link nothing.
func TestOIDCIdentityLinkStepupCallbackRefusesAForeignSession(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-foreign-session@example.com")

	startResponse := postOIDCIdentityLinkStepupStart(t, fixture)
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	form := url.Values{"state": {state}, "code": {"callback-code"}}
	request := httptest.NewRequest(http.MethodPost, "/auth/oidc/callback", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// A session for a DIFFERENT account than the one the step-up cookie names.
	otherUser := createOnboardingTestUser(t, fixture.database, "settings-oidc-link-intruder@example.com", "StrongPass1", true)
	request.Header.Set("Cookie", joinCookieHeader(issueAuthCookieForUserNamed(t, otherUser, secureWireName(t, authCookieName)), stepupCookie))
	response := mustAppResponse(t, fixture.app, request)
	defer func() { _ = response.Body.Close() }()

	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatal("a step-up presented with another owner's session must link nothing")
	}
	flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		t.Fatal("expected a flash cookie carrying the refusal")
	}
	if payload := decodeFlashCookieForTest(t, flashCookie.Value); payload.SettingsError != settingsOIDCReauthMismatchErrorSpec().Key {
		t.Fatalf("expected the identity-mismatch refusal %q on the settings flash channel, got %q (auth channel holds %q)", settingsOIDCReauthMismatchErrorSpec().Key, payload.SettingsError, payload.AuthError)
	}
}

// TestOIDCIdentityLinkStepupCallbackLinksNothingBeforeTheOwnerConfirms is the
// WEB-401 repro. The callback is CSRF-exempt, so an attacker who obtained the
// owner's authorize URL can post their own code into the owner's browser; the
// identity that arrives that way must not be linked on arrival. The callback
// parks it in the owner-bound pending cookie and sends the browser to the
// confirmation page, writing nothing.
func TestOIDCIdentityLinkStepupCallbackLinksNothingBeforeTheOwnerConfirms(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-pending@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{
		Issuer:        "https://id.example.com",
		Subject:       "settings-pending-subject",
		Email:         "provider-side@example.net",
		EmailVerified: true,
	}

	callbackResponse := runOIDCIdentityLinkCallback(t, fixture)

	if fixture.oidcStub.lastIdentityLinkUserID != fixture.user.ID {
		t.Fatalf("expected VerifyIdentityLinkReauth to run for user %d, got %d", fixture.user.ID, fixture.oidcStub.lastIdentityLinkUserID)
	}
	fixture.oidcStub.assertIdentityLinkExchangeMatchesStart(t, "callback-code")
	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatalf("the callback must link nothing before the owner confirms, but ConfirmAndLinkIdentity ran for user %d", fixture.oidcStub.lastConfirmLinkUserID)
	}
	if callbackResponse.StatusCode != http.StatusSeeOther || callbackResponse.Header.Get("Location") != oidcLinkConfirmPagePath {
		t.Fatalf("expected a 303 to %s, got %d to %q", oidcLinkConfirmPagePath, callbackResponse.StatusCode, callbackResponse.Header.Get("Location"))
	}
	if reissued := responseCookie(callbackResponse.Cookies(), secureWireName(t, authCookieName)); reissued != nil {
		t.Fatalf("the callback changed nothing and must not touch the session, got %v", reissued)
	}
	pendingCookie := readOIDCLinkPendingCookie(t, callbackResponse)

	// The page names the provider and the identity the owner is asked to link.
	request := httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, pendingCookie))
	page := mustAppResponse(t, fixture.app, request)
	defer func() { _ = page.Body.Close() }()
	assertStatusCode(t, page, http.StatusOK)
	assertBodyContainsAll(t, mustReadBodyString(t, page.Body),
		bodyStringMatch{fragment: "https://id.example.com", message: "expected the provider on the confirmation page"},
		bodyStringMatch{fragment: "provider-side@example.net", message: "expected the provider-reported email on the confirmation page"},
		bodyStringMatch{fragment: `action="/api/v1/users/current/oidc/link/confirm"`, message: "expected the confirm form"},
		bodyStringMatch{fragment: `name="csrf_token"`, message: "expected the confirm form to carry the CSRF token"},
	)
	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatal("rendering the confirmation page must link nothing")
	}
}

// TestOIDCIdentityLinkConfirmPageShowsTheSubjectWithoutAVerifiedEmail pins the
// other arm of the identity line: with no email claim, or an unverified one —
// on a self-registration provider an attacker can claim the owner's own
// address — the page names the provider-side subject and never the email.
func TestOIDCIdentityLinkConfirmPageShowsTheSubjectWithoutAVerifiedEmail(t *testing.T) {
	t.Parallel()

	for name, email := range map[string]string{"no email": "", "unverified email": "settings-oidc-link-no-email@example.com"} {
		fixture := newOIDCStepupFixture(t, "settings-oidc-link-no-email@example.com")
		fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "subject-without-email", Email: email}
		pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))

		request := httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, pendingCookie))
		page := mustAppResponse(t, fixture.app, request)
		assertStatusCode(t, page, http.StatusOK)
		body := mustReadBodyString(t, page.Body)
		_ = page.Body.Close()
		assertBodyContainsAll(t, body,
			bodyStringMatch{fragment: "data-oidc-link-confirm-subject", message: name + ": expected the subject line"},
			bodyStringMatch{fragment: "subject-without-email", message: name + ": expected the provider-side subject on the page"},
		)
		assertPageSignOut(t, "link confirmation", body, "data-header-sign-out")
		if strings.Contains(body, "data-oidc-link-confirm-email") {
			t.Fatalf("%s: the page must not name an unverified email", name)
		}
	}
}

// TestOIDCIdentityLinkConfirmPageWithoutAPendingLinkLandsOnSettings: the page
// has nothing to show without a pending link for this account, including one
// parked for another account.
func TestOIDCIdentityLinkConfirmPageWithoutAPendingLinkLandsOnSettings(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-page-empty@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "page-foreign-subject"}
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
	otherUser := createOnboardingTestUser(t, fixture.database, "settings-oidc-link-page-other@example.com", "StrongPass1", true)

	for name, cookie := range map[string]string{
		"no pending link":           fixture.authCookie,
		"another account's pending": joinCookieHeader(issueAuthCookieForUserNamed(t, otherUser, secureWireName(t, authCookieName)), pendingCookie),
	} {
		request := httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
		request.Header.Set("Cookie", cookie)
		response := mustAppResponse(t, fixture.app, request)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/settings" {
			t.Fatalf("%s: expected a 303 to /settings, got %d to %q", name, response.StatusCode, response.Header.Get("Location"))
		}
	}
}

// TestOIDCIdentityLinkStepupCompletesAndCreatesTheBinding is the positive
// anchor: after the callback parked the identity, the owner's confirm calls
// ConfirmAndLinkIdentity for the SAME account that started the flow, from the
// step-up session's version, with the (issuer, subject) the exchange resolved
// to.
func TestOIDCIdentityLinkStepupCompletesAndCreatesTheBinding(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-success@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{
		Issuer:  "https://id.example.com",
		Subject: "settings-linked-subject",
	}
	linkMovesSessionVersion(t, fixture)

	confirmResponse := confirmOIDCIdentityLinkThroughStepup(t, fixture)

	if want := services.NormalizeAuthSessionVersion(fixture.user.AuthSessionVersion); services.NormalizeAuthSessionVersion(fixture.oidcStub.lastIdentityLinkSessionVersion) != want {
		t.Fatalf("expected the link to revoke from the step-up session's version %d, got %d", want, fixture.oidcStub.lastIdentityLinkSessionVersion)
	}
	if fixture.oidcStub.lastConfirmLinkUserID != fixture.user.ID {
		t.Fatalf("expected ConfirmAndLinkIdentity to run for user %d, got %d", fixture.user.ID, fixture.oidcStub.lastConfirmLinkUserID)
	}
	if fixture.oidcStub.lastConfirmLinkClaims.Issuer != "https://id.example.com" || fixture.oidcStub.lastConfirmLinkClaims.Subject != "settings-linked-subject" {
		t.Fatalf("unexpected linked claims: %+v", fixture.oidcStub.lastConfirmLinkClaims)
	}
	if confirmResponse.StatusCode != http.StatusSeeOther || confirmResponse.Header.Get("Location") != "/settings" {
		t.Fatalf("expected a 303 to /settings, got %d to %q", confirmResponse.StatusCode, confirmResponse.Header.Get("Location"))
	}

	flashCookie := responseCookie(confirmResponse.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		t.Fatal("expected a success flash cookie")
	}
	if payload := decodeFlashCookieForTest(t, flashCookie.Value); payload.SettingsSuccess != "oidc_identity_linked" {
		t.Fatalf("expected settings_success=oidc_identity_linked, got %q", payload.SettingsSuccess)
	}
	// The link revoked every earlier session in the same write; this device is
	// re-issued one rather than signed out.
	if reissued := responseCookie(confirmResponse.Cookies(), secureWireName(t, authCookieName)); reissued == nil || strings.TrimSpace(reissued.Value) == "" {
		t.Fatal("expected the link to re-issue this device's auth cookie")
	}
	// The pending link is spent.
	if spent := responseCookie(confirmResponse.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); spent == nil || strings.TrimSpace(spent.Value) != "" {
		t.Fatalf("expected the confirm to clear the pending-link cookie, got %v", spent)
	}
}

// TestOIDCIdentityLinkConfirmRefusesWithoutCSRF: the confirm is the step that
// breaks the cross-site chain, so a post without the page's CSRF token — what
// a cross-site form can send — links nothing even with the pending cookie.
func TestOIDCIdentityLinkConfirmRefusesWithoutCSRF(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-confirm-csrf@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "csrf-subject"}
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))

	response := postOIDCIdentityLinkConfirm(t, fixture, fixture.authCookie, pendingCookie, false)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("expected the CSRF middleware to refuse the confirm with 403, got %d", response.StatusCode)
	}
	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatal("a confirm without the CSRF token must link nothing")
	}
}

// TestOIDCIdentityLinkConfirmRefusesWithoutAPendingLinkOfThisAccount: the
// identity is read only from a pending cookie minted for the session's own
// account; none, or another account's, links nothing and asks for a new
// step-up.
func TestOIDCIdentityLinkConfirmRefusesWithoutAPendingLinkOfThisAccount(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-confirm-foreign@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "foreign-pending-subject"}
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
	otherUser := createOnboardingTestUser(t, fixture.database, "settings-oidc-link-confirm-other@example.com", "StrongPass1", true)

	for name, tc := range map[string]struct {
		authCookie    string
		pendingCookie string
	}{
		"no pending link":           {authCookie: fixture.authCookie},
		"another account's pending": {authCookie: issueAuthCookieForUserNamed(t, otherUser, secureWireName(t, authCookieName)), pendingCookie: pendingCookie},
	} {
		response := postOIDCIdentityLinkConfirm(t, fixture, tc.authCookie, tc.pendingCookie, true)
		_ = response.Body.Close()
		if fixture.oidcStub.lastConfirmLinkUserID != 0 {
			t.Fatalf("%s: linked for user %d", name, fixture.oidcStub.lastConfirmLinkUserID)
		}
		if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/settings" {
			t.Fatalf("%s: expected a 303 to /settings, got %d to %q", name, response.StatusCode, response.Header.Get("Location"))
		}
		flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
		if flashCookie == nil {
			t.Fatalf("%s: expected a refusal flash", name)
		}
		if payload := decodeFlashCookieForTest(t, flashCookie.Value); payload.SettingsError != settingsOIDCReauthStaleErrorSpec().Key {
			t.Fatalf("%s: expected %q, got %q", name, settingsOIDCReauthStaleErrorSpec().Key, payload.SettingsError)
		}
	}
}

// TestOIDCIdentityLinkConfirmFromAnEarlierSessionVersionAnswersStale is
// WEB-430's repro: the link is parked at one session version, a revocation this
// device survives (a password change re-issues its cookie) moves the account
// to the next, and the confirm arrives on the re-issued session. The pending
// link is stale: nothing is linked, the stale refusal asks for a new step-up,
// and the live session is kept rather than signed out.
func TestOIDCIdentityLinkConfirmFromAnEarlierSessionVersionAnswersStale(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-confirm-lagging@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "lagging-pending-subject"}
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))

	bumped := storedAuthSessionVersion(t, fixture.database, fixture.user.ID) + 1
	if err := fixture.database.Model(&models.User{}).Where("id = ?", fixture.user.ID).UpdateColumn("auth_session_version", bumped).Error; err != nil {
		t.Fatalf("bump the session version: %v", err)
	}
	reissuedUser := fixture.user
	reissuedUser.AuthSessionVersion = bumped
	reissuedAuthCookie := issueAuthCookieForUserNamed(t, reissuedUser, secureWireName(t, authCookieName))

	// The interstitial offers no confirm form for it either.
	pageRequest := httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
	pageRequest.Header.Set("Cookie", joinCookieHeader(reissuedAuthCookie, pendingCookie))
	page := mustAppResponse(t, fixture.app, pageRequest)
	_ = page.Body.Close()
	if page.StatusCode != http.StatusSeeOther || page.Header.Get("Location") != "/settings" {
		t.Fatalf("expected the page to land on /settings for a stale pending link, got %d to %q", page.StatusCode, page.Header.Get("Location"))
	}
	if spent := responseCookie(page.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); spent == nil || strings.TrimSpace(spent.Value) != "" {
		t.Fatalf("expected the page to clear the stale pending link, got %v", spent)
	}

	// Sent anyway (an interstitial left open in another tab). The auth cookie
	// staying untouched also rules out refuseSessionRevokedDuring, which clears
	// it in the same call that logs session_revoked_during_link.
	response := postOIDCIdentityLinkConfirm(t, fixture, reissuedAuthCookie, pendingCookie, true)
	defer func() { _ = response.Body.Close() }()

	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatalf("a pending link from an earlier session version must link nothing, linked for user %d", fixture.oidcStub.lastConfirmLinkUserID)
	}
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/settings" {
		t.Fatalf("expected a 303 to /settings, got %d to %q", response.StatusCode, response.Header.Get("Location"))
	}
	flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil {
		t.Fatal("expected a refusal flash")
	}
	if payload := decodeFlashCookieForTest(t, flashCookie.Value); payload.SettingsError != settingsOIDCReauthStaleErrorSpec().Key || payload.AuthError != "" {
		t.Fatalf("expected settings error %q and no auth error, got settings=%q auth=%q", settingsOIDCReauthStaleErrorSpec().Key, payload.SettingsError, payload.AuthError)
	}
	if authCookie := responseCookie(response.Cookies(), secureWireName(t, authCookieName)); authCookie != nil {
		t.Fatalf("the live session must be kept, but the response set the auth cookie to %v", authCookie)
	}
	if spent := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); spent == nil || strings.TrimSpace(spent.Value) != "" {
		t.Fatalf("expected the stale pending link to be cleared, got %v", spent)
	}
	if got := storedAuthSessionVersion(t, fixture.database, fixture.user.ID); got != bumped {
		t.Fatalf("a refused confirm must write nothing, stored version moved from %d to %d", bumped, got)
	}
}

// TestOIDCIdentityLinkConfirmSignsOutOnARevocationAfterTheVersionCheck pins
// the second line behind the version check: a revocation that lands between
// it and the write fails the write's compare-and-set, and that one still signs
// this device out.
func TestOIDCIdentityLinkConfirmSignsOutOnARevocationAfterTheVersionCheck(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-confirm-cas@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "cas-subject"}
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
	fixture.oidcStub.confirmLinkErr = services.ErrAuthSessionVersionChanged

	response := postOIDCIdentityLinkConfirm(t, fixture, fixture.authCookie, pendingCookie, true)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/login" {
		t.Fatalf("expected a 303 to /login, got %d to %q", response.StatusCode, response.Header.Get("Location"))
	}
	if authCookie := responseCookie(response.Cookies(), secureWireName(t, authCookieName)); authCookie == nil || strings.TrimSpace(authCookie.Value) != "" {
		t.Fatalf("expected the auth cookie to be cleared, got %v", authCookie)
	}
	flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || decodeFlashCookieForTest(t, flashCookie.Value).AuthError != authSessionCreateErrorSpec().Key {
		t.Fatalf("expected the %q auth flash", authSessionCreateErrorSpec().Key)
	}
}

// pendingCookieAfter is the pending-link cookie a browser sends on its next
// request: the one it held, unless the response replaced or cleared it.
func pendingCookieAfter(t *testing.T, response *http.Response, held string) string {
	t.Helper()
	cookie := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName))
	switch {
	case cookie == nil:
		return held
	case strings.TrimSpace(cookie.Value) == "":
		return ""
	default:
		return cookie.Name + "=" + cookie.Value
	}
}

// TestOIDCIdentityLinkCancelRetractsThePendingLink is WEB-431's repro: the
// owner declines the identity on the interstitial, and a later visit to the
// page within the pending link's lifetime offers no confirm form, nor does a
// replayed confirm link anything.
func TestOIDCIdentityLinkCancelRetractsThePendingLink(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-cancel@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "declined-subject"}
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))

	// Positive control: before the cancel the page offers both forms.
	request := httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
	request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, pendingCookie))
	page := mustAppResponse(t, fixture.app, request)
	assertStatusCode(t, page, http.StatusOK)
	assertBodyContainsAll(t, mustReadBodyString(t, page.Body),
		bodyStringMatch{fragment: `action="/api/v1/users/current/oidc/link/confirm"`, message: "expected the confirm form before the cancel"},
		bodyStringMatch{fragment: `action="/api/v1/users/current/oidc/link/cancel"`, message: "expected Cancel to be a form posting to the cancel endpoint"},
	)
	_ = page.Body.Close()

	cancel := postOIDCIdentityLinkInterstitialForm(t, fixture, "/api/v1/users/current/oidc/link/cancel", fixture.authCookie, pendingCookie, true)
	_ = cancel.Body.Close()
	if cancel.StatusCode != http.StatusSeeOther || cancel.Header.Get("Location") != "/settings" {
		t.Fatalf("expected the cancel to 303 to /settings, got %d to %q", cancel.StatusCode, cancel.Header.Get("Location"))
	}
	flashCookie := responseCookie(cancel.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || decodeFlashCookieForTest(t, flashCookie.Value).SettingsSuccess != "oidc_link_cancelled" {
		t.Fatal("expected the oidc_link_cancelled flash")
	}
	if authCookie := responseCookie(cancel.Cookies(), secureWireName(t, authCookieName)); authCookie != nil {
		t.Fatalf("the cancel must leave the session alone, got %v", authCookie)
	}
	nextPending := pendingCookieAfter(t, cancel, pendingCookie)

	request = httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
	request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, nextPending))
	page = mustAppResponse(t, fixture.app, request)
	_ = page.Body.Close()
	if page.StatusCode != http.StatusSeeOther || page.Header.Get("Location") != "/settings" {
		t.Fatalf("expected the page to have no pending link after the cancel (303 to /settings), got %d to %q", page.StatusCode, page.Header.Get("Location"))
	}

	confirm := postOIDCIdentityLinkConfirm(t, fixture, fixture.authCookie, nextPending, true)
	_ = confirm.Body.Close()
	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatalf("a confirm after the cancel must link nothing, linked for user %d", fixture.oidcStub.lastConfirmLinkUserID)
	}
}

// TestOIDCIdentityLinkCancelRefusesWithoutCSRF: the cancel is a state change
// like the confirm, so a post without the page's CSRF token is refused before
// the handler and the pending link stays as it was.
func TestOIDCIdentityLinkCancelRefusesWithoutCSRF(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-cancel-csrf@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "cancel-csrf-subject"}
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))

	response := postOIDCIdentityLinkInterstitialForm(t, fixture, "/api/v1/users/current/oidc/link/cancel", fixture.authCookie, pendingCookie, false)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("expected the CSRF middleware to refuse the cancel with 403, got %d", response.StatusCode)
	}
	if pendingCookieAfter(t, response, pendingCookie) != pendingCookie {
		t.Fatal("a refused cancel must leave the pending link in place")
	}
}

// TestOIDCIdentityLinkStepupStartRequiresTheAccountPassword is R3's repro: a
// live session alone — what a hijacker holds — must not be able to start the
// flow that binds THEIR provider subject to the account. Without the current
// local password nothing is minted and no provider re-auth begins; the
// positive anchor is TestOIDCIdentityLinkStepupCompletesAndCreatesTheBinding,
// which sends the right password through the same helper.
func TestOIDCIdentityLinkStepupStartRequiresTheAccountPassword(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		withPassword bool
		submitted    string
		wantKey      string
	}{
		"session only, no password": {withPassword: true, submitted: "", wantKey: settingsMissingPasswordErrorSpec().Key},
		"wrong password":            {withPassword: true, submitted: "WrongPass1", wantKey: settingsInvalidPasswordErrorSpec().Key},
		// WEB-54: an account with no local password answers with the SAME key
		// as a wrong password — settingsInvalidPasswordErrorSpec, not the
		// distinct "local password required" this used to assert.
		"account has no local password": {withPassword: false, submitted: "StrongPass1", wantKey: settingsInvalidPasswordErrorSpec().Key},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := newOIDCStepupFixture(t, "settings-oidc-link-pw-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			if tc.withPassword {
				giveLinkFixtureAPassword(t, fixture)
			}
			response := postOIDCIdentityLinkStepupStartWithPassword(t, fixture, tc.submitted)
			defer func() { _ = response.Body.Close() }()

			if response.StatusCode == http.StatusOK {
				t.Fatal("expected the link start to refuse without the account password")
			}
			if body := mustReadBodyString(t, response.Body); !strings.Contains(body, tc.wantKey) {
				t.Fatalf("expected error key %q, got %q", tc.wantKey, body)
			}
			for _, cookie := range response.Cookies() {
				if cookie.Name == secureWireName(t, oidcStepupCookieName) && cookie.Value != "" {
					t.Fatal("expected no step-up cookie without the account password")
				}
			}
			if fixture.oidcStub.lastReauthState != "" {
				t.Fatal("expected no provider re-auth to start without the account password")
			}
		})
	}
}

func deleteOIDCIdentity(t *testing.T, fixture *oidcStepupFixture, identityID string, password string, withCSRF bool) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{"password": {password}}
	if withCSRF {
		form.Set("csrf_token", csrfToken)
	}
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/users/current/oidc/identities/"+identityID, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	return mustAppResponse(t, fixture.app, request)
}

// TestOIDCIdentityUnlinkRequiresCSRFAndThePassword pins the route's gates:
// CSRF at the middleware, then the budgeted password re-auth, before the
// service is ever asked.
func TestOIDCIdentityUnlinkRequiresCSRFAndThePassword(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-unlink-gates@example.com")
	giveLinkFixtureAPassword(t, fixture)
	identityID := strconv.FormatUint(uint64(fixture.identity.ID), 10)

	noCSRF := deleteOIDCIdentity(t, fixture, identityID, linkFixturePassword, false)
	defer func() { _ = noCSRF.Body.Close() }()
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without a CSRF token, got %d", noCSRF.StatusCode)
	}

	wrong := deleteOIDCIdentity(t, fixture, identityID, "WrongPass1", true)
	defer func() { _ = wrong.Body.Close() }()
	if wrong.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for a wrong password, got %d", wrong.StatusCode)
	}

	badID := deleteOIDCIdentity(t, fixture, "not-a-number", linkFixturePassword, true)
	defer func() { _ = badID.Body.Close() }()
	if badID.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for a malformed id, got %d", badID.StatusCode)
	}

	// CodeQL flagged the id parse as an unbounded uint64->uint truncation
	// (converted to `uint` without an upper bound); it now goes through
	// parseRequestUint, which parses at the platform's own uint width. An id
	// past even uint64's range still fails to parse, so it takes the same
	// not-found path a malformed id does rather than truncating into some
	// other owner's identity id.
	overflowID := deleteOIDCIdentity(t, fixture, "99999999999999999999999", linkFixturePassword, true)
	defer func() { _ = overflowID.Body.Close() }()
	if overflowID.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for an id beyond the uint range, got %d", overflowID.StatusCode)
	}

	if fixture.oidcStub.unlinkCalls != 0 {
		t.Fatalf("expected the service never to be asked past a refused gate, got %d calls", fixture.oidcStub.unlinkCalls)
	}
}

// TestOIDCIdentityUnlinkActsForTheSessionOwnerAndReissuesTheSession is the
// positive anchor: the service is asked for the SESSION's account with the
// path's id, and this device is re-issued a session at the bumped version.
func TestOIDCIdentityUnlinkActsForTheSessionOwnerAndReissuesTheSession(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-unlink-success@example.com")
	giveLinkFixtureAPassword(t, fixture)
	identityID := strconv.FormatUint(uint64(fixture.identity.ID), 10)

	response := deleteOIDCIdentity(t, fixture, identityID, linkFixturePassword, true)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", response.StatusCode, mustReadBodyString(t, response.Body))
	}
	if fixture.oidcStub.lastUnlinkUserID != fixture.user.ID || fixture.oidcStub.lastUnlinkIdentityID != fixture.identity.ID {
		t.Fatalf("expected unlink of identity %d for user %d, got identity %d for user %d",
			fixture.identity.ID, fixture.user.ID, fixture.oidcStub.lastUnlinkIdentityID, fixture.oidcStub.lastUnlinkUserID)
	}
	if reissued := responseCookie(response.Cookies(), secureWireName(t, authCookieName)); reissued == nil || strings.TrimSpace(reissued.Value) == "" {
		t.Fatal("expected the unlink to re-issue this device's auth cookie")
	}
}

// TestOIDCIdentityUnlinkMapsServiceRefusals pins the two owner-facing
// refusals: another owner's (or a missing) id is a 404 with no oracle, and
// removing the last way in is refused with the local-password key.
func TestOIDCIdentityUnlinkMapsServiceRefusals(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		err        error
		wantStatus int
	}{
		"not the owner's identity": {err: services.ErrOIDCIdentityNotFound, wantStatus: http.StatusNotFound},
		"last sign-in method":      {err: services.ErrOIDCUnlinkLastSignIn, wantStatus: http.StatusForbidden},
		// mapOIDCIdentityUnlinkError's default arm: an error UnlinkIdentity
		// never documents (a storage fault, say) collapses into the generic
		// SSO-unavailable spec rather than leaking service internals.
		"unmapped service failure": {err: errors.New("oidc store unavailable"), wantStatus: http.StatusServiceUnavailable},
	} {
		fixture := newOIDCStepupFixture(t, "settings-oidc-unlink-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
		giveLinkFixtureAPassword(t, fixture)
		fixture.oidcStub.unlinkErr = tc.err

		response := deleteOIDCIdentity(t, fixture, "4242", linkFixturePassword, true)
		_ = response.Body.Close()
		if response.StatusCode != tc.wantStatus {
			t.Fatalf("%s: expected %d, got %d", name, tc.wantStatus, response.StatusCode)
		}
		if cookie := responseCookie(response.Cookies(), secureWireName(t, authCookieName)); cookie != nil && cookie.Value != "" {
			t.Fatalf("%s: a refused unlink must not re-issue a session", name)
		}
	}
}

// TestOIDCIdentityUnlinkRefusesWhenOIDCIsDisabled covers the branch
// UnlinkOIDCIdentity takes before it ever parses the id or asks for the
// account password: a provider that is not configured refuses immediately,
// the same posture StartOIDCIdentityLinkStepup takes
// (TestOIDCIdentityLinkStepupStartRefusesWhenOIDCIsDisabled).
func TestOIDCIdentityUnlinkRefusesWhenOIDCIsDisabled(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-unlink-disabled@example.com")
	fixture.oidcStub.enabled = false

	response := deleteOIDCIdentity(t, fixture, "1", linkFixturePassword, true)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected %d when the provider is disabled, got %d", http.StatusServiceUnavailable, response.StatusCode)
	}
	if fixture.oidcStub.unlinkCalls != 0 {
		t.Fatal("expected the service never to be asked when OIDC is disabled")
	}
}

// deleteOIDCIdentityWithFormat is deleteOIDCIdentity with the response format
// under the caller's control, for the two success arms a JSON caller never
// exercises: the HTMX redirect and the plain browser redirect.
func deleteOIDCIdentityWithFormat(t *testing.T, fixture *oidcStepupFixture, identityID, password, accept string, htmx bool) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{"csrf_token": {csrfToken}, "password": {password}}
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/users/current/oidc/identities/"+identityID, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", accept)
	if htmx {
		request.Header.Set("HX-Request", "true")
	}
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	return mustAppResponse(t, fixture.app, request)
}

// TestOIDCIdentityUnlinkHTMXSuccessRedirectsViaHXRedirect and
// TestOIDCIdentityUnlinkBrowserSuccessRedirectsToSettings are the two success
// arms TestOIDCIdentityUnlinkActsForTheSessionOwnerAndReissuesTheSession never
// reaches: that anchor always asks for JSON, so acceptsJSON(c) answers first
// and short-circuits both.
func TestOIDCIdentityUnlinkHTMXSuccessRedirectsViaHXRedirect(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-unlink-htmx@example.com")
	giveLinkFixtureAPassword(t, fixture)
	identityID := strconv.FormatUint(uint64(fixture.identity.ID), 10)

	response := deleteOIDCIdentityWithFormat(t, fixture, identityID, linkFixturePassword, "text/html", true)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with HX-Redirect on an HTMX unlink, got %d", response.StatusCode)
	}
	if redirect := response.Header.Get("HX-Redirect"); redirect != "/settings" {
		t.Fatalf("expected HX-Redirect /settings, got %q", redirect)
	}
	flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		t.Fatal("expected a success flash cookie on the HTMX unlink")
	}
}

func TestOIDCIdentityUnlinkBrowserSuccessRedirectsToSettings(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-unlink-browser@example.com")
	giveLinkFixtureAPassword(t, fixture)
	identityID := strconv.FormatUint(uint64(fixture.identity.ID), 10)

	response := deleteOIDCIdentityWithFormat(t, fixture, identityID, linkFixturePassword, "text/html", false)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect for a plain browser unlink, got %d", response.StatusCode)
	}
	if location := response.Header.Get("Location"); location != "/settings" {
		t.Fatalf("expected redirect to /settings, got %q", location)
	}
	flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		t.Fatal("expected a success flash cookie on the plain unlink")
	}
}

// TestOIDCIdentityUnlinkReissueFailureIsReportedAsARefusal pins the same seam
// TestApplyClearDataReportsARefusedSessionReissueToItsCaller pins for
// clear-data: reissueSessionAfterIdentityChange's !ok branch has to reach the
// caller as a refusal, not be swallowed into the success response the unlink
// already wrote up to that point.
//
// The refusal is provoked the same way, with a role
// reissueSessionAfterIdentityChange's own fresh FindByID will refuse but that
// no registered route can carry into the handler in the first place
// (AuthRequired resolves the same role first and would refuse the request
// before UnlinkOIDCIdentity ever runs). The probe therefore injects the
// session user directly via Locals — the same seam UnlinkOIDCIdentity reads
// through currentUser — instead of going through AuthRequired.
func TestOIDCIdentityUnlinkReissueFailureIsReportedAsARefusal(t *testing.T) {
	t.Parallel()

	// The cookie is already cleared by the time the refusal is answered, so
	// every page-bound format lands on /login; JSON keeps the mapped envelope.
	for _, testCase := range []struct {
		name   string
		accept string
		htmx   bool
	}{
		{name: "json", accept: "application/json"},
		{name: "htmx", accept: "text/html", htmx: true},
		{name: "html", accept: "text/html"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			response, stub, userID := probeRefusedUnlinkReissue(t, testCase.name, testCase.accept, testCase.htmx)
			defer func() { _ = response.Body.Close() }()

			// authIdentityChangeAppliedSignInAgainErrorSpec, not
			// authWebSignInUnavailableErrorSpec (refreshCurrentSession's own
			// internal spec): the unlink already committed before the reissue was
			// asked, so "failed to create session" would tell the owner nothing
			// happened, which is false. See reissueSessionAfterIdentityChange.
			wantSpec := authIdentityChangeAppliedSignInAgainErrorSpec()
			if testCase.accept == "application/json" {
				if response.StatusCode != wantSpec.Status {
					t.Fatalf("expected the refused reissue's status %d, got %d: %s", wantSpec.Status, response.StatusCode, mustReadBodyString(t, response.Body))
				}
				if body := mustReadBodyString(t, response.Body); !strings.Contains(body, wantSpec.Key) {
					t.Fatalf("expected the refused-reissue key %q in the body, got %q", wantSpec.Key, body)
				}
			} else {
				assertSignedOutRefusal(t, response, wantSpec.Key, testCase.htmx, true)
			}
			// Anti-vacuity: the unlink itself ran before the reissue was asked, so
			// a refusal above can only have come from the reissue and not from the
			// service call being skipped.
			if stub.unlinkCalls != 1 || stub.lastUnlinkUserID != userID {
				t.Fatalf("expected UnlinkIdentity to have run for user %d before the reissue, got %d calls for user %d", userID, stub.unlinkCalls, stub.lastUnlinkUserID)
			}
		})
	}
}

// probeRefusedUnlinkReissue runs UnlinkOIDCIdentity for a "partner" row in the
// given format and returns the response, the stub it called, and the row's id.
func probeRefusedUnlinkReissue(t *testing.T, slug, accept string, htmx bool) (*http.Response, *stubOIDCWorkflowService, uint) {
	t.Helper()

	stub := newStubOIDCWorkflowService(true)
	// newSettingsMutationStepupApp's own app ends in a catch-all
	// app.Use(handler.NotFound) registered after every production route, so a
	// route added to it here — after the helper returns — would never be
	// reached; the catch-all answers first. The probe therefore takes only the
	// handler and database from the fixture and mounts its single route on a
	// bare app of its own, the same split probeApplyClearData uses.
	_, database, handler := newSettingsMutationStepupApp(t, stub)
	app := fiber.New()

	password := "StrongPass1"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash probe password: %v", err)
	}
	user := models.User{
		Email:            "oidc-unlink-reissue-refused-" + slug + "@example.com",
		LocalAuthEnabled: true,
		PasswordHash:     string(hash),
		// The one non-owner value the users table's CHECK constraint still
		// accepts, which is what makes reissueSessionAfterIdentityChange's
		// role gate reachable from a row a test can create, the same
		// technique TestApplyClearDataReportsARefusedSessionReissueToItsCaller
		// uses.
		Role:                "partner",
		OnboardingCompleted: true,
		AuthSessionVersion:  1,
		CycleLength:         28,
		PeriodLength:        5,
		AutoPeriodFill:      true,
		CreatedAt:           time.Now().UTC(),
	}
	if err := database.Create(&user).Error; err != nil {
		t.Fatalf("create the probe account: %v", err)
	}

	app.Delete("/__probe/oidc-unlink/:id", func(c fiber.Ctx) error {
		c.Locals(contextUserKey, &user)
		return handler.UnlinkOIDCIdentity(c)
	})

	form := url.Values{"password": {password}}
	request := httptest.NewRequest(http.MethodDelete, "/__probe/oidc-unlink/1", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", accept)
	if htmx {
		request.Header.Set("HX-Request", "true")
	}
	return mustAppResponse(t, app, request), stub, user.ID
}

// TestOIDCIdentityLinkStepupReissueFailureIsReportedAsARefusal is the
// identity-link counterpart above: reissueSessionAfterIdentityChange's !ok
// branch inside completeOIDCIdentityLinkStepup must redirect the refusal, not
// the success the flash cookie would otherwise carry.
//
// completeOIDCIdentityLinkStepup re-resolves the session from the real auth
// cookie (authenticateRequest) before it ever asks the service to confirm the
// link, and the reissue's own FindByID re-resolves the same row again
// afterward. A role flip made before the call would already fail that FIRST
// read, so the Locals-injection probe the unlink test above uses cannot reach
// this arm. Instead the stub's afterIdentityLinkConfirm hook flips the row's
// role in the gap between the two reads: the account passes the first read as
// an owner and only becomes unsupported for the second one, which is exactly
// the reissue failure this test exists to pin.
func TestOIDCIdentityLinkStepupReissueFailureIsReportedAsARefusal(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-reissue-failure@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{
		Issuer:  "https://id.example.com",
		Subject: "reissue-failure-subject",
	}
	linkMovesSessionVersion(t, fixture)
	fixture.oidcStub.afterIdentityLinkConfirm = func() {
		if err := fixture.database.Model(&models.User{}).Where("id = ?", fixture.user.ID).Update("role", "partner").Error; err != nil {
			t.Fatalf("flip the fixture role to provoke a refused reissue: %v", err)
		}
	}

	callbackResponse := confirmOIDCIdentityLinkThroughStepup(t, fixture)

	// Anti-vacuity: the link itself completed before the reissue ran, so a
	// refusal below can only have come from the reissue and not from
	// ConfirmAndLinkIdentity never being asked. The stub writes no identity, so
	// this is "the identity row is present after the link" for a fake service.
	if fixture.oidcStub.lastConfirmLinkUserID != fixture.user.ID {
		t.Fatalf("expected the link to have been confirmed before the reissue ran, got user id %d", fixture.oidcStub.lastConfirmLinkUserID)
	}
	// Not redirectSettingsRefusal: completeOIDCIdentityLinkStepup's reissue
	// failure arm has already cleared the auth cookie, so it flashes AuthError
	// and lands on /login directly rather than /settings, which would bounce
	// there anyway and lose the flash. See redirectSignedOutRefusal.
	if callbackResponse.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected the refused reissue to redirect, got %d", callbackResponse.StatusCode)
	}
	if location := callbackResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected the refused reissue to land on /login, got %q", location)
	}
	flashCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		t.Fatal("expected a flash cookie carrying the refused reissue")
	}
	// authIdentityChangeAppliedSignInAgainErrorSpec, not
	// authWebSignInUnavailableErrorSpec: the link already committed, so the
	// generic session-create refusal would tell the owner nothing happened,
	// which is false.
	wantKey := authIdentityChangeAppliedSignInAgainErrorSpec().Key
	payload := decodeFlashCookieForTest(t, flashCookie.Value)
	if payload.AuthError != wantKey {
		t.Fatalf("expected the refused-reissue key %q on the auth flash channel (the one /login reads), got AuthError=%q SettingsError=%q", wantKey, payload.AuthError, payload.SettingsError)
	}
}

// TestOIDCIdentityLinkStepupVersionRaceDuringReissueIsReportedAsARefusal is
// TestOIDCIdentityLinkStepupReissueFailureIsReportedAsARefusal's sibling for
// reissueSessionAfterIdentityChange's OTHER failure arm: not refreshCurrentSession
// refusing the re-mint, but the version-mismatch branch, where a second write
// moves auth_session_version again between the link's commit and this reload.
// The stub's afterIdentityLinkConfirm hook lands the race in that exact gap,
// the same technique the sibling test uses for its own gap.
func TestOIDCIdentityLinkStepupVersionRaceDuringReissueIsReportedAsARefusal(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-version-race@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{
		Issuer:  "https://id.example.com",
		Subject: "version-race-subject",
	}
	linkMovesSessionVersion(t, fixture)
	fixture.oidcStub.afterIdentityLinkConfirm = func() {
		// A concurrent write (another device signing out everywhere, a second
		// posture change) bumps the version again right after the link
		// committed but before reissueSessionAfterIdentityChange's reload sees
		// it — the pre-existing revocation has to win over this device's link.
		if err := fixture.database.Model(&models.User{}).
			Where("id = ?", fixture.user.ID).
			UpdateColumn("auth_session_version", fixture.user.AuthSessionVersion+2).Error; err != nil {
			t.Fatalf("bump the fixture's version to provoke the race: %v", err)
		}
	}

	callbackResponse := confirmOIDCIdentityLinkThroughStepup(t, fixture)

	// Anti-vacuity: the link itself completed before the race was provoked, so
	// the refusal below can only have come from the version-mismatch arm.
	if fixture.oidcStub.lastConfirmLinkUserID != fixture.user.ID {
		t.Fatalf("expected the link to have been confirmed before the race ran, got user id %d", fixture.oidcStub.lastConfirmLinkUserID)
	}
	if callbackResponse.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected the refused reissue to redirect, got %d", callbackResponse.StatusCode)
	}
	if location := callbackResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected the version-race refusal to land on /login, got %q", location)
	}
	flashCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		t.Fatal("expected a flash cookie carrying the version-race refusal")
	}
	wantKey := authIdentityChangeAppliedSignInAgainErrorSpec().Key
	payload := decodeFlashCookieForTest(t, flashCookie.Value)
	if payload.AuthError != wantKey {
		t.Fatalf("expected the refused-reissue key %q on the auth flash channel, got AuthError=%q SettingsError=%q", wantKey, payload.AuthError, payload.SettingsError)
	}
	// The session must not survive the race: this device's own cookie was
	// cleared by refuseSessionRevokedDuring, exactly as for every other
	// sign-out-everywhere event it answers.
	authCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, authCookieName))
	if authCookie == nil || strings.TrimSpace(authCookie.Value) != "" {
		t.Fatalf("expected the auth cookie to be cleared after the version race, got %v", authCookie)
	}
}

// TestSettingsPageRefusesWhenListingLinkedIdentitiesFails pins
// buildSettingsViewData's OIDC branch: a ListLinkedIdentities failure (a
// storage fault, unlike every other arm in this file which refuses a
// request rather than a page load) must surface as the page's own load
// failure rather than a half-built page that silently drops the
// linked-identities list.
func TestSettingsPageRefusesWhenListingLinkedIdentitiesFails(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-list-failure@example.com")
	fixture.oidcStub.enabled = true
	fixture.oidcStub.listLinkedErr = errors.New("oidc identity store unavailable")

	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", fixture.authCookie)
	response := mustAppResponse(t, fixture.app, request)
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected the settings page to refuse when listing linked identities fails, got %d", response.StatusCode)
	}
}
