package api

import (
	"go/ast"
	"go/types"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// Evidence for the ASVS 5.0 requirements on cookies, redirects and sessions
// around single sign-on.

// ASVS V3.3.2: a cookie is sent cross-site only where the provider's return
// needs it. Every other sealed cookie is Lax, and so is every cookie written
// outside the sealed transport.
func TestASVS_V3_3_2_OnlyTheProviderReturnNeedsCrossSiteCookies(t *testing.T) {
	var crossSite []string
	for name, spec := range sealedCookieSpecsByName {
		switch spec.sameSiteOrLax() {
		case "None":
			crossSite = append(crossSite, name)
		case "Lax":
		default:
			t.Errorf("%s: SameSite is %q", name, spec.sameSite)
		}
	}
	slices.Sort(crossSite)
	want := []string{oidcBinderCookieName, oidcStateCookieName, oidcStepupCookieName}
	slices.Sort(want)
	if !slices.Equal(crossSite, want) {
		t.Errorf("cookies sent cross-site: %v, want the three of the provider's return %v", crossSite, want)
	}

	written := 0
	for _, file := range parseSealedCookiePackageFiles(t) {
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.CompositeLit)
			if !ok || literal.Type == nil || types.ExprString(literal.Type) != "fiber.Cookie" {
				return true
			}
			written++
			sameSite := "unset"
			for _, element := range literal.Elts {
				if pair, ok := element.(*ast.KeyValueExpr); ok && types.ExprString(pair.Key) == "SameSite" {
					sameSite = types.ExprString(pair.Value)
				}
			}
			if sameSite != `"Lax"` && sameSite != "spec.sameSiteOrLax()" {
				t.Errorf("a cookie is written with SameSite %s", sameSite)
			}
			return true
		})
	}
	if written < 8 {
		t.Fatalf("found %d cookie writes, so the sweep reads the wrong files", written)
	}
}

// redirectDestinations lists every place in this package that hands a browser
// an address to go to by itself, as "function: expression". Constant addresses
// are paths of the app and are checked here; the rest are returned.
func redirectDestinations(t *testing.T) map[string]bool {
	t.Helper()
	found := map[string]bool{}
	constants := 0
	take := func(function string, destination ast.Expr) {
		literal, ok := destination.(*ast.BasicLit)
		if !ok {
			found[function+": "+types.ExprString(destination)] = true
			return
		}
		constants++
		path, err := strconv.Unquote(literal.Value)
		if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
			t.Errorf("%s redirects to %s, which is no path of the app", function, literal.Value)
		}
	}
	for _, file := range parseSealedCookiePackageFiles(t) {
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(function, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.CallExpr:
					called := types.ExprString(node.Fun)
					switch {
					case strings.Contains(called, ".Redirect()") && strings.HasSuffix(called, ".To"):
						take(function.Name.Name, node.Args[0])
					case strings.HasSuffix(called, ".Location"):
						take(function.Name.Name, node.Args[0])
					case (strings.HasSuffix(called, ".Set") || strings.HasSuffix(called, ".Append")) && len(node.Args) == 2:
						switch types.ExprString(node.Args[0]) {
						case `"HX-Redirect"`, `"HX-Location"`, `"Location"`, `"Refresh"`, "fiber.HeaderLocation", "fiber.HeaderRefresh":
							take(function.Name.Name, node.Args[1])
						}
					case called == "redirectToPath" || called == "redirectOrJSON" || called == "respondOIDCSameOriginHandoff":
						take(function.Name.Name, node.Args[1])
					}
				case *ast.KeyValueExpr:
					if key := types.ExprString(node.Key); key == `"redirect_url"` || key == `"next_path"` {
						take(function.Name.Name, node.Value)
					}
				}
				return true
			})
		}
	}
	if constants < 20 {
		t.Fatalf("found %d constant redirects, so the sweep reads the wrong files", constants)
	}
	return found
}

// ASVS V3.7.2: the browser is sent to another host only by the redirects listed
// as such, and each of those goes to the origin of the configured provider.
// What holds them to it is tested elsewhere: the authorize address by
// TestOIDC_RuntimePoC_ForeignAuthorizationEndpointIsRefusedAtProviderLoad, the
// sign-out by
// TestProviderLogoutRedirectPinsTheStoredEndSessionEndpointToTheIssuerOrigin.
func TestASVS_V3_7_2_OnlyTheProviderRedirectsLeaveTheSite(t *testing.T) {
	const (
		provider = "the configured provider's origin"
		appPath  = "a path of the app, built from constants or a date"
		handedOn = "handed on by callers, which this sweep reads too or which take it from constants"
		cleaned  = "request input behind services.SanitizeRedirectPath"
	)
	reviewed := map[string]string{
		"StartOIDCLogin: authURL":                 provider,
		"StartOIDCIdentityLinkStepup: authURL":    provider,
		"StartLocalPasswordSetupReauth: authURL":  provider,
		"startErasureStepupReauth: authURL":       provider,
		"StartSessionRevokeStepupReauth: authURL": provider,
		"RedirectOIDCLogout: providerLogoutURL":   provider,

		"SetLanguage: nextPath": cleaned,

		"redirectOrJSON: path":                  handedOn,
		"redirectToPath: path":                  handedOn,
		"respondRecoveryCodeNextStep: nextPath": handedOn,

		"respondSettingsErrorChannel: destination":                                 appPath,
		"bounceStepupToSameSiteContinue: oidcCallbackContinuePath":                 appPath,
		"ShowRegisterPage: services.PostLoginRedirectPath(user)":                   appPath,
		"Login: services.PostLoginRedirectPath(&user)":                             appPath,
		"completeLocalPasswordSetupReauth: delivery.nextPath":                      appPath,
		"ShowRecoveryCodePage: fallbackContinuePath":                               appPath,
		"MarkCycleStart: calendarDayPath(day)":                                     appPath,
		"respondRegisterPickup: registerPickupNextPath":                            appPath,
		"DeleteDay: calendarDayPath(day)":                                          appPath,
		`UpdateInterfaceSettings: "/settings" + interfaceCardFragment`:             appPath,
		"CompleteOIDCLogin: services.PostLoginRedirectPath(&result.User)":          appPath,
		"Logout: logoutTransportPath":                                              appPath,
		"redirectAuthenticatedUserIfPresent: services.PostLoginRedirectPath(user)": appPath,
		`OnboardingStep1: "/onboarding?step=2&" + onboardingSkipFieldName + "=1"`:  appPath,
		"completeOIDCIdentityLinkStepup: oidcLinkConfirmPagePath":                  appPath,
		"AuthRequired: totpSetupPagePath":                                          appPath,
		"ResetPassword: services.PostLoginRedirectPath(user)":                      appPath,
		"issueCalendarFeedToken: calendarFeedRevealPath":                           appPath,
		"respondUpsertDaySuccess: calendarDayPath(day)":                            appPath,
		"DisableTOTP2FA: totpSetupPagePath":                                        appPath,
	}
	got := redirectDestinations(t)
	for destination := range got {
		if _, ok := reviewed[destination]; !ok {
			t.Errorf("a redirect nobody reviewed: %s", destination)
		}
	}
	for destination := range reviewed {
		if !got[destination] {
			t.Errorf("a reviewed redirect is gone: %s", destination)
		}
	}
}

// ssoBrowser drives the app as one browser signing in through the provider. The
// OIDC service is the real one; only the provider's answers are made up.
type ssoBrowser struct {
	t        *testing.T
	app      *fiber.App
	database *gorm.DB
	provider *cellOIDCProvider
	cookies  map[string]string
}

func newSSOBrowser(t *testing.T) *ssoBrowser {
	t.Helper()
	app, database, provider := newLoginRegistrationCellApp(t, loginRegistrationCell{
		oidc: true, loginMode: security.OIDCLoginModeHybrid, registration: services.RegistrationModeOpen, autoProvision: true,
	}, freshCellIdentityClaims(cellIdentityEmail))
	return &ssoBrowser{t: t, app: app, database: database, provider: provider, cookies: map[string]string{}}
}

func (browser *ssoBrowser) send(method, path string, form url.Values) (int, string) {
	browser.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if method != http.MethodGet {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	request.Header.Set("Accept", "text/html")
	request.Header.Set(headerSecFetchSite, secFetchSiteSameOrigin)
	var pairs []string
	for _, name := range slices.Sorted(maps.Keys(browser.cookies)) {
		pairs = append(pairs, name+"="+browser.cookies[name])
	}
	request.Header.Set("Cookie", strings.Join(pairs, "; "))
	response := mustAppResponse(browser.t, browser.app, request)
	defer func() { _ = response.Body.Close() }()
	for _, cookie := range response.Cookies() {
		if cookie.Value == "" {
			delete(browser.cookies, cookie.Name)
			continue
		}
		browser.cookies[cookie.Name] = cookie.Value
	}
	return response.StatusCode, response.Header.Get("Location")
}

func (browser *ssoBrowser) returnFromProvider() (int, string) {
	browser.t.Helper()
	return browser.send(http.MethodPost, security.OIDCCallbackPath, url.Values{"state": {browser.provider.lastState}, "code": {"provider-code"}})
}

// signIn goes to the provider and back, and fails unless a session was opened.
func (browser *ssoBrowser) signIn() {
	browser.t.Helper()
	before := browser.provider.lastState
	if status, location := browser.send(http.MethodGet, "/auth/oidc/start", nil); status != http.StatusTemporaryRedirect || !strings.HasPrefix(location, cellIdentityIssuer+"/") {
		browser.t.Fatalf("the start answers %d to %q, want the provider", status, location)
	}
	if browser.provider.lastState == before {
		browser.t.Fatal("the provider was not asked again")
	}
	browser.returnFromProvider()
	if browser.cookies[secureWireName(browser.t, authCookieName)] == "" {
		browser.t.Fatal("the provider's return opened no session")
	}
}

func (browser *ssoBrowser) sessions() []models.AuthSession {
	browser.t.Helper()
	var rows []models.AuthSession
	if err := browser.database.Order("created_at").Find(&rows).Error; err != nil {
		browser.t.Fatalf("read the sessions: %v", err)
	}
	return rows
}

func (browser *ssoBrowser) owner() models.User {
	browser.t.Helper()
	var user models.User
	if err := browser.database.First(&user).Error; err != nil {
		browser.t.Fatalf("read the owner: %v", err)
	}
	return user
}

// ASVS V7.6.1: docs/oidc.md, "Two Separate Sessions". A session opened through
// the provider has Ovumcy's own limits, whenever the person signed in there, and
// past the limit the browser has to go to the provider again.
func TestASVS_V7_6_1_ASingleSignOnSessionEndsByOvumcysLimits(t *testing.T) {
	browser := newSSOBrowser(t)
	browser.provider.claims.AuthTime = time.Now().Add(-10 * time.Hour)
	browser.signIn()

	rows := browser.sessions()
	if len(rows) != 1 {
		t.Fatalf("%d sessions after one sign-in", len(rows))
	}
	if lifetime := rows[0].ExpiresAt.Sub(rows[0].CreatedAt).Round(time.Minute); rows[0].Remembered || lifetime != 7*24*time.Hour {
		t.Fatalf("the session is remembered: %t, and lasts %s; the document says 7 days, not remembered", rows[0].Remembered, lifetime)
	}

	idle := func(unused time.Duration) (int, string) {
		t.Helper()
		if err := browser.database.Model(&models.AuthSession{}).Where("sid_hash = ?", rows[0].SIDHash).
			Update("last_seen_at", time.Now().UTC().Add(-unused)).Error; err != nil {
			t.Fatalf("age the session: %v", err)
		}
		return browser.send(http.MethodGet, "/onboarding", nil)
	}
	if status, location := idle(29 * time.Minute); status != http.StatusOK {
		t.Fatalf("after 29 minutes without use: %d to %q, want the page", status, location)
	}
	if status, location := idle(31 * time.Minute); status != http.StatusSeeOther || location != "/login" {
		t.Fatalf("after 31 minutes without use: %d to %q, want /login", status, location)
	}

	browser.signIn()
	if status, _ := browser.send(http.MethodGet, "/onboarding", nil); status != http.StatusOK {
		t.Fatalf("the new session answers %d", status)
	}
	if rows := browser.sessions(); rows[len(rows)-1].SIDHash == rows[0].SIDHash {
		t.Fatal("the ended session came back instead of a new one")
	}
}

// ASVS V6.8.4, V7.6.1: inside an open session, what needs a recent sign-in at
// the provider is refused on an older one, or on one the provider does not date.
func TestASVS_V6_8_4_ErasureNeedsARecentProviderSignIn(t *testing.T) {
	browser := newSSOBrowser(t)
	browser.signIn()
	binding, err := security.DayFormAccountBinding([]byte(testAppSecretKey), browser.owner().ID)
	if err != nil {
		t.Fatalf("bind the form to the account: %v", err)
	}

	for _, tc := range []struct {
		name     string
		signedIn time.Time
		erased   bool
	}{
		{"signed in 6 minutes ago", time.Now().Add(-6 * time.Minute), false},
		{"no auth_time", time.Time{}, false},
		{"auth_time two minutes ahead", time.Now().Add(2 * time.Minute), false},
		{"signed in a minute ago", time.Now().Add(-time.Minute), true},
		{"auth_time ahead by less than the minute allowed for clocks", time.Now().Add(30 * time.Second), true},
	} {
		if err := browser.database.Model(&models.User{}).Where("id = ?", browser.owner().ID).Update("onboarding_completed", true).Error; err != nil {
			t.Fatalf("finish onboarding: %v", err)
		}
		untouched := browser.owner().AuthSessionVersion
		browser.provider.claims.AuthTime = tc.signedIn
		browser.provider.claims.IssuedAt = time.Now()
		if status, _ := browser.send(http.MethodPost, "/api/v1/users/current/data-wipe/step-up", url.Values{dayFormAccountField: {binding}}); status != http.StatusOK {
			t.Fatalf("%s: the step-up start answers %d", tc.name, status)
		}
		browser.returnFromProvider()
		if erased := browser.owner().AuthSessionVersion != untouched; erased != tc.erased {
			t.Fatalf("%s: data erased: %t, want %t", tc.name, erased, tc.erased)
		}
	}
}
