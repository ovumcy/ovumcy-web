package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// accountEventLines returns the short account lines of a captured log, without
// whatever the logger put before them.
func accountEventLines(logOutput string) []string {
	var lines []string
	for _, line := range strings.Split(logOutput, "\n") {
		if at := strings.Index(line, "account event: "); at >= 0 {
			lines = append(lines, line[at:])
		}
	}
	return lines
}

func assertAccountEventLines(t *testing.T, step string, logOutput string, want ...string) {
	t.Helper()
	if got := accountEventLines(logOutput); !slices.Equal(got, want) {
		t.Fatalf("%s: account lines = %q, want %q", step, got, want)
	}
}

// requestLog sends request and returns what the process logged meanwhile.
func requestLog(t *testing.T, app *fiber.App, request *http.Request) string {
	t.Helper()
	response, logOutput := captureAuditedRequest(t, app, request)
	_ = response.Body.Close()
	return logOutput
}

func signInFormRequest(email string, password string) *http.Request {
	form := url.Values{"email": {email}, "password": {password}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept-Language", "en")
	return request
}

// A wrong password sent from the sign-in form answers 303, as a right one does,
// so the request log cannot tell them apart. With the audit stream off the short
// line does, and with it on the audit line is the only one.
func TestSignInLeavesOneLineWhateverTheAuditStreamIs(t *testing.T) {
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
	user := createOnboardingTestUser(t, database, "short-lines@example.com", "StrongPass1", true)

	const refused = `account event: action="auth.login" outcome="denied" reason="invalid credentials"`
	assertAccountEventLines(t, "wrong password",
		requestLog(t, app, signInFormRequest(user.Email, "WrongPass1")), refused)
	assertAccountEventLines(t, "unknown address",
		requestLog(t, app, signInFormRequest("nobody@example.com", "WrongPass1")), refused)
	assertAccountEventLines(t, "right password",
		requestLog(t, app, signInFormRequest(user.Email, "StrongPass1")),
		`account event: action="auth.login" outcome="success"`)

	audited, auditedDatabase := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true})
	auditedUser := createOnboardingTestUser(t, auditedDatabase, "audit-lines@example.com", "StrongPass1", true)
	logOutput := requestLog(t, audited, signInFormRequest(auditedUser.Email, "WrongPass1"))
	securityEventLine(t, logOutput, "auth.login", "denied")
	assertAccountEventLines(t, "audit stream on", logOutput)
}

// What a signed-in owner does leaves the action and its outcome, and nothing
// that says whose it was. A day saved is no business of the default log.
func TestAccountLinesNameTheActionAndNotTheAccount(t *testing.T) {
	ctx := newSettingsSecurityTestContextWithOptions(t, "short-owner@example.com", onboardingTestAppOptions{enableCSRF: true})
	submit := func(method string, path string, form url.Values) *http.Request {
		form.Set("csrf_token", ctx.csrfToken)
		request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Cookie", settingsCookieHeader(ctx.authCookie, ctx.csrfCookie))
		bindDayWriteForTest(t, request, ctx.user.ID)
		return request
	}

	for _, step := range []struct {
		name    string
		request *http.Request
		want    []string
	}{
		{
			name:    "a day saved",
			request: submit(http.MethodPut, "/api/v1/days/2026-02-17", url.Values{"is_period": {"true"}}),
		},
		{
			name:    "an export",
			request: newExportRequestForTest(t, "/api/v1/exports/csv", ctx.authCookie),
			want:    []string{`account event: action="data.export" outcome="success"`},
		},
		{
			name:    "a refused export",
			request: newExportRequestForTest(t, "/api/v1/exports/csv?from=not-a-date", ctx.authCookie),
			want:    []string{`account event: action="data.export" outcome="denied" reason="invalid from date"`},
		},
		{
			name: "a webhook address",
			request: submit(http.MethodPost, "/api/v1/users/current/webhook", url.Values{
				"webhook_enabled": {"true"}, "webhook_url": {"https://ntfy.example/topic?token=tk_first"},
			}),
			want: []string{`account event: action="settings.webhook_update" outcome="success" endpoint_change="set"`},
		},
		{
			name:    "a feed link",
			request: submit(http.MethodPost, "/api/v1/users/current/calendar-feed", url.Values{}),
			want:    []string{`account event: action="settings.calendar_feed_generate" outcome="success"`},
		},
		{
			name:    "a wrong password at the check before an erasure",
			request: submit(http.MethodPost, "/api/v1/users/current/data-wipe/validate", url.Values{"password": {"WrongPass1"}}),
			want:    []string{`account event: action="settings.clear_data_validate" outcome="denied" reason="invalid password"`},
		},
		{
			name:    "an erasure with a wrong password",
			request: submit(http.MethodPost, "/api/v1/users/current/data-wipe", url.Values{"password": {"WrongPass1"}}),
			want:    []string{`account event: action="settings.clear_data" outcome="denied" reason="invalid password"`},
		},
	} {
		assertAccountEventLines(t, step.name, requestLog(t, ctx.app, step.request), step.want...)
	}
}

// Every field an event may carry goes in; only the fixed words come out.
func TestAccountEventLineDropsEveryOtherField(t *testing.T) {
	line := accountEventLine("auth.login", "denied",
		securityEventField("user_id", "42"),
		securityEventField("role", "owner"),
		securityEventField("account_ref", "0123456789abcdef"),
		securityEventField("email", "owner@example.com"),
		securityEventField("path", "/api/v1/sessions"),
		securityEventField("added", "7"),
		securityEventField("target", "account"),
		securityEventField("cause", "must change password"),
		securityEventField("reason", "invalid credentials"),
	)
	if want := `account event: action="auth.login" outcome="denied" reason="invalid credentials" cause="must change password"`; line != want {
		t.Fatalf("line = %q, want %q", line, want)
	}
	if line := accountEventLine("health.day_upsert", "success"); line != "" {
		t.Fatalf("an action outside the list left %q", line)
	}
	for _, action := range []string{"auth.oidc_start", "auth.logout"} {
		if line := accountEventLine(action, "success"); line != "" {
			t.Fatalf("a routine %s left %q", action, line)
		}
		if line := accountEventLine(action, "failure"); line == "" {
			t.Fatalf("a failed %s left no line", action)
		}
	}
}

// The logging page tells an operator what the default log says about accounts,
// so the list there and the list here are the same one.
func TestAccountEventActionsMatchTheLoggingPage(t *testing.T) {
	page, err := os.ReadFile("../../docs/security/logging.md")
	if err != nil {
		t.Fatalf("read the logging page: %v", err)
	}
	_, section, found := strings.Cut(string(page), "\n## Account lines (audit stream off)\n")
	if !found {
		t.Fatal("the logging page has no section on the account lines")
	}
	section, _, _ = strings.Cut(section, "\n## ")

	documented := map[string]bool{}
	for _, match := range regexp.MustCompile("`((?:auth|settings|data)\\.[a-z0-9_.]+)`").FindAllStringSubmatch(section, -1) {
		documented[match[1]] = true
	}
	for action := range accountEventActions {
		if !documented[action] {
			t.Errorf("%s is written but not on the page", action)
		}
	}
	for action := range documented {
		if _, listed := accountEventActions[action]; !listed {
			t.Errorf("%s is on the page but not written", action)
		}
	}
}

// A sign-out that could not go on to the provider lands on /login like one that
// did not have to, so the line is the only sign that the provider session is
// still open. A sign-out that does go on leaves none.
func TestAFailedProviderSignOutLeavesALine(t *testing.T) {
	app, database := newOnboardingTestAppWithOptions(t, providerLogoutTestAppOptions())
	user := createOnboardingTestUser(t, database, "provider-sign-out@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookieWithCSRF(t, app, user.Email, "StrongPass1")
	claims := mustExtractAuthSessionClaimsFromCookieHeader(t, authCookie)

	hop := func(cookieHeader string) (string, string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, oidcLogoutBridgeRedirectPath, nil)
		request.Header.Set("Cookie", cookieHeader)
		response, logOutput := captureAuditedRequest(t, app, request)
		_ = response.Body.Close()
		return response.Header.Get("Location"), logOutput
	}
	bridge := func() string { return mustBuildOIDCLogoutBridgeCookieHeader(t, claims.SessionID, claims.UserID) }

	persistOIDCLogoutStateForAuthCookie(t, database, authCookie, services.OIDCLogoutState{
		UserID:                user.ID,
		EndSessionEndpoint:    testOIDCIssuerURL + "/oidc/logout",
		IDTokenHint:           "live-id-token",
		PostLogoutRedirectURL: testOIDCPostLogoutRedirectURL,
	})
	location, logOutput := hop(bridge())
	if !strings.HasPrefix(location, testOIDCIssuerURL+"/oidc/logout") {
		t.Fatalf("the sign-out did not reach the provider: %q", location)
	}
	assertAccountEventLines(t, "sign-out at the provider", logOutput)

	// The hop above consumed the row.
	location, logOutput = hop(bridge())
	if location != "/login" {
		t.Fatalf("a sign-out with nothing stored went to %q", location)
	}
	assertAccountEventLines(t, "nothing stored", logOutput,
		`account event: action="auth.logout" outcome="provider_logout_failed" reason="provider sign out state missing"`)

	// A stored row that yields no provider address.
	persistOIDCLogoutStateForAuthCookie(t, database, authCookie, services.OIDCLogoutState{
		UserID:                user.ID,
		EndSessionEndpoint:    "https://elsewhere.example.net/oidc/logout",
		IDTokenHint:           "stale-id-token",
		PostLogoutRedirectURL: testOIDCPostLogoutRedirectURL,
	})
	_, logOutput = hop(bridge())
	assertAccountEventLines(t, "address refused", logOutput,
		`account event: action="auth.logout" outcome="provider_logout_failed" reason="provider sign out address unavailable"`)

	// Without the sign-out's own cookie nothing was being signed out.
	_, logOutput = hop(authCookie)
	assertAccountEventLines(t, "no sign-out under way", logOutput)

	if err := database.Migrator().DropTable("oidc_logout_states"); err != nil {
		t.Fatalf("drop the stored sign-out states: %v", err)
	}
	_, logOutput = hop(bridge())
	assertAccountEventLines(t, "store unreadable", logOutput,
		`account event: action="auth.logout" outcome="provider_logout_failed" reason="provider sign out state unavailable"`)
}
