package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// Test fixture for the OIDC step-up "enable local password" flow.
//
// We assemble the app with cookieSecure=true (required by the stepup cookie's
// SameSite=None;Secure attributes), drop in a stubOIDCWorkflowService whose
// reauth result we control, create an OIDC-only owner, and link the OIDC
// identity to that owner so ValidateReauthExchange's identity-binding check
// has a row to match.
type oidcStepupFixture struct {
	app           *fiber.App
	database      *gorm.DB
	user          models.User
	identity      models.OIDCIdentity
	authCookie    string
	oidcStub      *stubOIDCWorkflowService
	cookieSecure  bool
	stepupIssuer  string
	stepupSubject string
}

func newOIDCStepupFixture(t *testing.T, email string) *oidcStepupFixture {
	t.Helper()
	return newOIDCStepupFixtureWithAudit(t, email, false)
}

// newOIDCStepupFixtureWithAudit builds the same fixture with the audit stream
// switchable, so an attribution regression can read the security-event lines
// the step-up callbacks emit.
func newOIDCStepupFixtureWithAudit(t *testing.T, email string, auditLogEnabled bool) *oidcStepupFixture {
	t.Helper()
	return newOIDCStepupFixtureWithOptions(t, email, onboardingTestAppOptions{auditLogEnabled: auditLogEnabled}, nil)
}

// newOIDCStepupFixtureWithOptions builds the fixture on top of options. When
// wrap is set, the app gets the service it returns in place of the stub, so a
// race regression can route a workflow method through the real service while
// the stub keeps recording the step-up start the callback helpers read back.
func newOIDCStepupFixtureWithOptions(t *testing.T, email string, options onboardingTestAppOptions, wrap func(*stubOIDCWorkflowService) OIDCWorkflowService) *oidcStepupFixture {
	t.Helper()

	stub := newStubOIDCWorkflowService(true)
	stub.localPublicAuthEnabled = true
	stub.reauthURL = "https://id.example.com/authorize?prompt=login"

	options.enableCSRF = true
	options.cookieSecure = true
	options.oidcService = stub
	if wrap != nil {
		options.oidcService = wrap(stub)
	}
	app, database := newOnboardingTestAppWithOptions(t, options)

	user := models.User{
		Email:               strings.ToLower(strings.TrimSpace(email)),
		LocalAuthEnabled:    false,
		Role:                models.RoleOwner,
		OnboardingCompleted: true,
		AuthSessionVersion:  1,
		CycleLength:         28,
		PeriodLength:        5,
		AutoPeriodFill:      true,
		CreatedAt:           time.Now().UTC(),
	}
	if err := database.Create(&user).Error; err != nil {
		t.Fatalf("create oidc-only user: %v", err)
	}

	issuer := "https://id.example.com"
	subject := "stepup-test-" + strings.TrimSuffix(email, "@example.com")
	identity := models.OIDCIdentity{
		UserID:    user.ID,
		Issuer:    issuer,
		Subject:   subject,
		CreatedAt: time.Now().UTC(),
	}
	if err := database.Create(&identity).Error; err != nil {
		t.Fatalf("link oidc identity: %v", err)
	}

	return &oidcStepupFixture{
		app:           app,
		database:      database,
		user:          user,
		identity:      identity,
		authCookie:    issueAuthCookieForUserNamed(t, user, secureWireName(t, authCookieName)),
		oidcStub:      stub,
		cookieSecure:  true,
		stepupIssuer:  issuer,
		stepupSubject: subject,
	}
}

func (fixture *oidcStepupFixture) settingsCSRF(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	return loadSettingsCSRFContextNamed(t, fixture.app, fixture.authCookie, CSRFCookieWireName(fixture.cookieSecure))
}

func (fixture *oidcStepupFixture) postStart(t *testing.T, newPassword, confirmPassword string) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{
		"new_password":     {newPassword},
		"confirm_password": {confirmPassword},
		"csrf_token":       {csrfToken},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/password/step-up", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	return mustAppResponse(t, fixture.app, request)
}

// readStepupCookie extracts the stepup cookie from a start response and
// returns the "name=value" pair usable in a follow-up Cookie header.
func readStepupCookie(t *testing.T, response *http.Response) string {
	t.Helper()
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, oidcStepupCookieName) && c.Value != "" {
			return withOIDCBinder(t, response, c.Name+"="+c.Value)
		}
	}
	t.Fatal("expected ovumcy_oidc_stepup cookie in start response")
	return ""
}

func decodeStepupRedirectJSON(t *testing.T, body []byte) string {
	t.Helper()
	payload := map[string]any{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode start response JSON: %v", err)
	}
	if ok, _ := payload["ok"].(bool); !ok {
		t.Fatalf("expected ok=true, got %#v", payload)
	}
	target, _ := payload["redirect_url"].(string)
	if target == "" {
		t.Fatalf("expected redirect_url in start response, got %#v", payload)
	}
	return target
}

func extractStepupCallbackState(t *testing.T, fixture *oidcStepupFixture) string {
	t.Helper()
	// We only need the State value that the stub recorded — the cookie is
	// opaque to the test code but the stub captured the same string the
	// handler put inside the sealed cookie.
	if fixture.oidcStub.lastReauthState == "" {
		t.Fatal("expected stub to have recorded a reauth state")
	}
	return fixture.oidcStub.lastReauthState
}

func postOIDCStepupCallback(t *testing.T, fixture *oidcStepupFixture, stepupCookieHeader, state, code string) *http.Response {
	t.Helper()
	form := url.Values{
		"state": {state},
		"code":  {code},
	}
	request := httptest.NewRequest(http.MethodPost, "/auth/oidc/callback", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, stepupCookieHeader))
	return mustAppResponse(t, fixture.app, request)
}

func TestOIDCStartLocalPasswordSetupIssuesRedirectAndStepupCookie(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-stepup-start@example.com")

	response := fixture.postStart(t, "EvenStronger2", "EvenStronger2")
	defer func() { _ = response.Body.Close() }()

	assertStatusCode(t, response, http.StatusOK)
	body := mustReadBodyString(t, response.Body)
	target := decodeStepupRedirectJSON(t, []byte(body))
	if target != fixture.oidcStub.reauthURL {
		t.Fatalf("expected redirect_url %q, got %q", fixture.oidcStub.reauthURL, target)
	}
	_ = readStepupCookie(t, response)

	// Stub recorded the state/nonce/verifier the handler passed into StartReauth.
	if fixture.oidcStub.lastReauthState == "" {
		t.Fatal("expected stub to capture stepup state")
	}
	if fixture.oidcStub.lastReauthNonce == "" {
		t.Fatal("expected stub to capture stepup nonce")
	}
	if fixture.oidcStub.lastReauthVerifier == "" {
		t.Fatal("expected stub to capture stepup pkce verifier")
	}

	// Nothing must be written to the DB yet — finalize only happens on a
	// successful callback.
	var persisted models.User
	if err := fixture.database.First(&persisted, fixture.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if persisted.LocalAuthEnabled {
		t.Fatal("local auth must not flip on at the start step")
	}
	if strings.TrimSpace(persisted.PasswordHash) != "" {
		t.Fatal("password hash must not be persisted before reauth completes")
	}
}

// A real browser submits the local-password step-up form as an ordinary HTML
// form POST (Accept: text/html), not via fetch. The settings page CSP pins
// form-action to 'self', and Chromium enforces that across the whole redirect
// chain of a form navigation — so answering the submit with a 303 to the
// cross-origin provider authorize endpoint aborts client-side
// (net::ERR_ABORTED, reproduced in the oidc_only e2e lane). The browser path
// must instead return a same-origin 200 interstitial whose meta-refresh
// performs the cross-origin hop, keeping it out of the form submission.
func TestOIDCStartLocalPasswordSetupBrowserPathReturnsSameOriginInterstitial(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-stepup-browser@example.com")

	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	form := url.Values{
		"new_password":     {"EvenStronger2"},
		"confirm_password": {"EvenStronger2"},
		"csrf_token":       {csrfToken},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/password/step-up", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "text/html,application/xhtml+xml")
	request.Header.Set("Cookie", settingsCookieHeader(fixture.authCookie, csrfCookie))
	bindDayWriteForTest(t, request, fixture.user.ID)
	response := mustAppResponse(t, fixture.app, request)
	defer func() { _ = response.Body.Close() }()

	assertStatusCode(t, response, http.StatusOK)
	if location := response.Header.Get("Location"); location != "" {
		t.Fatalf("browser step-up path must not emit a redirect the form navigation would follow; got Location %q", location)
	}
	if ct := response.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected an html interstitial, got content-type %q", ct)
	}
	body := mustReadBodyString(t, response.Body)
	if !strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatalf("expected a meta-refresh interstitial, got %q", body)
	}
	if !strings.Contains(body, fixture.oidcStub.reauthURL) {
		t.Fatalf("expected the interstitial to target the provider authorize URL %q, got %q", fixture.oidcStub.reauthURL, body)
	}
	// The sealed step-up cookie must still ride along so the callback can finalize.
	_ = readStepupCookie(t, response)
}

func TestOIDCStartLocalPasswordSetupRejectsWeakPassword(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-stepup-weak@example.com")
	response := fixture.postStart(t, "short", "short")
	defer func() { _ = response.Body.Close() }()

	assertStatusCode(t, response, http.StatusBadRequest)
	if got := readAPIError(t, response.Body); got != "weak password" {
		t.Fatalf("expected error %q, got %q", "weak password", got)
	}
	if fixture.oidcStub.lastReauthState != "" {
		t.Fatal("must not initiate reauth when password validation fails")
	}
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, oidcStepupCookieName) && c.Value != "" {
			t.Fatal("must not issue stepup cookie when password validation fails")
		}
	}
}

func TestOIDCCompleteLocalPasswordSetupFinalizesOnFreshReauth(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-stepup-complete@example.com")
	fixture.oidcStub.reauthErr = nil

	startResponse := fixture.postStart(t, "EvenStronger2", "EvenStronger2")
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	callbackResponse := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
	defer func() { _ = callbackResponse.Body.Close() }()

	if callbackResponse.StatusCode != http.StatusOK && callbackResponse.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 200/303 after fresh reauth, got %d", callbackResponse.StatusCode)
	}
	if fixture.oidcStub.lastReauthUserID != fixture.user.ID {
		t.Fatalf("expected ValidateReauthExchange to be called with user %d, got %d", fixture.user.ID, fixture.oidcStub.lastReauthUserID)
	}
	fixture.oidcStub.assertReauthExchangeMatchesStart(t, "callback-code")

	var persisted models.User
	if err := fixture.database.First(&persisted, fixture.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if !persisted.LocalAuthEnabled {
		t.Fatal("expected local auth to be enabled after successful reauth")
	}
	if strings.TrimSpace(persisted.PasswordHash) == "" {
		t.Fatal("expected stored password hash after successful reauth")
	}
	if strings.TrimSpace(persisted.RecoveryCodeHash) == "" {
		t.Fatal("expected stored recovery code hash after successful reauth")
	}
}

func TestOIDCCompleteLocalPasswordSetupRejectsStaleReauth(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-stepup-stale@example.com")
	fixture.oidcStub.reauthErr = services.ErrOIDCReauthStale

	startResponse := fixture.postStart(t, "EvenStronger2", "EvenStronger2")
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	callbackResponse := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
	defer func() { _ = callbackResponse.Body.Close() }()

	if callbackResponse.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected redirect after stale reauth, got %d", callbackResponse.StatusCode)
	}
	if location := callbackResponse.Header.Get("Location"); location != "/settings" {
		t.Fatalf("expected redirect to /settings, got %q", location)
	}

	var persisted models.User
	if err := fixture.database.First(&persisted, fixture.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if persisted.LocalAuthEnabled {
		t.Fatal("stale reauth must not enable local auth")
	}
}

func TestOIDCCompleteLocalPasswordSetupRejectsIdentityMismatch(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-stepup-mismatch@example.com")
	fixture.oidcStub.reauthErr = services.ErrOIDCReauthIdentityMismatch

	startResponse := fixture.postStart(t, "EvenStronger2", "EvenStronger2")
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	callbackResponse := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
	defer func() { _ = callbackResponse.Body.Close() }()

	if callbackResponse.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected redirect after identity mismatch, got %d", callbackResponse.StatusCode)
	}

	var persisted models.User
	if err := fixture.database.First(&persisted, fixture.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if persisted.LocalAuthEnabled {
		t.Fatal("identity-mismatch reauth must not enable local auth")
	}
}

// TestOIDCCompleteLocalPasswordSetupHandsTheRevealOverSameOrigin covers the far
// end of the flow the tests above walk: the enrollment ends at the
// recovery-code reveal, and that reveal spends the account's one-time mark, so
// it is guarded on Fetch Metadata — only a same-origin initiator may claim it
// (TestRecoveryCodeRevealRefusesAForeignRequestWithoutSpendingTheMark pins the
// refusal). Sec-Fetch-Site describes the whole redirect CHAIN, and the callback
// this flow finishes on is a cross-site POST the provider makes, so a 303 from
// here reached /recovery-code still labelled off-origin: the guard refused, the
// owner was sent to her dashboard, and the code she had just minted was gone
// with no way back to it. The lane that caught it is opt-in and skipped in
// default CI, which is why the refusal survived a green pipeline.
//
// The fix is a same-origin document, not an exemption — the interstitial's own
// navigation is initiated by this origin, so the label the guard reads becomes
// true rather than excused, and an attacker's page still cannot produce one.
// What this test pins is the shape that makes that possible: the callback must
// not hand the browser a redirect it would follow while the chain is still
// off-origin.
func TestOIDCCompleteLocalPasswordSetupHandsTheRevealOverSameOrigin(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-stepup-reveal-handoff@example.com")
	fixture.oidcStub.reauthErr = nil

	startResponse := fixture.postStart(t, "EvenStronger2", "EvenStronger2")
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	// The provider's form_post lands here as a cross-site top-level navigation.
	// The callback handler reads no Fetch Metadata itself, so these headers do
	// not decide the assertions below — they state the condition the assertions
	// are only meaningful under, which is the one the live lane reproduced.
	form := url.Values{"state": {state}, "code": {"callback-code"}}
	request := httptest.NewRequest(http.MethodPost, "/auth/oidc/callback", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "text/html,application/xhtml+xml")
	request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, stepupCookie))
	crossSiteNavigation.applyTo(request)

	bounceResponse := mustAppResponse(t, fixture.app, request)
	defer func() { _ = bounceResponse.Body.Close() }()

	// A cross-site callback completes nothing: SameSite=Lax withholds the
	// session cookie from it, so the step-up hands over to a same-origin
	// document first. All it may carry here is the sealed continuation — no
	// reveal, no re-minted session, and no redirect into a guarded route
	// (which would still be labelled cross-site when it arrived).
	assertStatusCode(t, bounceResponse, http.StatusOK)
	if location := bounceResponse.Header.Get("Location"); location != "" {
		t.Fatalf("the bounce must hand over through a document, not a redirect; got Location %q", location)
	}
	if handoff := mustReadBodyString(t, bounceResponse.Body); !strings.Contains(handoff, oidcCallbackContinuePath) {
		t.Fatalf("expected the hand-off document to navigate to %s, got %q", oidcCallbackContinuePath, handoff)
	}
	if reveal := responseCookie(bounceResponse.Cookies(), secureWireName(t, recoveryCodeCookieName)); reveal != nil && strings.TrimSpace(reveal.Value) != "" {
		t.Fatal("the bounce must not mint the reveal before the owner's session has been identified")
	}
	continuationCookie := responseCookie(bounceResponse.Cookies(), secureWireName(t, oidcStepupContinuationCookieName))
	if continuationCookie == nil || strings.TrimSpace(continuationCookie.Value) == "" {
		t.Fatal("expected the cross-site callback to seal a step-up continuation")
	}

	// The continue leg is the navigation that hand-off document starts, so it
	// is same-origin — which is what lets the route carry the first-party
	// guard and still admit the owner's own return.
	continueRequest := httptest.NewRequest(http.MethodGet, oidcCallbackContinuePath, nil)
	continueRequest.Header.Set("Accept", "text/html,application/xhtml+xml")
	continueRequest.Header.Set("Cookie", withOIDCBinder(t, startResponse, joinCookieHeader(fixture.authCookie, cookiePair(continuationCookie))))
	sameOriginNavigation.applyTo(continueRequest)

	callbackResponse := mustAppResponse(t, fixture.app, continueRequest)
	defer func() { _ = callbackResponse.Body.Close() }()

	assertStatusCode(t, callbackResponse, http.StatusOK)
	if location := callbackResponse.Header.Get("Location"); location != "" {
		t.Fatalf("the completion must not redirect into the guarded reveal from an off-origin chain; got Location %q", location)
	}
	if contentType := callbackResponse.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
		t.Fatalf("expected a same-origin html handoff, got content-type %q", contentType)
	}
	body := mustReadBodyString(t, callbackResponse.Body)
	if !strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatalf("expected a meta-refresh handoff, got %q", body)
	}
	if !strings.Contains(body, "/recovery-code") {
		t.Fatalf("expected the handoff to target the reveal surface, got %q", body)
	}

	// The reveal itself still has to ride the response, and the session with it:
	// finalizing bumps AuthSessionVersion, so the handoff navigation carries the
	// re-minted auth cookie or lands on /login instead.
	revealCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, recoveryCodeCookieName))
	if revealCookie == nil || strings.TrimSpace(revealCookie.Value) == "" {
		t.Fatal("expected the callback to seal the one-time reveal cookie")
	}
	authCookie := responseCookie(callbackResponse.Cookies(), secureWireName(t, authCookieName))
	if authCookie == nil || strings.TrimSpace(authCookie.Value) == "" {
		t.Fatal("expected the callback to re-mint the auth cookie the handoff navigation carries")
	}

	// And the navigation the handoff produces — same-origin, because this
	// origin's own document started it — reveals the code. This half is a
	// completeness check on the handoff, not the regression: the request is
	// hand-built here, so only the shape asserted above separates the fixed
	// callback from the broken one.
	revealed := recoveryCodePageWithHeaders(
		t,
		fixture.app,
		joinCookieHeader(cookiePair(authCookie), cookiePair(revealCookie)),
		sameOriginNavigation,
	)
	defer func() { _ = revealed.Body.Close() }()
	assertStatusCode(t, revealed, http.StatusOK)
	if page := mustReadBodyString(t, revealed.Body); !strings.Contains(page, "OVUM-") {
		t.Fatal("expected the owner's freshly minted recovery code to be revealed")
	}
}
