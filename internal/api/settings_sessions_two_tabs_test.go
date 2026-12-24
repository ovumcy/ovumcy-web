package api

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const (
	twoTabsBrowserAccept       = "text/html,application/xhtml+xml"
	refusedByAnotherTabMessage = "This request changed nothing and signed out no device"
)

// twoTabsBrowser is the one cookie jar two tabs share: each answer is applied
// in the order it arrives, so the last Set-Cookie for a name wins.
type twoTabsBrowser struct {
	ctx     settingsSecurityTestContext
	cookies map[string]string
}

func newTwoTabsBrowser(ctx settingsSecurityTestContext) *twoTabsBrowser {
	name, value, _ := strings.Cut(ctx.authCookie, "=")
	return &twoTabsBrowser{ctx: ctx, cookies: map[string]string{name: value, ctx.csrfCookie.Name: ctx.csrfCookie.Value}}
}

func (browser *twoTabsBrowser) receive(answers ...*http.Response) {
	for _, answer := range answers {
		for _, cookie := range answer.Cookies() {
			if cookie.Value == "" || (!cookie.Expires.IsZero() && cookie.Expires.Before(time.Now())) {
				delete(browser.cookies, cookie.Name)
				continue
			}
			browser.cookies[cookie.Name] = cookie.Value
		}
	}
}

func (browser *twoTabsBrowser) open(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	pairs := make([]string, 0, len(browser.cookies))
	for name, value := range browser.cookies {
		pairs = append(pairs, name+"="+value)
	}
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Accept", twoTabsBrowserAccept)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", strings.Join(pairs, "; "))
	response := mustAppResponse(t, browser.ctx.app, request)
	browser.receive(response)
	return response, mustReadBodyString(t, response.Body)
}

func (browser *twoTabsBrowser) requireSignedIn(t *testing.T) {
	t.Helper()
	if page, _ := browser.open(t, "/dashboard"); page.StatusCode != http.StatusOK {
		t.Fatalf("the browser was signed out: /dashboard = %d %q", page.StatusCode, page.Header.Get("Location"))
	}
}

// signOutFromTab sends a device sign-out with the cookie both tabs started with.
func signOutFromTab(t *testing.T, ctx settingsSecurityTestContext, path string, accept string) *http.Response {
	t.Helper()
	return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/sessions"+path,
		url.Values{"password": {"StrongPass1"}, "_method": {http.MethodDelete}},
		map[string]string{"Accept": accept, "Accept-Language": "en"})
}

func seedNamedDevice(t *testing.T, ctx settingsSecurityTestContext, sessionID string) string {
	t.Helper()
	row := services.IssuedAuthSession(ctx.user.ID, sessionID, ctx.user.AuthSessionVersion, time.Now(), time.Hour)
	if err := ctx.database.Create(&row).Error; err != nil {
		t.Fatalf("seed a device: %v", err)
	}
	return row.SIDHash
}

func deviceIsLive(t *testing.T, ctx settingsSecurityTestContext, hash string) bool {
	t.Helper()
	var row models.AuthSession
	if err := ctx.database.Where("sid_hash = ?", hash).First(&row).Error; err != nil {
		t.Fatalf("read the device: %v", err)
	}
	return row.RevokedAt == nil
}

// ASVS V7.2.4: two tabs of one browser end two devices at once, both requests
// authenticated before either commits. The first replaces the browser's session;
// the second is refused, ends nothing and says so; and the browser stays signed
// in on the new session whichever answer arrives last.
func TestEndingTwoDevicesFromTwoTabsKeepsTheBrowserSignedIn(t *testing.T) {
	cases := []struct {
		name        string
		refusalLast bool
		others      bool
		accept      string
	}{
		{name: "refusal arrives last", refusalLast: true, accept: twoTabsBrowserAccept},
		{name: "refusal arrives first", accept: twoTabsBrowserAccept},
		{name: "refusal arrives last to a script", refusalLast: true, accept: "application/json"},
		{name: "second tab ends all others", refusalLast: true, others: true, accept: twoTabsBrowserAccept},
	}
	for _, engine := range []struct {
		name     string
		postgres bool
	}{{name: "sqlite"}, {name: "postgres", postgres: true}} {
		t.Run(engine.name, func(t *testing.T) {
			hooks := &revokingWriteHooks{}
			app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{enableCSRF: true, auditLogEnabled: true, revokingWrites: hooks, postgres: engine.postgres})
			for index, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					ctx := settingsSecurityTestContext{app: app, database: database}
					ctx.user = createOnboardingTestUser(t, database, fmt.Sprintf("two-tabs-%d@example.com", index), "StrongPass1", true)
					ctx.authCookie = loginAndExtractAuthCookieWithCSRF(t, app, ctx.user.Email, "StrongPass1")
					ctx.csrfCookie, ctx.csrfToken = loadSettingsCSRFContext(t, app, ctx.authCookie)
					firstTarget := seedNamedDevice(t, ctx, fmt.Sprintf("first-target-%d", index))
					secondTarget := seedNamedDevice(t, ctx, fmt.Sprintf("second-target-%d", index))

					var winner *http.Response
					hooks.beforeWrite = func() {
						hooks.beforeWrite = nil
						winner = signOutFromTab(t, ctx, "/"+firstTarget, twoTabsBrowserAccept)
					}
					path := "/" + secondTarget
					if tc.others {
						path = ""
					}
					var audit bytes.Buffer
					logWriter := log.Writer()
					log.SetOutput(&audit)
					defer log.SetOutput(logWriter)
					refused := signOutFromTab(t, ctx, path, tc.accept)
					log.SetOutput(logWriter)
					if lines := audit.String(); strings.Count(lines, `reason="session changed nothing done"`) != 1 || strings.Contains(lines, "failed to create session") {
						t.Fatalf("want the audit stream to name the refusal that was answered, got:\n%s", lines)
					}
					if winner == nil || winner.StatusCode != http.StatusSeeOther {
						t.Fatalf("anchor: the first tab's sign-out did not go through: %+v", winner)
					}
					if deviceIsLive(t, ctx, firstTarget) || !deviceIsLive(t, ctx, secondTarget) {
						t.Fatal("want the first tab's device ended and the second tab's untouched")
					}

					browser := newTwoTabsBrowser(ctx)
					if tc.refusalLast {
						browser.receive(winner, refused)
					} else {
						browser.receive(refused, winner)
					}
					browser.requireSignedIn(t)
					assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "the session both tabs started with")

					spec, want := settingsSessionChangedErrorSpec(), refusedByAnotherTabMessage
					if tc.accept == "application/json" {
						want = spec.Key
					}
					if body := mustReadBodyString(t, refused.Body); refused.StatusCode != spec.Status || !strings.Contains(body, want) {
						t.Fatalf("the second tab = %d %q, want %d %q", refused.StatusCode, body, spec.Status, want)
					}
				})
			}
		})
	}
}

// The same race with another action that replaces the session: a password change
// refused because the other tab's sign-out came first changes nothing, leaves
// the browser signed in, and is not passed over in silence.
func TestAPasswordChangeRefusedByAnotherTabKeepsTheBrowserSignedInAndSaysSo(t *testing.T) {
	hooks := &revokingWriteHooks{}
	ctx := newSettingsSecurityTestContextWithOptions(t, "two-tabs-password@example.com", onboardingTestAppOptions{enableCSRF: true, revokingWrites: hooks})
	target := seedNamedDevice(t, ctx, "target")
	// Read back rather than taken from ctx.user: a sign-in may re-hash.
	hashBefore := storedUserForRace(t, ctx.database, ctx.user.ID).PasswordHash
	var winner *http.Response
	hooks.beforeWrite = func() {
		hooks.beforeWrite = nil
		winner = signOutFromTab(t, ctx, "/"+target, twoTabsBrowserAccept)
	}
	refused := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/password",
		url.Values{"_method": {http.MethodPut}, "current_password": {"StrongPass1"}, "new_password": {"EvenStronger2"}, "confirm_password": {"EvenStronger2"}},
		map[string]string{"Accept": twoTabsBrowserAccept, "Accept-Language": "en"})
	if winner == nil || winner.StatusCode != http.StatusSeeOther {
		t.Fatalf("anchor: the first tab's sign-out did not go through: %+v", winner)
	}
	if storedUserForRace(t, ctx.database, ctx.user.ID).PasswordHash != hashBefore {
		t.Fatal("the refused change still replaced the password")
	}

	browser := newTwoTabsBrowser(ctx)
	browser.receive(winner, refused)
	requireRefusalShownAfterLogin(t, browser)
}

func requireRefusalShownAfterLogin(t *testing.T, browser *twoTabsBrowser) {
	t.Helper()
	landing, _ := browser.open(t, "/login")
	if location := landing.Header.Get("Location"); landing.StatusCode != http.StatusSeeOther || location != "/settings" {
		t.Fatalf("the refused form's /login = %d %q, want 303 /settings", landing.StatusCode, location)
	}
	if page, body := browser.open(t, "/settings"); page.StatusCode != http.StatusOK || !strings.Contains(body, refusedByAnotherTabMessage) {
		t.Fatalf("/settings = %d, want 200 with the refusal shown", page.StatusCode)
	}
}

// A request sent with the replaced cookie can also reach the server after the
// sign-out committed and be refused at the gate. That answer must not take the
// new cookie away either; once the end is not recent any more, the dead cookie
// is retracted as for any ended session.
func TestAReplacedCookieIsRefusedWithoutRetractingItsSuccessor(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "two-tabs-late@example.com")
	firstTarget := seedNamedDevice(t, ctx, "first-target")
	secondTarget := seedNamedDevice(t, ctx, "second-target")
	winner := signOutFromTab(t, ctx, "/"+firstTarget, twoTabsBrowserAccept)

	refusedForm := signOutFromTab(t, ctx, "/"+secondTarget, twoTabsBrowserAccept)
	if location := refusedForm.Header.Get("Location"); refusedForm.StatusCode != http.StatusSeeOther || location != "/login" {
		t.Fatalf("a form with the replaced cookie = %d %q, want 303 /login", refusedForm.StatusCode, location)
	}
	if !deviceIsLive(t, ctx, secondTarget) {
		t.Fatal("a replaced session still ended a device")
	}
	refusedPage, _ := newTwoTabsBrowser(ctx).open(t, "/dashboard")
	if refusedPage.StatusCode != http.StatusSeeOther {
		t.Fatalf("the replaced cookie opened a page: %d", refusedPage.StatusCode)
	}

	browser := newTwoTabsBrowser(ctx)
	browser.receive(winner, refusedPage, refusedForm)
	browser.requireSignedIn(t)
	requireRefusalShownAfterLogin(t, browser)

	longAgo := time.Now().UTC().Add(-2 * models.EndedAuthSessionCookieGrace)
	if err := ctx.database.Model(&models.AuthSession{}).Where("revoked_at IS NOT NULL").Update("revoked_at", longAgo).Error; err != nil {
		t.Fatal(err)
	}
	later, _ := newTwoTabsBrowser(ctx).open(t, "/dashboard")
	assertSealedCookieCleared(t, later.Cookies(), authCookieName, "/")
}

// A signed-in visit to /login with no refusal pending goes where it always did
// and leaves a flash meant for another page unread.
func TestSignedInLoginVisitLeavesAnUnrelatedFlashPending(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "two-tabs-flash@example.com")
	target := seedOtherDevice(t, ctx.database, ctx.user)
	browser := newTwoTabsBrowser(ctx)
	browser.receive(signOutFromTab(t, ctx, "/"+target, twoTabsBrowserAccept))
	if browser.cookies[flashCookieName] == "" {
		t.Fatal("anchor: the sign-out left no flash")
	}
	landing, _ := browser.open(t, "/login")
	if location := landing.Header.Get("Location"); location != "/dashboard" {
		t.Fatalf("/login for a signed-in browser = %q, want /dashboard", location)
	}
	if browser.cookies[flashCookieName] == "" {
		t.Fatal("/login spent a flash it did not show")
	}
}
