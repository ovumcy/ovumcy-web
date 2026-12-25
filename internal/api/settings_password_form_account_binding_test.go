package api

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

const passwordFormBindingTest = "TestPasswordConfirmedSettingsFormsRefuseAPageFromAnotherAccount"

// passwordFormSharedPassword is what both fixture accounts sign in with, so a
// write typed on the first account's page passes the second account's re-auth.
const passwordFormSharedPassword = "StrongPass1"

const passwordFormTOTPSecret = "JBSWY3DPEHPK3PXP"

type passwordFormCase struct {
	name    string
	method  string
	action  string // audit action the refusal is recorded under
	oidc    bool
	path    func(t *testing.T, database *gorm.DB, userID uint) string
	prepare func(t *testing.T, database *gorm.DB, user models.User)
	// cookie is a further cookie the second account's browser holds.
	cookie      func(t *testing.T, userID uint) string
	form        func(t *testing.T, password string) url.Values
	wantApplied func(t *testing.T, before, after string, stub *stubOIDCWorkflowService, response *http.Response)
}

func passwordFormState(t *testing.T, database *gorm.DB, userID uint) string {
	t.Helper()
	var users, days int64
	if err := database.Model(&models.User{}).Where("id = ?", userID).Count(&users).Error; err != nil {
		t.Fatalf("count user: %v", err)
	}
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&days).Error; err != nil {
		t.Fatalf("count days: %v", err)
	}
	if users == 0 {
		return "no account"
	}
	return strconv.FormatInt(days, 10) + " " + accountFingerprint(t, database, userID)
}

func passwordFormPath(path string) func(*testing.T, *gorm.DB, uint) string {
	return func(*testing.T, *gorm.DB, uint) string { return path }
}

func passwordOnlyForm(_ *testing.T, password string) url.Values {
	return url.Values{"password": {password}}
}

func wantStateChanged(t *testing.T, before, after string, _ *stubOIDCWorkflowService, _ *http.Response) {
	t.Helper()
	if before == after {
		t.Fatalf("the write must have been applied, state unchanged: %s", after)
	}
}

func wantCookieSealed(t *testing.T, _, _ string, _ *stubOIDCWorkflowService, response *http.Response) {
	t.Helper()
	if len(response.Cookies()) == 0 {
		t.Fatal("the step-up start must seal its cookie")
	}
}

func passwordFormCases() []passwordFormCase {
	return []passwordFormCase{
		{
			name: "delete account", method: http.MethodDelete, action: "settings.delete_account",
			path: passwordFormPath("/api/v1/users/current"), form: passwordOnlyForm,
			wantApplied: func(t *testing.T, _, after string, _ *stubOIDCWorkflowService, _ *http.Response) {
				t.Helper()
				if after != "no account" {
					t.Fatalf("the account must be gone, got %s", after)
				}
			},
		},
		{
			name: "clear data", method: http.MethodPost, action: "settings.clear_data",
			path: passwordFormPath("/api/v1/users/current/data-wipe"), form: passwordOnlyForm,
			prepare: func(t *testing.T, database *gorm.DB, user models.User) {
				seedDayForTest(t, database, user.ID, time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC), 2, "kept")
			},
			wantApplied: func(t *testing.T, _, after string, _ *stubOIDCWorkflowService, _ *http.Response) {
				t.Helper()
				if !strings.HasPrefix(after, "0 ") {
					t.Fatalf("the days must be gone, got %s", after)
				}
			},
		},
		{
			name: "clear data pre-check", method: http.MethodPost, action: clearDataValidateAction,
			path: passwordFormPath("/api/v1/users/current/data-wipe/validate"), form: passwordOnlyForm,
			// Writes nothing: the success status is the whole of its effect.
			wantApplied: func(*testing.T, string, string, *stubOIDCWorkflowService, *http.Response) {},
		},
		{
			name: "change password", method: http.MethodPut, action: "auth.password_change",
			path: passwordFormPath("/api/v1/users/current/password"),
			form: func(_ *testing.T, password string) url.Values {
				return url.Values{"current_password": {password}, "new_password": {"OtherStrong2"}, "confirm_password": {"OtherStrong2"}}
			},
			wantApplied: wantStateChanged,
		},
		{
			name: "regenerate recovery code", method: http.MethodPost, action: "auth.recovery_code_regenerate",
			path: passwordFormPath("/api/v1/users/current/recovery-code"), form: passwordOnlyForm,
			wantApplied: wantStateChanged,
		},
		{
			name: "disable 2FA", method: http.MethodDelete, action: totpDisableAction,
			path: passwordFormPath("/api/v1/users/current/2fa"),
			prepare: func(t *testing.T, database *gorm.DB, user models.User) {
				service := getTOTPServiceForTest(database)
				if err := service.EnableTOTP(context.Background(), user.ID, user.AuthSessionVersion, passwordFormTOTPSecret, verifiedEnrollmentStepForTest(t, passwordFormTOTPSecret)); err != nil {
					t.Fatalf("enable 2FA: %v", err)
				}
				// Keep the session the fixture already holds.
				if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("auth_session_version", user.AuthSessionVersion).Error; err != nil {
					t.Fatalf("restore the session version: %v", err)
				}
			},
			form: func(t *testing.T, password string) url.Values {
				return url.Values{"password": {password}, "code": {currentTOTPCode(t, passwordFormTOTPSecret)}}
			},
			wantApplied: wantStateChanged,
		},
		{
			name: "start local password setup", method: http.MethodPost, action: localPasswordSetupStartAction, oidc: true,
			path: passwordFormPath("/api/v1/users/current/password/step-up"),
			prepare: func(t *testing.T, database *gorm.DB, user models.User) {
				if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("local_auth_enabled", false).Error; err != nil {
					t.Fatalf("drop the local password: %v", err)
				}
			},
			form: func(_ *testing.T, password string) url.Values {
				return url.Values{"new_password": {password}, "confirm_password": {password}}
			},
			wantApplied: wantCookieSealed,
		},
		{
			name: "enable 2FA", method: http.MethodPut, action: totpVerifyAction,
			path: passwordFormPath("/api/v1/users/current/2fa"),
			cookie: func(t *testing.T, userID uint) string {
				return sealTOTPSetupCookieForTest(t, []byte("test-secret-key"), userID, passwordFormTOTPSecret)
			},
			form: func(t *testing.T, password string) url.Values {
				return url.Values{"password": {password}, "code": {currentTOTPCode(t, passwordFormTOTPSecret)}}
			},
			wantApplied: wantStateChanged,
		},
		{
			name: "start identity link", method: http.MethodPost, action: oidcIdentityLinkStepupAction, oidc: true,
			path: passwordFormPath("/api/v1/users/current/oidc/link/step-up"), form: passwordOnlyForm,
			wantApplied: wantCookieSealed,
		},
		{
			name: "unlink identity", method: http.MethodDelete, action: oidcIdentityUnlinkAction, oidc: true,
			path: passwordFormPath("/api/v1/users/current/oidc/identities/1"), form: passwordOnlyForm,
			wantApplied: func(t *testing.T, _, _ string, stub *stubOIDCWorkflowService, _ *http.Response) {
				t.Helper()
				if stub.unlinkCalls != 1 {
					t.Fatalf("unlink calls = %d, want 1", stub.unlinkCalls)
				}
			},
		},
	}
}

func newPasswordFormFixture(t *testing.T, prefix string, tc passwordFormCase, postgres bool) (dayFormAccountFixture, *stubOIDCWorkflowService) {
	t.Helper()
	options := onboardingTestAppOptions{auditLogEnabled: true, postgres: postgres}
	stub := newStubOIDCWorkflowService(true)
	stub.reauthURL = "https://id.example.com/authorize?prompt=login"
	if tc.oidc {
		options.cookieSecure = true
		options.oidcService = stub
	}
	var fixture dayFormAccountFixture
	if tc.oidc {
		// Under COOKIE_SECURE, which the step-up cookie needs, the auth cookie
		// goes out under its prefixed name.
		app, database := newOnboardingTestAppWithOptions(t, options)
		first := createOnboardingTestUser(t, database, prefix+"-first@example.com", passwordFormSharedPassword, true)
		second := createOnboardingTestUser(t, database, prefix+"-second@example.com", passwordFormSharedPassword, true)
		fixture = dayFormAccountFixture{app: app, database: database, first: first, second: second}
		wireName := secureWireName(t, authCookieName)
		fixture.firstCookie = loginAndExtractAuthCookieNamed(t, app, first.Email, passwordFormSharedPassword, wireName)
		fixture.secondCookie = loginAndExtractAuthCookieNamed(t, app, second.Email, passwordFormSharedPassword, wireName)
		fixture.firstBinding = renderedDayFormAccount(t, app, fixture.firstCookie, "/dashboard")
		fixture.secondBinding = renderedDayFormAccount(t, app, fixture.secondCookie, "/dashboard")
	} else {
		fixture = newDayFormAccountFixtureWithOptions(t, prefix, options)
	}
	if tc.prepare != nil {
		tc.prepare(t, fixture.database, fixture.second)
	}
	if tc.cookie != nil {
		fixture.secondCookie += "; " + tc.cookie(t, fixture.second.ID)
	}
	return fixture, stub
}

func passwordFormRequest(method, path string, form url.Values, cookie string, headers map[string]string) *http.Request {
	request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", cookie)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	return request
}

func runPasswordFormStaleTab(t *testing.T, tc passwordFormCase, postgres bool) {
	t.Helper()
	fixture, stub := newPasswordFormFixture(t, "password-form-"+strings.ReplaceAll(tc.name, " ", "-"), tc, postgres)
	path := tc.path(t, fixture.database, fixture.second.ID)
	before := passwordFormState(t, fixture.database, fixture.second.ID)

	var audit bytes.Buffer
	original := log.Writer()
	log.SetOutput(&audit)
	defer log.SetOutput(original)

	refuse := func(label, password, binding string, headers map[string]string) *http.Response {
		t.Helper()
		form := tc.form(t, password)
		if binding != "" {
			form.Set(dayFormAccountWireName, binding)
		}
		response := mustAppResponse(t, fixture.app, passwordFormRequest(tc.method, path, form, fixture.secondCookie, headers))
		if after := passwordFormState(t, fixture.database, fixture.second.ID); after != before {
			t.Fatalf("%s: changed the signed-in account: %s -> %s", label, before, after)
		}
		if stub.unlinkCalls != 0 {
			t.Fatalf("%s: unlinked an identity", label)
		}
		return response
	}
	htmx := map[string]string{"HX-Request": "true"}

	// More refusals than the re-auth budget holds, right and wrong password
	// alike: each gets the same answer, and the positive control below still
	// passes only if none of them was counted.
	for attempt := range 40 {
		password := passwordFormSharedPassword
		if attempt%2 == 1 {
			password = "WrongPass9"
		}
		response := refuse("another account's page", password, fixture.firstBinding, htmx)
		if cookies := response.Cookies(); len(cookies) != 0 {
			t.Fatalf("a refused htmx write must set no cookie, got %d (%s first)", len(cookies), cookies[0].Name)
		}
		assertSettingsAccountChangedRefusal(t, "another account's page", response)
	}
	if line := "security event: action=\"" + tc.action + "\""; !strings.Contains(audit.String(), line) {
		t.Fatalf("the refusal must be audited under %s, got %q", tc.action, audit.String())
	}
	assertSettingsAccountChangedRefusal(t, "a page with no binding", refuse("a page with no binding", passwordFormSharedPassword, "", htmx))

	// Without script the form posts, naming its verb in _method. The pre-check
	// is a script's request only.
	if tc.action != clearDataValidateAction {
		form := tc.form(t, passwordFormSharedPassword)
		form.Set(dayFormAccountWireName, fixture.firstBinding)
		if tc.method != http.MethodPost {
			form.Set("_method", tc.method)
		}
		native := mustAppResponse(t, fixture.app, passwordFormRequest(http.MethodPost, path, form, fixture.secondCookie, map[string]string{"Accept": "text/html"}))
		if after := passwordFormState(t, fixture.database, fixture.second.ID); after != before {
			t.Fatalf("a form without script changed the signed-in account: %s -> %s", before, after)
		}
		location := native.Header.Get("Location")
		switch {
		case native.StatusCode == http.StatusSeeOther && strings.HasPrefix(location, "/settings"):
		case native.StatusCode == http.StatusConflict && strings.HasPrefix(native.Header.Get("Content-Type"), "text/html"):
		default:
			t.Fatalf("a form without script must get a page back, got %d location=%q type=%q", native.StatusCode, location, native.Header.Get("Content-Type"))
		}
	}

	response := mustAppResponse(t, fixture.app, passwordFormRequest(tc.method, path, func() url.Values {
		form := tc.form(t, passwordFormSharedPassword)
		form.Set(dayFormAccountWireName, fixture.secondBinding)
		return form
	}(), fixture.secondCookie, htmx))
	if response.StatusCode >= 400 {
		t.Fatalf("the account's own binding must succeed, got %d %q", response.StatusCode, mustReadBodyString(t, response.Body))
	}
	tc.wantApplied(t, before, passwordFormState(t, fixture.database, fixture.second.ID), stub, response)
}

// TestPasswordConfirmedSettingsFormsRefuseAPageFromAnotherAccount drives the
// stale-tab hazard on the writes that also ask for the current password, with
// BOTH accounts on the same password.
func TestPasswordConfirmedSettingsFormsRefuseAPageFromAnotherAccount(t *testing.T) {
	for _, tc := range passwordFormCases() {
		t.Run(tc.name, func(t *testing.T) { runPasswordFormStaleTab(t, tc, false) })
	}
}

func TestPasswordConfirmedErasureRefusesAPageFromAnotherAccountPostgres(t *testing.T) {
	for _, tc := range passwordFormCases()[:2] {
		t.Run(tc.name, func(t *testing.T) { runPasswordFormStaleTab(t, tc, true) })
	}
}

// TestPasswordConfirmedSettingsWritesFromAScriptClientNeedNoBinding pins the
// JSON API caller: it renders no page, sends no binding and is served.
func TestPasswordConfirmedSettingsWritesFromAScriptClientNeedNoBinding(t *testing.T) {
	t.Parallel()
	for _, tc := range passwordFormCases() {
		t.Run(tc.name, func(t *testing.T) {
			fixture, stub := newPasswordFormFixture(t, "password-client-"+strings.ReplaceAll(tc.name, " ", "-"), tc, false)
			path := tc.path(t, fixture.database, fixture.second.ID)
			before := passwordFormState(t, fixture.database, fixture.second.ID)
			response := mustAppResponse(t, fixture.app, passwordFormRequest(tc.method, path, tc.form(t, passwordFormSharedPassword), fixture.secondCookie, map[string]string{"Accept": "application/json"}))
			if response.StatusCode >= 400 {
				t.Fatalf("got %d %q", response.StatusCode, mustReadBodyString(t, response.Body))
			}
			tc.wantApplied(t, before, passwordFormState(t, fixture.database, fixture.second.ID), stub, response)
		})
	}
}

// TestPasswordConfirmedSettingsFormWithoutScriptServesItsOwnPage is the no-script
// transport with the binding of the account signed in: the form posts, naming
// its verb in _method, and the write is applied.
func TestPasswordConfirmedSettingsFormWithoutScriptServesItsOwnPage(t *testing.T) {
	t.Parallel()
	for _, tc := range passwordFormCases() {
		if tc.action != totpVerifyAction {
			continue
		}
		fixture, stub := newPasswordFormFixture(t, "password-native", tc, false)
		path := tc.path(t, fixture.database, fixture.second.ID)
		before := passwordFormState(t, fixture.database, fixture.second.ID)
		form := tc.form(t, passwordFormSharedPassword)
		form.Set(dayFormAccountWireName, fixture.secondBinding)
		form.Set("_method", tc.method)
		response := mustAppResponse(t, fixture.app, passwordFormRequest(http.MethodPost, path, form, fixture.secondCookie, map[string]string{"Accept": "text/html"}))
		if response.StatusCode >= 400 {
			t.Fatalf("got %d %q", response.StatusCode, mustReadBodyString(t, response.Body))
		}
		tc.wantApplied(t, before, passwordFormState(t, fixture.database, fixture.second.ID), stub, response)
		return
	}
	t.Fatal("no enrolment case")
}

var (
	templateFormPattern    = regexp.MustCompile(`(?s)<form\b.*?</form>`)
	templateAddressPattern = regexp.MustCompile(`\s(action|hx-post|hx-put|hx-patch|hx-delete)="([^"]*)"`)
	templateMethodPattern  = regexp.MustCompile(`name="_method" value="([A-Z]+)"`)
)

// TestEveryTemplateFormOfABoundRouteCarriesTheBindingField reads the forms off
// the template sources, so a form behind a branch no test page renders is still
// checked: a bound route refuses a page's request that lacks the field.
func TestEveryTemplateFormOfABoundRouteCarriesTheBindingField(t *testing.T) {
	t.Parallel()

	fixture := newSettingsWriteFixture(t, "settings-template-forms")
	guarded := guardedSettingsRoutes(t, fixture.app)

	var files []string
	for _, pattern := range []string{"../templates/*.html", "../templates/components/*.html"} {
		matched, err := filepath.Glob(pattern)
		if err != nil || len(matched) == 0 {
			t.Fatalf("no templates under %s: %v", pattern, err)
		}
		files = append(files, matched...)
	}

	found := map[string]bool{}
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, form := range templateFormPattern.FindAllString(string(source), -1) {
			override := templateMethodPattern.FindStringSubmatch(form)
			for _, address := range templateAddressPattern.FindAllStringSubmatch(form, -1) {
				verb := "POST"
				if method, isVerb := settingsWriteVerbs[address[1]]; isVerb {
					verb = method
				} else if override != nil {
					verb = override[1]
				}
				for _, route := range guarded {
					method, path, _ := strings.Cut(route, " ")
					if method != verb || !routePatternExpression(path).MatchString(address[2]) {
						continue
					}
					found[route] = true
					if !strings.Contains(form, `name="`+dayFormAccountWireName+`"`) {
						t.Errorf("%s: the form writing to %s has no %s field", file, route, dayFormAccountWireName)
					}
				}
			}
		}
	}
	for _, route := range []string{
		"DELETE /api/v1/users/current",
		"PUT /api/v1/users/current/password",
		"POST /api/v1/users/current/recovery-code",
		"DELETE /api/v1/users/current/2fa",
		"PUT /api/v1/users/current/2fa",
		"POST /api/v1/users/current/password/step-up",
		"POST /api/v1/users/current/data-wipe",
		"POST /api/v1/users/current/oidc/link/step-up",
		"DELETE /api/v1/users/current/oidc/identities/:id",
	} {
		if !found[route] {
			t.Errorf("no template form writes to %s; the scan lost it", route)
		}
	}
}
