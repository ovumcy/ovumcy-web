package api

import (
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var (
	signOutFormPattern  = regexp.MustCompile(`(?s)<form action="/logout".*?</form>`)
	signOutBindingInput = regexp.MustCompile(`name="day_form_account" value="([^"]+)"`)
	signOutCSRFInput    = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)
)

// Every page sign-out form names the account that rendered it: the set is read
// from the templates, so a form added later is covered.
func TestEverySignOutFormCarriesTheAccountBinding(t *testing.T) {
	forms := 0
	err := filepath.WalkDir("../templates", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".html") {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, form := range signOutFormPattern.FindAllString(string(source), -1) {
			forms++
			if !strings.Contains(form, `name="day_form_account"`) {
				t.Errorf("%s has a sign-out form with no account binding:\n%s", path, form)
			}
		}
		return nil
	})
	if err != nil || forms == 0 {
		t.Fatalf("walked the templates: %d sign-out forms, err %v", forms, err)
	}
}

func TestSignOutFromAnotherAccountsPageSignsNobodyOut(t *testing.T) {
	runSignOutFromAnotherAccountsPage(t, false)
}

func TestSignOutFromAnotherAccountsPageSignsNobodyOutPostgres(t *testing.T) {
	runSignOutFromAnotherAccountsPage(t, true)
}

// A tab rendered for one account, pressed after another account signed in to
// the same browser.
func runSignOutFromAnotherAccountsPage(t *testing.T, postgres bool) {
	t.Helper()
	options := providerLogoutTestAppOptions()
	options.auditLogEnabled, options.postgres = true, postgres
	app, database := newOnboardingTestAppWithOptions(t, options)

	signIn := func(email string) settingsSecurityTestContext {
		ctx := settingsSecurityTestContext{app: app, database: database}
		ctx.user = createOnboardingTestUser(t, database, email, "StrongPass1", true)
		ctx.authCookie = loginAndExtractAuthCookieWithCSRF(t, app, email, "StrongPass1")
		ctx.csrfCookie, ctx.csrfToken = loadSettingsCSRFContext(t, app, ctx.authCookie)
		return ctx
	}
	renderedBinding := func(ctx settingsSecurityTestContext) string {
		_, page := newTwoTabsBrowser(ctx).open(t, "/settings")
		forms := signOutFormPattern.FindAllString(page, -1)
		if len(forms) != 2 {
			t.Fatalf("anchor: /settings renders %d sign-out forms, want 2", len(forms))
		}
		match := signOutBindingInput.FindStringSubmatch(forms[0])
		if match == nil || !strings.Contains(forms[1], match[0]) {
			t.Fatalf("the rendered sign-out forms carry no one binding:\n%s\n%s", forms[0], forms[1])
		}
		return match[1]
	}

	first := signIn("stale-tab-first@example.com")
	staleBinding := renderedBinding(first)
	second := signIn("stale-tab-second@example.com")
	currentBinding := renderedBinding(second)
	persistOIDCLogoutStateForAuthCookie(t, database, second.authCookie, services.OIDCLogoutState{
		UserID:                second.user.ID,
		EndSessionEndpoint:    testOIDCIssuerURL + "/oidc/logout",
		IDTokenHint:           "raw-id-token",
		PostLogoutRedirectURL: testOIDCPostLogoutRedirectURL,
	})
	// An idle session: the refusal must neither revive it nor bar signing it out.
	ageAuthSessions(t, database, second.user.ID, 31*time.Minute)
	spec := signOutOtherAccountErrorSpec()

	signOut := func(ctx settingsSecurityTestContext, method, path, binding string, headers map[string]string) (*http.Response, string) {
		form := url.Values{"csrf_token": {ctx.csrfToken}}
		if binding != "" {
			form.Set("day_form_account", binding)
		}
		request := signOutRequestFromTab(newTwoTabsBrowser(ctx), method, path, headers)
		body := form.Encode()
		request.Body, request.ContentLength = io.NopCloser(strings.NewReader(body)), int64(len(body))
		return captureAuditedRequest(t, app, request)
	}
	page := map[string]string{"Accept": twoTabsBrowserAccept}

	attempts := []struct {
		name, method, path, binding string
		headers                     map[string]string
	}{
		{"script with the header", http.MethodDelete, "/api/v1/sessions/current", "", map[string]string{"Accept": "application/json", "X-Ovumcy-Day-Form-Account": staleBinding, "X-CSRF-Token": second.csrfToken}},
		{"htmx", http.MethodPost, "/logout", staleBinding, map[string]string{"HX-Request": "true"}},
		{"a right copy beside a wrong one", http.MethodPost, "/logout", staleBinding, map[string]string{"Accept": twoTabsBrowserAccept, "X-Ovumcy-Day-Form-Account": currentBinding}},
		{"page", http.MethodPost, "/logout", staleBinding, page},
	}
	lastSeen := func() []time.Time {
		var rows []models.AuthSession
		if err := database.Where("user_id = ?", second.user.ID).Order("sid_hash").Find(&rows).Error; err != nil || len(rows) == 0 {
			t.Fatalf("read the sessions: %d rows, %v", len(rows), err)
		}
		seen := make([]time.Time, len(rows))
		for i, row := range rows {
			seen[i] = row.LastSeenAt
		}
		return seen
	}
	aged := lastSeen()
	var refusalPage string
	var refusal *http.Response
	for _, attempt := range attempts {
		refused, logged := signOut(second, attempt.method, attempt.path, attempt.binding, attempt.headers)
		refusal = refused
		if !strings.Contains(logged, `idle="true"`) || !slices.Equal(lastSeen(), aged) {
			t.Errorf("%s: the idle session was revived or not named idle: %s", attempt.name, logged)
		}
		refusalPage = mustReadBodyString(t, refused.Body)
		if refused.StatusCode != spec.Status {
			t.Fatalf("%s: stale sign-out = %d %q, want %d", attempt.name, refused.StatusCode, refusalPage, spec.Status)
		}
		if refused.Header.Get("Location") != "" || refused.Header.Get("HX-Redirect") != "" || refused.Header.Get(headerClearSiteData) != "" ||
			responseCookie(refused.Cookies(), authCookieName) != nil || responseCookie(refused.Cookies(), oidcLogoutBridgeCookieName) != nil {
			t.Errorf("%s: a refused sign-out touched the browser: %v", attempt.name, refused.Header)
		}
		if strings.Contains(logged, `action="auth.logout" outcome="success"`) || !strings.Contains(logged, `reason="`+spec.Key+`"`) {
			t.Errorf("%s: audit lines: %s", attempt.name, logged)
		}
		if liveSessions(t, first) != 1 || liveSessions(t, second) != 1 {
			t.Fatalf("%s: a refused sign-out ended a session", attempt.name)
		}
	}

	offered := signOutFormPattern.FindAllString(refusalPage, -1)
	if len(offered) != 1 || !strings.Contains(offered[0], "data-refusal-sign-out") {
		t.Fatalf("the refusal page offers %d sign-outs:\n%s", len(offered), refusalPage)
	}
	offeredBinding, offeredToken := signOutBindingInput.FindStringSubmatch(offered[0]), signOutCSRFInput.FindStringSubmatch(offered[0])
	if offeredBinding == nil || offeredBinding[1] != currentBinding || offeredToken == nil {
		t.Fatalf("the offered sign-out carries no token or does not name the account signed in now:\n%s", offered[0])
	}

	// Sent as the refusal page holds it: its own token, its own binding.
	browser := newTwoTabsBrowser(second)
	browser.receive(refusal)
	offeredForm := url.Values{"csrf_token": {html.UnescapeString(offeredToken[1])}, "day_form_account": {offeredBinding[1]}}.Encode()
	request := signOutRequestFromTab(browser, http.MethodPost, "/logout", page)
	request.Body, request.ContentLength = io.NopCloser(strings.NewReader(offeredForm)), int64(len(offeredForm))
	done := mustAppResponse(t, app, request)
	if location := done.Header.Get("Location"); done.StatusCode != http.StatusSeeOther || location != oidcLogoutBridgePath {
		t.Fatalf("the offered sign-out = %d %q, want 303 %s", done.StatusCode, location, oidcLogoutBridgePath)
	}
	if liveSessions(t, second) != 0 || liveSessions(t, first) != 1 {
		t.Fatal("the offered sign-out must end the current account's sessions and no other")
	}

	// A form with no binding signs out, as before.
	if done, _ := signOut(first, http.MethodPost, "/logout", "", page); done.StatusCode != http.StatusSeeOther || liveSessions(t, first) != 0 {
		t.Fatalf("a sign-out naming no account = %d, sessions left %d", done.StatusCode, liveSessions(t, first))
	}
}
