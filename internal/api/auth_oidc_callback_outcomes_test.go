package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// The provider returns every sign-in and every Settings confirmation to one
// address. The tables below drive each way that request can end and compare the
// whole of what it leaves behind: the answer, every cookie it writes or
// retracts, every log line, the exchange it spent and the rows it stored.
//
// Three arms have no row, because no request and no seam reaches them: a
// pending or reset cookie that cannot be sealed, and a random source that fails.

const (
	oidcCallbackTestBinder = "callback-outcomes-binder"
	oidcCallbackTestCode   = "provider-code"
	oidcCallbackOwnerEmail = "callback-owner@example.com"
)

// oidcCallbackOutcome is what one request to the callback left behind.
type oidcCallbackOutcome struct {
	// answer is the status and the place the browser goes next.
	answer string
	// cookies is every Set-Cookie of the answer, sorted, with what a sealed one
	// says to the next page.
	cookies []string
	// log is every line the request wrote, with the account reference of the
	// fixture's owner spelled "owner".
	log []string
	// exchanged names the exchange the callback made with the provider, "" when
	// it made none.
	exchanged string
	// sessions and logoutStates are the rows the request added.
	sessions     int64
	logoutStates int64
}

func (outcome oidcCallbackOutcome) String() string {
	return fmt.Sprintf("answer: %s\ncookies:\n  %s\nlog:\n  %s\nexchanged: %q\nsessions: %+d, logout states: %+d",
		outcome.answer, strings.Join(outcome.cookies, "\n  "), strings.Join(outcome.log, "\n  "),
		outcome.exchanged, outcome.sessions, outcome.logoutStates)
}

// oidcCallbackRequest is the browser's side of one case. Its zero value is a
// request with no flow cookie, a state nobody sealed, and a code.
type oidcCallbackRequest struct {
	// signIn and stepup are the flow cookies presented: "" for none, "live" or
	// "expired" for a sign-in, a purpose of stepupSeamPurposes for a step-up,
	// with an "expired " prefix for one past its bound.
	signIn string
	stepup string
	// answers names the flow whose state the callback carries: "sign-in",
	// "step-up", or "" for a state that belongs to neither.
	answers       string
	providerError bool
	noCode        bool
	crossSite     bool
	signedIn      bool
}

type oidcCallbackCase struct {
	name    string
	request oidcCallbackRequest
	arrange func(t *testing.T, rig *oidcCallbackRig)
	want    oidcCallbackOutcome
}

// oidcCallbackRig is one app shared by every case of a table. Each case resets
// the stubbed provider and the session fault, and counts rows as a difference.
type oidcCallbackRig struct {
	app          *fiber.App
	database     *gorm.DB
	stub         *stubOIDCWorkflowService
	mode         security.OIDCResponseMode
	sessionFault error
	owner        models.User
}

func newOIDCCallbackRig(t *testing.T, mode security.OIDCResponseMode) *oidcCallbackRig {
	t.Helper()

	rig := &oidcCallbackRig{stub: newStubOIDCWorkflowService(true), mode: mode}
	rig.stub.responseMode = mode
	rig.app, rig.database = newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
		cookieSecure:         true,
		auditLogEnabled:      true,
		oidcService:          rig.stub,
		sessionIssuanceFault: func() error { return rig.sessionFault },
	})
	rig.owner = createOnboardingTestUser(t, rig.database, oidcCallbackOwnerEmail, "StrongPass1", true)
	return rig
}

// signsIn makes the stubbed exchange resolve to the owner, as changed by edit.
func (rig *oidcCallbackRig) signsIn(edit func(result *services.OIDCLoginResult)) {
	rig.stub.result = services.OIDCLoginResult{User: rig.owner}
	if edit != nil {
		edit(&rig.stub.result)
	}
}

func (rig *oidcCallbackRig) logoutState() *services.OIDCLogoutState {
	return &services.OIDCLogoutState{
		UserID:                rig.owner.ID,
		EndSessionEndpoint:    testOIDCIssuerURL + "/logout",
		IDTokenHint:           "header.payload.signature",
		PostLogoutRedirectURL: testOIDCPostLogoutRedirectURL,
	}
}

// breakLogoutStateStore takes the logout-state table away for one case.
func (rig *oidcCallbackRig) breakLogoutStateStore(t *testing.T) {
	t.Helper()
	rename := func(from string, to string) {
		if err := rig.database.Exec("ALTER TABLE " + from + " RENAME TO " + to).Error; err != nil {
			t.Fatalf("rename %s: %v", from, err)
		}
	}
	rename("oidc_logout_states", "oidc_logout_states_away")
	t.Cleanup(func() { rename("oidc_logout_states_away", "oidc_logout_states") })
}

// rows counts the table's rows, or answers zero while a case has it away.
func (rig *oidcCallbackRig) rows(t *testing.T, table string) int64 {
	t.Helper()
	if !rig.database.Migrator().HasTable(table) {
		return 0
	}
	var count int64
	if err := rig.database.Table(table).Count(&count).Error; err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}

// oidcCallbackFlowCookie seals payload the way the app does, bound to the
// browser of this table.
func oidcCallbackFlowCookie(t *testing.T, name string, payload any) string {
	t.Helper()
	serialized, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	return secureWireName(t, name) + "=" + sealCookieForTestApp(t, name, serialized)
}

func (rig *oidcCallbackRig) run(t *testing.T, request oidcCallbackRequest) oidcCallbackOutcome {
	t.Helper()

	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	cookies := []string{oidcCallbackFlowCookie(t, oidcBinderCookieName, oidcBinderPayload{
		Binder:    oidcCallbackTestBinder,
		ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
	})}
	form := url.Values{"state": {"state-of-no-flow"}}

	signIn, err := newOIDCAuthState(time.Now())
	if err != nil {
		t.Fatalf("build the sign-in state: %v", err)
	}
	signIn.BinderHash = hashOIDCBinder(oidcCallbackTestBinder)
	if request.signIn != "" {
		if request.signIn == "expired" {
			signIn.ExpiresAt = past
		}
		cookies = append(cookies, oidcCallbackFlowCookie(t, oidcStateCookieName, signIn))
	}

	purpose, stepupExpired := strings.CutPrefix(request.stepup, "expired ")
	stepup := stepupSeamPurposes(t, rig.owner.ID)[purpose]
	stepup.BinderHash = hashOIDCBinder(oidcCallbackTestBinder)
	if request.stepup != "" {
		if stepup.State == "" {
			t.Fatalf("no step-up purpose is called %q", purpose)
		}
		if stepupExpired {
			stepup.ExpiresAt = past
		}
		cookies = append(cookies, oidcCallbackFlowCookie(t, oidcStepupCookieName, stepup))
	}

	switch request.answers {
	case "sign-in":
		form.Set("state", signIn.State)
	case "step-up":
		form.Set("state", stepup.State)
	}
	if request.providerError {
		form.Set("error", "access_denied")
	} else if !request.noCode {
		form.Set("code", oidcCallbackTestCode)
	}
	if request.signedIn {
		cookies = append(cookies, issueAuthCookieForUserNamed(t, rig.owner, secureWireName(t, authCookieName)))
	}

	httpRequest := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(form.Encode()))
	httpRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rig.mode == security.OIDCResponseModeQuery {
		httpRequest = httptest.NewRequest(http.MethodGet, security.OIDCCallbackPath+"?"+form.Encode(), nil)
	}
	httpRequest.Header.Set("Cookie", strings.Join(cookies, "; "))
	if request.crossSite {
		crossSiteNavigation.applyTo(httpRequest)
	}

	sessions, logoutStates := rig.rows(t, "auth_sessions"), rig.rows(t, "oidc_logout_states")
	response, lines := oidcCallbackLoggedResponse(t, rig.app, httpRequest)
	return oidcCallbackOutcome{
		answer:       oidcCallbackAnswer(t, response),
		cookies:      oidcCallbackCookies(t, response),
		log:          lines,
		exchanged:    rig.exchanged(t, request, signIn, stepup),
		sessions:     rig.rows(t, "auth_sessions") - sessions,
		logoutStates: rig.rows(t, "oidc_logout_states") - logoutStates,
	}
}

// exchanged names the exchange the stubbed provider saw, after checking that it
// was given this flow's own code, verifier and nonce.
func (rig *oidcCallbackRig) exchanged(t *testing.T, request oidcCallbackRequest, signIn oidcAuthState, stepup oidcStepupState) string {
	t.Helper()
	wantCode := oidcCallbackTestCode
	if request.noCode {
		wantCode = ""
	}
	type exchange struct{ code, verifier, nonce string }
	switch {
	case rig.stub.lastAuthVerifier != "":
		got := exchange{rig.stub.lastAuthCode, rig.stub.lastAuthVerifier, rig.stub.lastAuthExpectedNonce}
		if want := (exchange{wantCode, signIn.CodeVerifier, signIn.Nonce}); got != want {
			t.Errorf("sign-in exchange = %+v, want %+v", got, want)
		}
		assertOIDCDeadline(t, rig.stub.lastAuthDeadline)
		return "sign-in"
	case rig.stub.lastIdentityLinkCodeVerifier != "":
		got := exchange{rig.stub.lastIdentityLinkCode, rig.stub.lastIdentityLinkCodeVerifier, rig.stub.lastIdentityLinkNonce}
		if want := (exchange{wantCode, stepup.CodeVerifier, stepup.Nonce}); got != want {
			t.Errorf("step-up exchange = %+v, want %+v", got, want)
		}
		return "step-up"
	case rig.stub.lastReauthCodeVerifier != "":
		return "another step-up"
	}
	return ""
}

func oidcCallbackLoggedResponse(t *testing.T, app *fiber.App, request *http.Request) (*http.Response, []string) {
	t.Helper()

	writer, flags := log.Writer(), log.Flags()
	defer func() { log.SetOutput(writer); log.SetFlags(flags) }()
	var output bytes.Buffer
	log.SetOutput(&output)
	log.SetFlags(0)
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("callback request: %v", err)
	}

	ref, err := security.AuditAccountRef([]byte(testAppSecretKey), oidcCallbackOwnerEmail)
	if err != nil {
		t.Fatalf("owner's account reference: %v", err)
	}
	text := strings.ReplaceAll(strings.TrimSpace(output.String()), `account_ref="`+ref+`"`, `account_ref="owner"`)
	if text == "" {
		return response, nil
	}
	return response, strings.Split(text, "\n")
}

var oidcCallbackRefreshTarget = regexp.MustCompile(`<meta http-equiv="refresh" content="0; url=([^"]+)">`)

func oidcCallbackAnswer(t *testing.T, response *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the callback body: %v", err)
	}
	answer := fmt.Sprintf("%d %s", response.StatusCode, response.Header.Get("Location"))
	if target := oidcCallbackRefreshTarget.FindSubmatch(body); target != nil {
		return answer + "document to " + string(target[1])
	}
	if len(body) != 0 {
		t.Errorf("the callback answered with a body it has no use for: %q", body)
	}
	return answer
}

// oidcCallbackCookieAttributes are the scope of every cookie the callback may
// write or retract. A retraction with another path would leave the cookie.
var oidcCallbackCookieAttributes = map[string]string{
	"ovumcy_auth":                 "/ Lax HttpOnly",
	"ovumcy_lang":                 "/ Lax HttpOnly",
	"ovumcy_tz":                   "/ Lax",
	"ovumcy_flash":                "/ Lax HttpOnly",
	"ovumcy_flash_exempt":         "/ Lax HttpOnly",
	"ovumcy_recovery_code":        "/ Lax HttpOnly",
	"ovumcy_calendar_feed":        "/ Lax HttpOnly",
	"ovumcy_reset_password":       "/ Lax HttpOnly",
	"ovumcy_totp_pending":         "/ Lax HttpOnly",
	"ovumcy_totp_setup":           "/ Lax HttpOnly",
	"ovumcy_oidc_binder":          "/ None HttpOnly",
	"ovumcy_oidc_auth":            "/auth/oidc/callback None HttpOnly",
	"ovumcy_oidc_stepup":          "/auth/oidc/callback None HttpOnly",
	"ovumcy_oidc_stepup_continue": "/auth/oidc/callback/continue Lax HttpOnly",
	"ovumcy_oidc_logout_bridge":   "/auth/oidc/logout Lax HttpOnly",
	"ovumcy_oidc_link_confirm":    "/ Lax HttpOnly",
}

func oidcCallbackCookies(t *testing.T, response *http.Response) []string {
	t.Helper()
	described := make([]string, 0, len(response.Cookies()))
	for _, cookie := range response.Cookies() {
		name := strings.TrimPrefix(strings.TrimPrefix(cookie.Name, "__Host-"), "__Secure-")
		sameSite := map[http.SameSite]string{http.SameSiteLaxMode: "Lax", http.SameSiteNoneMode: "None", http.SameSiteStrictMode: "Strict"}[cookie.SameSite]
		attributes := cookie.Path + " " + sameSite
		if cookie.HttpOnly {
			attributes += " HttpOnly"
		}
		if !cookie.Secure {
			attributes += " not-secure"
		}
		if want := oidcCallbackCookieAttributes[name]; attributes != want {
			t.Errorf("%s is written with %q, want %q", name, attributes, want)
		}
		described = append(described, name+" "+oidcCallbackCookieContent(t, name, cookie))
	}
	slices.Sort(described)
	return described
}

// oidcCallbackCookieContent says what the cookie hands to the next page, in the
// words the tables use. A cookie no case expects to carry anything is "set".
func oidcCallbackCookieContent(t *testing.T, name string, cookie *http.Cookie) string {
	t.Helper()
	if cookie.Value == "" {
		if cookie.MaxAge >= 0 && !cookie.Expires.Before(time.Now()) {
			t.Errorf("%s is emptied but not expired", name)
		}
		return "cleared"
	}
	open := func(into any) {
		codec, err := newSecureCookieCodec([]byte(testAppSecretKey))
		if err != nil {
			t.Fatalf("build the cookie codec: %v", err)
		}
		decoded, err := codec.open(name, cookie.Value)
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		if err := json.Unmarshal(decoded, into); err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
	}
	switch name {
	case "ovumcy_flash_exempt", "ovumcy_flash":
		var flash FlashPayload
		open(&flash)
		if !flash.ExpiresAt.After(time.Now()) {
			t.Errorf("%s expires at %s, before the next page can read it", name, flash.ExpiresAt)
		}
		flash.ExpiresAt = time.Time{}
		switch flash {
		case FlashPayload{AuthError: flash.AuthError}:
			return "sign-in error: " + flash.AuthError
		case FlashPayload{SettingsError: flash.SettingsError}:
			return "settings error: " + flash.SettingsError
		}
		return fmt.Sprintf("%+v", flash)
	case "ovumcy_totp_pending":
		var pending totpPendingCookiePayload
		open(&pending)
		content := fmt.Sprintf("user %d version %d", pending.UserID, pending.SessionVersion)
		if purpose := pending.forcedResetPurpose(); purpose != "" {
			content += " then " + purpose
		}
		if pending.OIDCLogoutStateID != "" {
			content += " with logout state"
		}
		if pending.RememberMe {
			content += " remembered"
		}
		return content
	case "ovumcy_reset_password":
		var reset resetPasswordCookiePayload
		open(&reset)
		claims, err := services.ParsePasswordResetToken([]byte(testAppSecretKey), reset.Token, time.Now())
		if err != nil {
			t.Fatalf("parse the reset token: %v", err)
		}
		return fmt.Sprintf("user %d %s", claims.UserID, claims.Purpose)
	case "ovumcy_oidc_binder":
		var binder oidcBinderPayload
		open(&binder)
		if binder.Binder == oidcCallbackTestBinder {
			return "kept"
		}
	case "ovumcy_lang":
		return cookie.Value
	}
	return "set"
}

func runOIDCCallbackCases(t *testing.T, mode security.OIDCResponseMode, cases func(rig *oidcCallbackRig) []oidcCallbackCase) {
	t.Helper()
	rig := newOIDCCallbackRig(t, mode)
	for _, tc := range cases(rig) {
		t.Run(tc.name, func(t *testing.T) {
			*rig.stub = *newStubOIDCWorkflowService(true)
			rig.stub.responseMode = mode
			rig.sessionFault = nil
			rig.signsIn(nil)
			if tc.arrange != nil {
				tc.arrange(t, rig)
			}
			if got, want := rig.run(t, tc.request).String(), tc.want.String(); got != want {
				t.Errorf("the callback left\n%s\n\nwant\n%s", got, want)
			}
		})
	}
}

// oidcCallbackLine is the audit line of a posted callback whose account is
// account; fields is what follows it, as the line spells it.
func oidcCallbackLine(outcome string, account string, fields string) string {
	line := `security event: action="auth.oidc_callback" outcome="` + outcome +
		`" method="POST" path="/auth/oidc/callback" format="html" account_ref="` + account + `"`
	if fields != "" {
		line += " " + fields
	}
	return line
}

// oidcCallbackRefusal is a sign-in the callback turned away after it spent the
// state cookie: back to /login with one message, and nothing else.
func oidcCallbackRefusal(message string, logLine string) oidcCallbackOutcome {
	return oidcCallbackOutcome{
		answer:    "303 /login",
		cookies:   []string{"ovumcy_flash_exempt sign-in error: " + message, "ovumcy_oidc_auth cleared"},
		log:       []string{logLine},
		exchanged: "sign-in",
	}
}

// Every refusal and every way on of a provider sign-in.
func TestOIDCCallbackLeavesExactlyWhatEachSignInOutcomeCalls(t *testing.T) {
	returning := oidcCallbackRequest{signIn: "live", answers: "sign-in"}
	const (
		authFailed  = "sso authentication failed"
		unavailable = "sso temporarily unavailable"
		noAccount   = "sso sign-in unavailable"
		noSession   = "failed to create session"
		noReset     = "failed to create reset token"
	)

	runOIDCCallbackCases(t, security.OIDCResponseModeFormPost, func(rig *oidcCallbackRig) []oidcCallbackCase {
		user := fmt.Sprintf("user %d", rig.owner.ID)
		fails := func(err error) func(*testing.T, *oidcCallbackRig) {
			return func(_ *testing.T, rig *oidcCallbackRig) { rig.stub.authErr = err }
		}
		exchangeFails := func(cause error) func(*testing.T, *oidcCallbackRig) {
			return fails(errors.Join(services.ErrOIDCAuthenticationFailed, cause))
		}
		signsIn := func(edit func(*services.OIDCLoginResult)) func(*testing.T, *oidcCallbackRig) {
			return func(_ *testing.T, rig *oidcCallbackRig) { rig.signsIn(edit) }
		}
		forcedReset := func(totp bool, stop error) func(*testing.T, *oidcCallbackRig) {
			return func(_ *testing.T, rig *oidcCallbackRig) {
				rig.stub.signInStopErr = stop
				rig.signsIn(func(result *services.OIDCLoginResult) {
					result.RequiresPasswordReset = true
					result.ResetCause = services.ResetCauseMustChangePassword
					result.RequiresTOTP = totp
				})
			}
		}
		beforeExchange := func(outcome oidcCallbackOutcome, cookies ...string) oidcCallbackOutcome {
			outcome.exchanged = ""
			outcome.cookies = cookies
			return outcome
		}
		stateMissing := oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="state_missing" reason="sso authentication failed"`))
		stateMismatch := oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="state_mismatch" reason="sso authentication failed"`))
		failedFlash := "ovumcy_flash_exempt sign-in error: " + authFailed

		return []oidcCallbackCase{
			// Decided before the exchange. Only a callback that answers this flow
			// spends its cookie; an unusable one is retracted.
			{name: "no state cookie", request: oidcCallbackRequest{},
				want: beforeExchange(stateMissing, failedFlash)},
			{name: "expired state cookie", request: oidcCallbackRequest{signIn: "expired", answers: "sign-in"},
				want: beforeExchange(stateMissing, failedFlash, "ovumcy_oidc_auth cleared")},
			{name: "another flow's state", request: oidcCallbackRequest{signIn: "live"},
				want: beforeExchange(stateMismatch, failedFlash)},
			{name: "another flow's state with a provider error", request: oidcCallbackRequest{signIn: "live", providerError: true},
				want: beforeExchange(stateMismatch, failedFlash)},
			{name: "provider error", request: oidcCallbackRequest{signIn: "live", answers: "sign-in", providerError: true},
				want: beforeExchange(
					oidcCallbackRefusal(unavailable, oidcCallbackLine("failure", "unknown", `cause="provider_error" reason="sso temporarily unavailable"`)),
					"ovumcy_flash_exempt sign-in error: "+unavailable, "ovumcy_oidc_auth cleared")},
			{name: "expired step-up cookie beside a live sign-in", request: oidcCallbackRequest{signIn: "live", stepup: "expired identity link", answers: "sign-in"},
				arrange: fails(services.ErrOIDCAuthenticationFailed),
				want: oidcCallbackOutcome{
					answer:    "303 /login",
					cookies:   []string{failedFlash, "ovumcy_oidc_auth cleared", "ovumcy_oidc_stepup cleared"},
					log:       []string{oidcCallbackLine("denied", "unknown", `reason="sso authentication failed"`)},
					exchanged: "sign-in",
				}},

			// Refused by the exchange or by the account it resolved to.
			{name: "callback without a code", request: oidcCallbackRequest{signIn: "live", answers: "sign-in", noCode: true}, arrange: fails(services.ErrOIDCCallbackInvalid),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="code_missing" reason="sso authentication failed"`))},
			{name: "unclassified failure", request: returning, arrange: fails(services.ErrOIDCAuthenticationFailed),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `reason="sso authentication failed"`))},
			{name: "foreign audience", request: returning, arrange: exchangeFails(security.ErrOIDCIDTokenForeignAudience),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="foreign_audience" reason="sso authentication failed"`))},
			{name: "issuer mismatch", request: returning, arrange: exchangeFails(security.ErrOIDCIDTokenIssuerMismatch),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="issuer_mismatch" reason="sso authentication failed"`))},
			{name: "invalid signature", request: returning, arrange: exchangeFails(security.ErrOIDCIDTokenSignatureInvalid),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="signature_invalid" reason="sso authentication failed"`))},
			{name: "expired token", request: returning, arrange: exchangeFails(security.ErrOIDCIDTokenExpired),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="expired" reason="sso authentication failed"`))},
			{name: "nonce mismatch", request: returning, arrange: exchangeFails(security.ErrOIDCIDTokenNonceMismatch),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="nonce" reason="sso authentication failed"`))},
			{name: "audience mismatch", request: returning, arrange: exchangeFails(security.ErrOIDCIDTokenAudienceMismatch),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="audience" reason="sso authentication failed"`))},
			{name: "refused code", request: returning, arrange: exchangeFails(security.ErrOIDCTokenExchangeFailed),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="exchange" reason="sso authentication failed"`))},
			{name: "unreachable provider", request: returning, arrange: exchangeFails(security.ErrOIDCProviderUnreachable),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="provider_unreachable" reason="sso authentication failed"`))},
			{name: "invalid discovery", request: returning, arrange: exchangeFails(security.ErrOIDCDiscoveryInvalid),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="discovery_invalid" reason="sso authentication failed"`))},
			{name: "malformed token", request: returning, arrange: exchangeFails(security.ErrOIDCIDTokenMalformed),
				want: oidcCallbackRefusal(authFailed, oidcCallbackLine("denied", "unknown", `cause="malformed" reason="sso authentication failed"`))},
			{name: "sso unavailable", request: returning, arrange: fails(services.ErrOIDCUnavailable),
				want: oidcCallbackRefusal(unavailable, oidcCallbackLine("failure", "unknown", `reason="sso temporarily unavailable"`))},
			{name: "sso switched off", request: returning, arrange: fails(services.ErrOIDCDisabled),
				want: oidcCallbackRefusal(unavailable, oidcCallbackLine("failure", "unknown", `reason="sso temporarily unavailable"`))},
			{name: "identity not resolved", request: returning, arrange: fails(services.ErrOIDCIdentityResolveFailed),
				want: oidcCallbackRefusal(unavailable, oidcCallbackLine("failure", "unknown", `reason="sso temporarily unavailable"`))},
			{name: "link not stored", request: returning, arrange: fails(services.ErrOIDCLinkFailed),
				want: oidcCallbackRefusal(unavailable, oidcCallbackLine("failure", "unknown", `reason="sso temporarily unavailable"`))},
			{name: "account not provisioned", request: returning, arrange: fails(services.ErrOIDCProvisionFailed),
				want: oidcCallbackRefusal(unavailable, oidcCallbackLine("failure", "unknown", `reason="sso temporarily unavailable"`))},
			{name: "account unavailable", request: returning, arrange: fails(services.ErrOIDCAccountUnavailable),
				want: oidcCallbackRefusal(noAccount, oidcCallbackLine("denied", "unknown", `cause="account_unavailable" reason="sso sign-in unavailable"`))},
			{name: "registration closed", request: returning, arrange: fails(errors.Join(services.ErrOIDCAccountUnavailable, services.ErrAuthRegistrationDisabled)),
				want: oidcCallbackRefusal(noAccount, oidcCallbackLine("denied", "unknown", `cause="registration_closed" reason="sso sign-in unavailable"`))},
			{name: "refused account is known", request: returning,
				arrange: func(_ *testing.T, rig *oidcCallbackRig) {
					rig.stub.authErr = services.ErrAuthSecondFactorUnavailable
					rig.stub.result.RefusedAccountEmail = " Callback-Owner@Example.com "
				},
				want: oidcCallbackRefusal("two-factor unavailable", oidcCallbackLine("denied", "owner", `reason="two-factor unavailable"`))},
			{name: "identity not linked to the account with its email", request: returning,
				arrange: func(_ *testing.T, rig *oidcCallbackRig) {
					rig.stub.authErr = services.ErrOIDCLinkRequiresConfirmation
					rig.stub.result.RefusedAccountEmail = oidcCallbackOwnerEmail
				},
				want: oidcCallbackRefusal(noAccount, oidcCallbackLine("denied", "owner", `cause="link_required" reason="sso sign-in unavailable"`))},

			// An operator-forced reset.
			{name: "forced reset", request: returning, arrange: forcedReset(false, nil),
				want: oidcCallbackOutcome{
					answer:    "303 /reset-password",
					cookies:   []string{"ovumcy_oidc_auth cleared", "ovumcy_reset_password " + user + " password_reset_forced_oidc"},
					log:       []string{oidcCallbackLine("reset_required", "owner", `cause="must_change_password"`)},
					exchanged: "sign-in",
				}},
			{name: "forced reset stopped for want of a password", request: returning, arrange: forcedReset(false, services.ErrPasswordResetTokenInvalidPasswordState),
				want: oidcCallbackRefusal(noReset, oidcCallbackLine("failure", "owner", `cause="no_local_password" reason="failed to create reset token"`))},
			{name: "forced reset stopped for the role", request: returning, arrange: forcedReset(false, services.ErrOIDCAccountUnavailable),
				want: oidcCallbackRefusal(noAccount, oidcCallbackLine("denied", "owner", `cause="account_unavailable" reason="sso sign-in unavailable"`))},
			{name: "forced reset whose token cannot be issued", request: returning,
				arrange: func(_ *testing.T, rig *oidcCallbackRig) {
					rig.signsIn(func(result *services.OIDCLoginResult) {
						result.RequiresPasswordReset = true
						result.User.PasswordHash = ""
					})
				},
				want: oidcCallbackRefusal(noReset, oidcCallbackLine("failure", "owner", `cause="no_local_password" reason="failed to create reset token"`))},
			{name: "forced reset behind a second factor", request: returning, arrange: forcedReset(true, nil),
				want: oidcCallbackOutcome{
					answer:    "303 /auth/2fa",
					cookies:   []string{"ovumcy_oidc_auth cleared", "ovumcy_totp_pending " + user + " version 1 then password_reset_forced_oidc"},
					log:       []string{oidcCallbackLine("totp_required", "owner", `cause="must_change_password"`)},
					exchanged: "sign-in",
				}},
			{name: "forced reset behind a second factor stopped for want of a password", request: returning, arrange: forcedReset(true, services.ErrPasswordResetTokenInvalidPasswordState),
				want: oidcCallbackRefusal(noReset, oidcCallbackLine("failure", "owner", `cause="no_local_password" reason="failed to create reset token"`))},
			{name: "forced reset behind a second factor no code could pass", request: returning, arrange: forcedReset(true, services.ErrAuthSecondFactorUnavailable),
				want: oidcCallbackRefusal("two-factor unavailable", oidcCallbackLine("denied", "owner", `reason="two-factor unavailable"`))},

			// The second factor, and a provider sign-out kept for after it.
			{name: "second factor", request: returning,
				arrange: signsIn(func(result *services.OIDCLoginResult) { result.RequiresTOTP = true }),
				want: oidcCallbackOutcome{
					answer:    "303 /auth/2fa",
					cookies:   []string{"ovumcy_oidc_auth cleared", "ovumcy_totp_pending " + user + " version 1"},
					log:       []string{oidcCallbackLine("totp_required", "owner", "")},
					exchanged: "sign-in",
				}},
			{name: "second factor with a provider sign-out", request: returning,
				arrange: signsIn(func(result *services.OIDCLoginResult) {
					result.RequiresTOTP = true
					result.Logout = rig.logoutState()
				}),
				want: oidcCallbackOutcome{
					answer:       "303 /auth/2fa",
					cookies:      []string{"ovumcy_oidc_auth cleared", "ovumcy_totp_pending " + user + " version 1 with logout state"},
					log:          []string{oidcCallbackLine("totp_required", "owner", "")},
					exchanged:    "sign-in",
					logoutStates: 1,
				}},
			{name: "second factor whose provider sign-out cannot be stored", request: returning,
				arrange: func(t *testing.T, rig *oidcCallbackRig) {
					rig.signsIn(func(result *services.OIDCLoginResult) {
						result.RequiresTOTP = true
						result.Logout = rig.logoutState()
					})
					rig.breakLogoutStateStore(t)
				},
				want: oidcCallbackRefusal(noSession, oidcCallbackLine("failure", "owner", `reason="failed to create session"`))},

			// A session.
			{name: "session", request: returning,
				want: oidcCallbackOutcome{
					answer:    "303 /dashboard",
					cookies:   []string{"ovumcy_auth set", "ovumcy_oidc_auth cleared", "ovumcy_oidc_logout_bridge cleared"},
					log:       []string{oidcCallbackLine("success", "owner", `newly_linked="false"`)},
					exchanged: "sign-in",
					sessions:  1,
				}},
			{name: "session of a new link that has not finished setup, with a provider sign-out", request: returning,
				arrange: signsIn(func(result *services.OIDCLoginResult) {
					result.User.OnboardingCompleted = false
					result.NewlyLinked = true
					result.Logout = rig.logoutState()
				}),
				want: oidcCallbackOutcome{
					answer:       "303 /onboarding",
					cookies:      []string{"ovumcy_auth set", "ovumcy_oidc_auth cleared", "ovumcy_oidc_logout_bridge cleared"},
					log:          []string{oidcCallbackLine("success", "owner", `newly_linked="true"`)},
					exchanged:    "sign-in",
					sessions:     1,
					logoutStates: 1,
				}},
			{name: "session whose old provider sign-out cannot be deleted", request: returning,
				arrange: func(t *testing.T, rig *oidcCallbackRig) { rig.breakLogoutStateStore(t) },
				want: oidcCallbackOutcome{
					answer:    "303 /dashboard",
					cookies:   []string{"ovumcy_auth set", "ovumcy_oidc_auth cleared", "ovumcy_oidc_logout_bridge cleared"},
					log:       []string{oidcCallbackLine("success", "owner", `newly_linked="false"`)},
					exchanged: "sign-in",
					sessions:  1,
				}},
			{name: "session refused for the role", request: returning,
				arrange: signsIn(func(result *services.OIDCLoginResult) { result.User.Role = "viewer" }),
				want:    oidcCallbackRefusal(noAccount, oidcCallbackLine("denied", "owner", `cause="unsupported_role" reason="sso sign-in unavailable"`))},
			{name: "session that cannot be issued", request: returning,
				arrange: func(_ *testing.T, rig *oidcCallbackRig) { rig.sessionFault = errors.New("no session today") },
				want:    oidcCallbackRefusal(noSession, oidcCallbackLine("failure", "owner", `reason="failed to create session"`))},
			// The session was issued a moment earlier, so this refusal takes back
			// every cookie a deliberate sign-out takes back, and its message is
			// written after that.
			{name: "session whose provider sign-out cannot be stored", request: returning,
				arrange: func(t *testing.T, rig *oidcCallbackRig) {
					rig.signsIn(func(result *services.OIDCLoginResult) { result.Logout = rig.logoutState() })
					rig.breakLogoutStateStore(t)
				},
				want: oidcCallbackOutcome{
					answer: "303 /login",
					cookies: []string{
						"ovumcy_auth cleared", "ovumcy_calendar_feed cleared", "ovumcy_flash cleared",
						"ovumcy_flash_exempt sign-in error: " + noSession, "ovumcy_lang cleared",
						"ovumcy_oidc_auth cleared", "ovumcy_oidc_link_confirm cleared",
						"ovumcy_oidc_logout_bridge cleared", "ovumcy_oidc_stepup cleared",
						"ovumcy_oidc_stepup_continue cleared", "ovumcy_recovery_code cleared",
						"ovumcy_reset_password cleared", "ovumcy_totp_pending cleared",
						"ovumcy_totp_setup cleared", "ovumcy_tz cleared",
					},
					log:       []string{oidcCallbackLine("failure", "owner", `reason="failed to create session"`)},
					exchanged: "sign-in",
					sessions:  1,
				}},
		}
	})
}

// A return of a confirmation asked from Settings is told from a sign-in by its
// own cookie. What each completion then does is its own tests' subject.
func TestOIDCCallbackLeavesExactlyWhatEachStepupReturnCalls(t *testing.T) {
	const (
		authFailed  = "sso authentication failed"
		unavailable = "sso temporarily unavailable"
	)
	line := func(action string, outcome string, rest string) string {
		return `security event: action="` + action + `" outcome="` + outcome +
			`" method="POST" path="/auth/oidc/callback" format="html"` + rest
	}
	// The cookie is not spent: the state is not this flow's.
	foreignState := func(action string) oidcCallbackOutcome {
		return oidcCallbackOutcome{
			answer:  "303 /settings",
			cookies: []string{"ovumcy_flash_exempt settings error: " + authFailed},
			log:     []string{line(action, "denied", ` reason="sso authentication failed"`)},
		}
	}
	onDocument := func(outcome oidcCallbackOutcome) oidcCallbackOutcome {
		outcome.answer = "200 document to /settings"
		return outcome
	}
	linkAction := "settings.oidc_identity_link.step_up"

	runOIDCCallbackCases(t, security.OIDCResponseModeFormPost, func(rig *oidcCallbackRig) []oidcCallbackCase {
		owner := fmt.Sprintf(` user_id="%d" role="owner"`, rig.owner.ID)
		return []oidcCallbackCase{
			{name: "foreign state, local password", request: oidcCallbackRequest{stepup: "local password setup", signedIn: true},
				want: foreignState("auth.local_password_setup.callback")},
			{name: "foreign state, erasure", request: oidcCallbackRequest{stepup: "erasure", signedIn: true},
				want: foreignState("settings.clear_data.step_up")},
			{name: "foreign state, identity link", request: oidcCallbackRequest{stepup: "identity link", signedIn: true},
				want: foreignState(linkAction)},
			{name: "foreign state, session revoke", request: oidcCallbackRequest{stepup: "session revoke", signedIn: true},
				want: foreignState("settings.session_revoke.step_up")},
			{name: "foreign state from another site", request: oidcCallbackRequest{stepup: "identity link", crossSite: true},
				want: onDocument(foreignState(linkAction))},
			// The step-up cookie decides: a sign-in beside it is neither
			// completed nor spent.
			{name: "state of a sign-in beside the step-up", request: oidcCallbackRequest{stepup: "identity link", signIn: "live", answers: "sign-in"},
				want: foreignState(linkAction)},

			{name: "return from another site", request: oidcCallbackRequest{stepup: "identity link", answers: "step-up", crossSite: true},
				want: oidcCallbackOutcome{
					answer:  "200 document to /auth/oidc/callback/continue",
					cookies: []string{"ovumcy_oidc_binder kept", "ovumcy_oidc_stepup cleared", "ovumcy_oidc_stepup_continue set"},
				}},
			{name: "provider error from another site", request: oidcCallbackRequest{stepup: "identity link", answers: "step-up", crossSite: true, providerError: true},
				want: oidcCallbackOutcome{
					answer:  "200 document to /settings",
					cookies: []string{"ovumcy_flash_exempt settings error: " + unavailable, "ovumcy_oidc_stepup cleared"},
					log:     []string{line(linkAction, "failure", ` reason="sso temporarily unavailable"`)},
				}},
			{name: "return from another site without a code", request: oidcCallbackRequest{stepup: "identity link", answers: "step-up", crossSite: true, noCode: true},
				want: oidcCallbackOutcome{
					answer:  "200 document to /settings",
					cookies: []string{"ovumcy_flash_exempt settings error: " + authFailed, "ovumcy_oidc_stepup cleared"},
					log:     []string{line(linkAction, "denied", ` reason="sso authentication failed"`)},
				}},
			{name: "return to the session that asked", request: oidcCallbackRequest{stepup: "identity link", answers: "step-up", signedIn: true},
				arrange: func(_ *testing.T, rig *oidcCallbackRig) {
					rig.stub.identityLinkClaims = security.OIDCClaims{Issuer: testOIDCIssuerURL, Subject: "callback-subject"}
				},
				want: oidcCallbackOutcome{
					answer:    "303 /settings/oidc/link",
					cookies:   []string{"ovumcy_oidc_link_confirm set", "ovumcy_oidc_stepup cleared"},
					log:       []string{line(linkAction, "confirmation_pending", owner)},
					exchanged: "step-up",
					// The row of the session that asked: the fixture mints its
					// cookie outside the registry, which enrols it on first use.
					sessions: 1,
				}},
			{name: "return without a session", request: oidcCallbackRequest{stepup: "identity link", answers: "step-up"},
				want: oidcCallbackOutcome{
					answer:  "303 /settings",
					cookies: []string{"ovumcy_flash settings error: oidc reauth identity mismatch", "ovumcy_oidc_stepup cleared"},
					log:     []string{line(linkAction, "denied", ` reason="oidc reauth identity mismatch"`)},
				}},
		}
	})
}

// A provider that returns by address line gets the same answers; only where the
// state, the code and the error are read changes.
func TestOIDCCallbackLeavesTheSameBehindInQueryMode(t *testing.T) {
	inQuery := func(line string) []string {
		return []string{strings.Replace(line, `method="POST"`, `method="GET"`, 1)}
	}
	runOIDCCallbackCases(t, security.OIDCResponseModeQuery, func(*oidcCallbackRig) []oidcCallbackCase {
		return []oidcCallbackCase{
			{name: "foreign state", request: oidcCallbackRequest{signIn: "live"},
				want: oidcCallbackOutcome{
					answer:  "303 /login",
					cookies: []string{"ovumcy_flash_exempt sign-in error: sso authentication failed"},
					log:     inQuery(oidcCallbackLine("denied", "unknown", `cause="state_mismatch" reason="sso authentication failed"`)),
				}},
			{name: "provider error", request: oidcCallbackRequest{signIn: "live", answers: "sign-in", providerError: true},
				want: oidcCallbackOutcome{
					answer:  "303 /login",
					cookies: []string{"ovumcy_flash_exempt sign-in error: sso temporarily unavailable", "ovumcy_oidc_auth cleared"},
					log:     inQuery(oidcCallbackLine("failure", "unknown", `cause="provider_error" reason="sso temporarily unavailable"`)),
				}},
			{name: "session", request: oidcCallbackRequest{signIn: "live", answers: "sign-in"},
				want: oidcCallbackOutcome{
					answer:    "303 /dashboard",
					cookies:   []string{"ovumcy_auth set", "ovumcy_oidc_auth cleared", "ovumcy_oidc_logout_bridge cleared"},
					log:       inQuery(oidcCallbackLine("success", "owner", `newly_linked="false"`)),
					exchanged: "sign-in",
					sessions:  1,
				}},
			{name: "step-up return from another site", request: oidcCallbackRequest{stepup: "identity link", answers: "step-up", crossSite: true},
				want: oidcCallbackOutcome{
					answer:  "200 document to /auth/oidc/callback/continue",
					cookies: []string{"ovumcy_oidc_binder kept", "ovumcy_oidc_stepup cleared", "ovumcy_oidc_stepup_continue set"},
				}},
		}
	})
}
