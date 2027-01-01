package api

import (
	"context"
	"fmt"
	"go/ast"
	"go/types"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

// Evidence for the ASVS 5.0 requirements on authentication paths and on the end
// of a session.

const authPathsPassword = "StrongPass1"

func readAuthPolicyDocument(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "security", "auth-policy-and-rate-limits.md"))
	if err != nil {
		t.Fatalf("read the authentication policy: %v", err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// sessionIssuingHandlers returns every function of this package from which the
// one session token builder can be reached. It climbs the static call graph from
// the builder, so a handler that issues a session in a new way is found without
// being named here.
func sessionIssuingHandlers(t *testing.T) map[string]bool {
	t.Helper()
	const builder = "BuildAuthSessionTokenWithVersionAndSessionID"
	callers := map[*types.Func]map[*types.Func]bool{}
	var start *types.Func
	for _, site := range applicationCalls(t, loadTreeEvidence(t)) {
		declaration, ok := site.body.(*ast.FuncDecl)
		if !ok {
			continue
		}
		caller, ok := site.pkg.TypesInfo.Defs[declaration.Name].(*types.Func)
		if !ok {
			t.Fatalf("%s: no type information for the calling function", site.at)
		}
		if callers[site.callee] == nil {
			callers[site.callee] = map[*types.Func]bool{}
		}
		callers[site.callee][caller] = true
		if site.callee.Name() == builder {
			start = site.callee
		}
	}
	if start == nil {
		t.Fatalf("no call of %s found: the sweep has lost its starting point", builder)
	}

	handlers := map[string]bool{}
	seen := map[*types.Func]bool{start: true}
	for queue := []*types.Func{start}; len(queue) > 0; queue = queue[1:] {
		for caller := range callers[queue[0]] {
			if seen[caller] {
				continue
			}
			seen[caller] = true
			queue = append(queue, caller)
			if strings.HasSuffix(caller.Pkg().Path(), "/internal/api") {
				handlers[caller.Name()] = true
			}
		}
	}
	return handlers
}

var closureSuffix = regexp.MustCompile(`(\.func\d+|\.\d+)+$`)

// routeHandlerName is the function a routed handler is, or, for a closure, the
// function that built it.
func routeHandlerName(handler fiber.Handler) string {
	symbol := closureSuffix.ReplaceAllString(runtime.FuncForPC(reflect.ValueOf(handler).Pointer()).Name(), "")
	return strings.TrimSuffix(symbol[strings.LastIndex(symbol, ".")+1:], "-fm")
}

var documentedSignInRoute = regexp.MustCompile("`((?:GET|POST|PUT|PATCH|DELETE) /[^` ]*)`")

// ASVS V6.1.3, V6.3.4: the documented list of ways to get a session is complete.
// Every route of the running app whose handler can issue one is in the section,
// and the section names no route that cannot.
func TestASVS_V6_3_4_EveryRouteThatIssuesASessionIsDocumented(t *testing.T) {
	_, section, found := strings.Cut(readAuthPolicyDocument(t), "\n## Sign-in Paths\n")
	if !found {
		t.Fatal("the authentication policy has no section \"Sign-in Paths\"")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	documented := map[string]bool{}
	for _, match := range documentedSignInRoute.FindAllStringSubmatch(section, -1) {
		documented[match[1]] = true
	}

	issuing := sessionIssuingHandlers(t)
	// The query response mode is the one that registers every callback route.
	app, _, _ := newLoginRegistrationCellAppInResponseMode(t,
		loginRegistrationCell{oidc: true, loginMode: security.OIDCLoginModeHybrid, registration: services.RegistrationModeOpen},
		security.OIDCClaims{}, security.OIDCResponseModeQuery)
	routed := map[string]bool{}
	// Unfiltered, so middleware mounted on a group is read too: one that issued
	// a session would do it for every route behind it.
	for _, route := range app.GetRoutes() {
		if route.Method == http.MethodHead {
			continue
		}
		for _, handler := range route.Handlers {
			name := routeHandlerName(handler)
			if !issuing[name] {
				continue
			}
			key := route.Method + " " + route.Path
			routed[key] = true
			if !documented[key] {
				t.Errorf("%s (%s) can issue a session and is not in \"Sign-in Paths\"", key, name)
			}
		}
	}
	for _, anchor := range []string{"POST /api/v1/sessions", "POST /auth/oidc/callback", "GET /register/welcome", "PUT /api/v1/users/current/password"} {
		if !routed[anchor] {
			t.Errorf("the sweep does not see that %s issues a session: it has gone blind", anchor)
		}
	}
	if routed["GET /dashboard"] || routed["POST /api/v1/password-resets"] {
		t.Error("the sweep reports a route that issues no session: it cannot tell them apart")
	}
	for key := range documented {
		if !routed[key] {
			t.Errorf("\"Sign-in Paths\" names %s, whose handler issues no session", key)
		}
	}
}

// signInPathFixture is an account with a password, a recovery code and a linked
// provider identity, on an app that runs the real provider sign-in service.
type signInPathFixture struct {
	app          *fiber.App
	database     *gorm.DB
	provider     *cellOIDCProvider
	user         models.User
	recoveryCode string
}

func newSignInPathFixture(t *testing.T) *signInPathFixture {
	t.Helper()
	app, database, provider := newLoginRegistrationCellApp(t,
		loginRegistrationCell{oidc: true, loginMode: security.OIDCLoginModeHybrid, registration: services.RegistrationModeOpen},
		freshCellIdentityClaims(cellIdentityEmail))
	user := createOnboardingTestUser(t, database, "paths@example.com", authPathsPassword, true)
	if err := database.Create(&models.OIDCIdentity{UserID: user.ID, Issuer: cellIdentityIssuer, Subject: cellIdentitySubject, CreatedAt: time.Now()}).Error; err != nil {
		t.Fatalf("link the identity: %v", err)
	}
	return &signInPathFixture{app: app, database: database, provider: provider, user: user, recoveryCode: mustSetRecoveryCodeForUser(t, database, user.ID)}
}

func (fixture *signInPathFixture) post(t *testing.T, path string, cookie string, form url.Values) *http.Response {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	return mustAppResponse(t, fixture.app, request)
}

func (fixture *signInPathFixture) secureCookie(t *testing.T, response *http.Response, name string) string {
	t.Helper()
	wire := secureWireName(t, name)
	cookie := responseCookie(response.Cookies(), wire)
	if cookie == nil || !cellCookieIsLive(cookie) {
		return ""
	}
	return wire + "=" + cookie.Value
}

// opensTheApp reports whether the answer carries a session the app accepts.
func (fixture *signInPathFixture) opensTheApp(t *testing.T, response *http.Response) bool {
	t.Helper()
	session := fixture.secureCookie(t, response, authCookieName)
	if session == "" {
		return false
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/users/current", nil)
	request.Header.Set("Cookie", session)
	return mustAppResponse(t, fixture.app, request).StatusCode == http.StatusOK
}

func (fixture *signInPathFixture) signIn(t *testing.T, password string) *http.Response {
	t.Helper()
	return fixture.post(t, "/api/v1/sessions", "", url.Values{"email": {fixture.user.Email}, "password": {password}})
}

func (fixture *signInPathFixture) singleSignOn(t *testing.T) *http.Response {
	t.Helper()
	reply := runCellOIDCCallback(t, fixture.app, fixture.provider)
	if !reply.started {
		t.Fatal("the provider sign-in did not start")
	}
	return reply.response
}

// ASVS V6.3.4, V6.1.3: with two-factor sign-in on, no path gives a session for
// one factor. Each path is first shown to work without it, so a refusal below
// is the second factor's and not a broken fixture.
func TestASVS_V6_3_4_NoPathOpensATwoFactorAccountOnOneFactor(t *testing.T) {
	paths := []struct {
		name string
		run  func(t *testing.T, fixture *signInPathFixture) *http.Response
	}{
		{"password", func(t *testing.T, fixture *signInPathFixture) *http.Response {
			return fixture.signIn(t, authPathsPassword)
		}},
		{"single sign-on", func(t *testing.T, fixture *signInPathFixture) *http.Response {
			return fixture.singleSignOn(t)
		}},
	}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			fixture := newSignInPathFixture(t)
			if !fixture.opensTheApp(t, path.run(t, fixture)) {
				t.Fatal("control: the path does not open an account without two-factor sign-in")
			}
			secret := setupTOTPForUser(t, fixture.database, fixture.user.ID, []byte(testAppSecretKey))

			response := path.run(t, fixture)
			if fixture.secureCookie(t, response, authCookieName) != "" {
				t.Fatal("one factor issued a session cookie")
			}
			if location := response.Header.Get("Location"); location != "/auth/2fa" {
				t.Fatalf("answered with Location %q, want /auth/2fa", location)
			}
			pending := fixture.secureCookie(t, response, totpPendingCookieName)
			if wrong := fixture.post(t, "/api/v1/sessions/2fa-challenge", pending, url.Values{"code": {wrongTOTPCode(t, secret)}}); fixture.opensTheApp(t, wrong) {
				t.Fatal("a wrong code opened the account")
			}
			code, err := totp.GenerateCode(secret, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if bare := fixture.post(t, "/api/v1/sessions/2fa-challenge", "", url.Values{"code": {code}}); fixture.opensTheApp(t, bare) {
				t.Fatal("the code alone, without the first factor, opened the account")
			}
			if passed := fixture.post(t, "/api/v1/sessions/2fa-challenge", pending, url.Values{"code": {code}}); !fixture.opensTheApp(t, passed) {
				t.Fatal("control: both factors do not open the account")
			}
		})
	}

	t.Run("operator-forced reset", func(t *testing.T) {
		for _, path := range paths {
			fixture := newSignInPathFixture(t)
			setupTOTPForUser(t, fixture.database, fixture.user.ID, []byte(testAppSecretKey))
			if err := fixture.database.Model(&models.User{}).Where("id = ?", fixture.user.ID).Update("must_change_password", true).Error; err != nil {
				t.Fatal(err)
			}
			response := path.run(t, fixture)
			if fixture.secureCookie(t, response, authCookieName) != "" || fixture.secureCookie(t, response, resetPasswordCookieName) != "" {
				t.Fatalf("%s: a forced reset gave a session or a reset on one factor", path.name)
			}
			if location := response.Header.Get("Location"); location != "/auth/2fa" {
				t.Fatalf("%s: Location %q, want /auth/2fa", path.name, location)
			}
		}
	})

	t.Run("recovery code", func(t *testing.T) {
		fixture := newSignInPathFixture(t)
		setupTOTPForUser(t, fixture.database, fixture.user.ID, []byte(testAppSecretKey))
		start := func(code string, password string) string {
			return fixture.secureCookie(t, fixture.post(t, "/api/v1/password-resets", "", url.Values{
				"email": {fixture.user.Email}, "recovery_code": {code}, "password": {password},
			}), resetPasswordCookieName)
		}
		if start(fixture.recoveryCode, "") != "" || start(fixture.recoveryCode, "WrongPass1") != "" {
			t.Fatal("the recovery code alone started a reset")
		}
		if start("", authPathsPassword) != "" {
			t.Fatal("the password alone started a reset")
		}
		reset := start(fixture.recoveryCode, authPathsPassword)
		if reset == "" {
			t.Fatal("control: password and recovery code together do not start a reset")
		}
		redeemed := fixture.post(t, "/api/v1/password-resets/redeem", reset, url.Values{"password": {"EvenStronger2"}, "confirm_password": {"EvenStronger2"}})
		if !fixture.opensTheApp(t, redeemed) {
			t.Fatal("control: the completed reset does not open the account")
		}
	})

	t.Run("after sign-up", func(t *testing.T) {
		for _, enrolled := range []bool{false, true} {
			fixture := newSignInPathFixture(t)
			const email = "newcomer@example.com"
			pickup := fixture.secureCookie(t, mustAppResponse(t, fixture.app, registerRequest(email)), registerPickupCookieName)
			if pickup == "" {
				t.Fatal("sign-up handed out no one-time cookie")
			}
			// The flag alone, without the session-version bump that enrollment
			// makes, so the version check cannot answer for the factor check.
			if err := fixture.database.Model(&models.User{}).Where("email = ?", email).Update("totp_enabled", enrolled).Error; err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
			request.Header.Set("Cookie", pickup)
			response := mustAppResponse(t, fixture.app, request)
			if issued := fixture.secureCookie(t, response, authCookieName) != ""; issued == enrolled {
				t.Fatalf("two-factor sign-in on: %t, session issued: %t", enrolled, issued)
			}
		}
	})
}

// documentedAttemptLimit reads "<label>: N failures / ..." from the policy.
func documentedAttemptLimit(t *testing.T, label string) int {
	t.Helper()
	match := regexp.MustCompile(`(?m)^- ` + regexp.QuoteMeta(label) + `[^:\n]*: (\d+) failures / `).FindStringSubmatch(readAuthPolicyDocument(t))
	if match == nil {
		t.Fatalf("the policy states no limit for %q", label)
	}
	limit, err := strconv.Atoi(match[1])
	if err != nil {
		t.Fatal(err)
	}
	return limit
}

// ASVS V6.3.1: each credential check stops at the number of failures the policy
// states, and then refuses the correct credential from that client too. The
// budgets are the application's own; the per-address limits of the server in
// front of it are not part of this app.
func TestASVS_V6_3_1_GuessingStopsAtTheDocumentedLimit(t *testing.T) {
	refused := func(response *http.Response) bool { return response.StatusCode == http.StatusTooManyRequests }
	newContext := func(t *testing.T) settingsSecurityTestContext {
		return newSettingsSecurityTestContext(t, "guessing@example.com")
	}
	jsonAnswer := map[string]string{"Accept": "application/json"}
	signIn := func(t *testing.T, ctx settingsSecurityTestContext, email string, password string) *http.Response {
		return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/sessions", url.Values{"email": {email}, "password": {password}}, jsonAnswer)
	}

	for _, tc := range []struct {
		name  string
		label string
		// prepare returns one attempt; correct selects the right credential.
		prepare func(t *testing.T) func(attempt int, correct bool) *http.Response
	}{
		{"one account", "Login attempts", func(t *testing.T) func(int, bool) *http.Response {
			ctx := newContext(t)
			return func(attempt int, correct bool) *http.Response {
				if correct {
					return signIn(t, ctx, ctx.user.Email, authPathsPassword)
				}
				return signIn(t, ctx, ctx.user.Email, fmt.Sprintf("WrongPass%d", attempt))
			}
		}},
		{"one password over many accounts", "Login attempts", func(t *testing.T) func(int, bool) *http.Response {
			ctx := newContext(t)
			return func(attempt int, correct bool) *http.Response {
				if correct {
					return signIn(t, ctx, ctx.user.Email, authPathsPassword)
				}
				return signIn(t, ctx, fmt.Sprintf("other%d@example.com", attempt), authPathsPassword)
			}
		}},
		{"recovery code", "Recovery-code redemption", func(t *testing.T) func(int, bool) *http.Response {
			ctx := newContext(t)
			code := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
			return func(attempt int, correct bool) *http.Response {
				password := authPathsPassword
				if !correct {
					password = fmt.Sprintf("WrongPass%d", attempt)
				}
				return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/password-resets", url.Values{
					"email": {ctx.user.Email}, "recovery_code": {code}, "password": {password},
				}, jsonAnswer)
			}
		}},
		{"authenticator code", "TOTP login challenge", func(t *testing.T) func(int, bool) *http.Response {
			ctx := newContext(t)
			secret := setupTOTPForUser(t, ctx.database, ctx.user.ID, []byte(testAppSecretKey))
			pending := sealTOTPPendingCookieForTest(t, []byte(testAppSecretKey), ctx.user.ID, false)
			return func(_ int, correct bool) *http.Response {
				code := wrongTOTPCode(t, secret)
				if correct {
					var err error
					if code, err = totp.GenerateCode(secret, time.Now()); err != nil {
						t.Fatal(err)
					}
				}
				return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/sessions/2fa-challenge", url.Values{"code": {code}}, map[string]string{
					"Accept": "application/json", "Cookie": joinCookieHeader(pending, cookiePair(ctx.csrfCookie)),
				})
			}
		}},
		{"password on a signed-in session", "Settings re-authentication", func(t *testing.T) func(int, bool) *http.Response {
			ctx := newContext(t)
			return func(attempt int, correct bool) *http.Response {
				password := authPathsPassword
				if !correct {
					password = fmt.Sprintf("WrongPass%d", attempt)
				}
				return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/data-wipe/validate", url.Values{"password": {password}}, jsonAnswer)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit := documentedAttemptLimit(t, tc.label)
			if control := tc.prepare(t)(0, true); control.StatusCode >= http.StatusBadRequest {
				t.Fatalf("control: the correct credential is answered %d", control.StatusCode)
			}
			attempt := tc.prepare(t)
			for failure := 1; failure <= limit; failure++ {
				if response := attempt(failure, false); refused(response) || response.StatusCode < http.StatusBadRequest {
					t.Fatalf("failure %d of %d is answered %d", failure, limit, response.StatusCode)
				}
			}
			if response := attempt(0, true); !refused(response) {
				t.Fatalf("after the %d documented failures the check still runs: %d, want 429", limit, response.StatusCode)
			}
		})
	}
}

func authPathsSessionToken(t *testing.T, user models.User, lifetime time.Duration, issued time.Time) (cookie string, sessionID string) {
	t.Helper()
	authService := services.NewAuthService(nil)
	authService.ConfigureSessionEpoch(testAuthSessionEpoch)
	token, sessionID, err := authService.BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), user.ID, user.Role, user.AuthSessionVersion, lifetime, issued)
	if err != nil {
		t.Fatalf("build a session token: %v", err)
	}
	return authCookieName + "=" + sealAuthCookieTokenForTest(t, token), sessionID
}

// ASVS V7.3.2, V9.2.1: a session ends at its absolute lifetime however recently
// it was used, and using it does not move that end.
func TestASVS_V7_3_2_ASessionInUseEndsAtItsAbsoluteLifetime(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lifetime time.Duration
		days     int
	}{
		{"ordinary", defaultAuthTokenTTL, 7},
		{"remembered", rememberAuthTokenTTL, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if want := time.Duration(tc.days) * 24 * time.Hour; tc.lifetime != want {
				t.Fatalf("lifetime %s, documented %s", tc.lifetime, want)
			}
			app, database := newOnboardingTestApp(t)
			user := createOnboardingTestUser(t, database, "absolute@example.com", authPathsPassword, true)
			now := time.Now()
			open := func(cookie string) *http.Response {
				request := httptest.NewRequest(http.MethodGet, "/api/v1/users/current", nil)
				request.Header.Set("Cookie", cookie)
				return mustAppResponse(t, app, request)
			}

			live, _ := authPathsSessionToken(t, user, tc.lifetime, now.Add(-tc.lifetime+time.Minute))
			last := open(live)
			if last.StatusCode != http.StatusOK {
				t.Fatalf("control: a minute before its end the session answers %d", last.StatusCode)
			}
			if renewed := responseCookie(last.Cookies(), authCookieName); renewed != nil {
				t.Fatalf("an ordinary request re-issued the session cookie: %#v", renewed)
			}

			// The registry row says the session was used just now, so the idle
			// limit has nothing against it.
			ended, endedID := authPathsSessionToken(t, user, tc.lifetime, now.Add(-tc.lifetime-time.Second))
			row := services.IssuedAuthSession(user.ID, endedID, user.AuthSessionVersion, now, tc.lifetime)
			if err := database.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			if response := open(ended); response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("a session past its lifetime answers %d, want 401", response.StatusCode)
			}
		})
	}
}

// ASVS V7.4.2: deleting an account ends every session it had, on every device,
// and everything half-finished that could still become one. There is no other
// way to close an account: the product has no "disabled" state.
func TestASVS_V7_4_2_DeletingAnAccountEndsEverySession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		delete func(t *testing.T, ctx settingsSecurityTestContext)
	}{
		{"by its owner", func(t *testing.T, ctx settingsSecurityTestContext) {
			response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current", url.Values{"password": {authPathsPassword}}, map[string]string{"Accept": "application/json"})
			if response.StatusCode != http.StatusOK {
				t.Fatalf("delete the account: %d", response.StatusCode)
			}
		}},
		{"by the operator", func(t *testing.T, ctx settingsSecurityTestContext) {
			operator := services.NewOperatorUserService(db.NewUserRepository(ctx.database), nil)
			shown, err := operator.GetUserByID(context.Background(), ctx.user.ID)
			if err != nil {
				t.Fatalf("look up the account: %v", err)
			}
			if err := operator.DeleteShownUser(context.Background(), shown); err != nil {
				t.Fatalf("delete the account: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newSettingsSecurityTestContext(t, "deleted@example.com")
			neighbour := createOnboardingTestUser(t, ctx.database, "stays@example.com", authPathsPassword, true)
			remembered, _ := authPathsSessionToken(t, ctx.user, rememberAuthTokenTTL, time.Now())
			sessions := map[string]string{"this device": ctx.authCookie, "another device": remembered}
			neighbourSession, _ := authPathsSessionToken(t, neighbour, defaultAuthTokenTTL, time.Now())
			answers := func(cookie string) int {
				request := httptest.NewRequest(http.MethodGet, "/api/v1/users/current", nil)
				request.Header.Set("Cookie", cookie)
				return mustAppResponse(t, ctx.app, request).StatusCode
			}
			for device, cookie := range sessions {
				if got := answers(cookie); got != http.StatusOK {
					t.Fatalf("control: %s answers %d before the deletion", device, got)
				}
			}
			var stored models.User
			if err := ctx.database.First(&stored, ctx.user.ID).Error; err != nil {
				t.Fatal(err)
			}
			reset := authPathsResetCookie(t, stored)

			tc.delete(t, ctx)

			for device, cookie := range sessions {
				if got := answers(cookie); got != http.StatusUnauthorized {
					t.Errorf("%s answers %d after the deletion, want 401", device, got)
				}
			}
			if got := answers(neighbourSession); got != http.StatusOK {
				t.Errorf("another account's session answers %d: the deletion reached it", got)
			}
			redeem := func(cookie string) (status int, session string) {
				response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/password-resets/redeem",
					url.Values{"password": {"EvenStronger2"}, "confirm_password": {"EvenStronger2"}}, map[string]string{
						"Accept": "application/json", "Cookie": joinCookieHeader(resetPasswordCookieName+"="+cookie, cookiePair(ctx.csrfCookie)),
					})
				return response.StatusCode, responseCookieValue(response.Cookies(), authCookieName)
			}
			if status, session := redeem(reset); session != "" || status == http.StatusForbidden {
				t.Errorf("a reset started before the deletion: status %d, session opened: %t", status, session != "")
			}
			var kept models.User
			if err := ctx.database.First(&kept, neighbour.ID).Error; err != nil {
				t.Fatal(err)
			}
			if status, session := redeem(authPathsResetCookie(t, kept)); session == "" {
				t.Fatalf("control: the same kind of reset on a kept account opens no session: %d", status)
			}

			// The same address signed up again is a new account: it must not
			// inherit the old one's sessions through a reused id.
			again := createOnboardingTestUser(t, ctx.database, ctx.user.Email, authPathsPassword, true)
			if again.ID == ctx.user.ID {
				t.Errorf("the new account took the deleted one's id %d", again.ID)
			}
			for device, cookie := range sessions {
				if got := answers(cookie); got != http.StatusUnauthorized {
					t.Errorf("%s answers %d once the address is registered again, want 401", device, got)
				}
			}
		})
	}
}

// ASVS V6.5.1: a recovery code completes one password reset. Until then it can
// open the reset page again, but once one reset is done neither the code nor any
// other page it opened changes the password.
func TestASVS_V6_5_1_ARecoveryCodeCompletesOnePasswordReset(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "recovery-once@example.com", authPathsPassword, true)
	code := mustSetRecoveryCodeForUser(t, database, user.ID)

	first := requestResetCookieByRecoveryCode(t, app, resetPasswordCookieName, user.Email, code, authPathsPassword)
	second := requestResetCookieByRecoveryCode(t, app, resetPasswordCookieName, user.Email, code, authPathsPassword)

	const chosen = "EvenStronger2"
	if response := redeemResetCookie(t, app, resetPasswordCookieName, first, chosen); response.StatusCode != http.StatusOK {
		t.Fatalf("the first reset answers %d", response.StatusCode)
	}
	stored := func() models.User {
		t.Helper()
		var row models.User
		if err := database.First(&row, user.ID).Error; err != nil {
			t.Fatalf("read the account: %v", err)
		}
		return row
	}
	done := stored()

	if response := redeemResetCookie(t, app, resetPasswordCookieName, second, "AnotherStrong3"); response.StatusCode < http.StatusBadRequest {
		t.Errorf("a second page opened by the same code answers %d", response.StatusCode)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets", strings.NewReader(url.Values{
		"email": {user.Email}, "recovery_code": {code}, "password": {chosen},
	}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := mustAppResponse(t, app, request)
	if cookie := responseCookie(response.Cookies(), resetPasswordCookieName); cookie != nil && cookie.Value != "" {
		t.Error("the used code opened another reset")
	}
	if after := stored(); after.PasswordHash != done.PasswordHash || after.AuthSessionVersion != done.AuthSessionVersion {
		t.Error("the used code changed the account again")
	}
}

func authPathsResetCookie(t *testing.T, user models.User) string {
	t.Helper()
	token, err := services.BuildPasswordResetToken([]byte(testAppSecretKey), user.ID, user.PasswordHash, user.AuthSessionVersion, testAuthSessionEpoch, services.PasswordResetTokenPurposeRecovery, resetTokenTTL, time.Now())
	if err != nil {
		t.Fatalf("build a reset token: %v", err)
	}
	return mustSealResetCookieValueForTest(t, []byte(testAppSecretKey), token)
}
