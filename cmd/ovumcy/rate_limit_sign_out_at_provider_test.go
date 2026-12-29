package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

const (
	signOutBridgePath   = "/auth/oidc/logout"
	signOutRedirectPath = "/auth/oidc/logout/redirect"
	signOutProvider     = "https://id.example.com"
)

// newProviderSignOutStack is the production stack of an instance whose sign-out
// goes on to the provider, with a sign-in budget of loginMax.
func newProviderSignOutStack(t *testing.T, loginMax int) (*fiber.App, *gorm.DB) {
	t.Helper()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "sign-out.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if sqlDB, err := database.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	oidc := security.OIDCConfig{
		Enabled: true, IssuerURL: signOutProvider, ClientID: "ovumcy", ClientSecret: "test-client-secret",
		RedirectURL: "https://tracker.example.com/auth/oidc/callback", LoginMode: security.OIDCLoginModeHybrid,
		LogoutMode: security.OIDCLogoutModeProvider, PostLogoutRedirectURL: "https://tracker.example.com/login",
	}
	limits := uniformRateLimits(t, 1000, time.Minute)
	limits.LoginMax = loginMax
	config := runtimeConfig{
		SecretKey: rateLimitTestHandlerSecretKey, Location: time.UTC, DefaultLanguage: "en",
		RememberMeTTLDays: 30, RateLimits: limits, OIDC: oidc,
	}
	i18nManager := newRateLimitTestI18nManager(t)
	handler, err := newHandlerFromConfig(config, i18nManager, bootstrap.BuildDependencies(
		db.NewRepositories(database), []byte(rateLimitTestSecretKey), i18nManager, bootstrap.Options{
			AuthSessionEpoch: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			RegistrationMode: services.RegistrationModeOpen,
			OIDCConfig:       oidc,
			LoginAttempts:    bootstrap.AttemptLimit{Max: 8, Window: 15 * time.Minute},
			RecoveryAttempts: bootstrap.AttemptLimit{Max: 8, Window: time.Hour},
			LogoutAttempts:   &bootstrap.AttemptLimit{},
		}))
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}
	return newFiberApp(config, handler), database
}

// signOutTowardsProvider signs an owner in, stores what a provider sign-in would
// have stored for that session, and signs out. It returns the cookies the
// browser holds for the two loads that follow.
func signOutTowardsProvider(t *testing.T, app *fiber.App, database *gorm.DB, email string) string {
	t.Helper()

	authCookie := loginOnProductionStack(t, app, database, email)
	session := sessionInAuthCookie(t, authCookie)
	states := services.NewOIDCLogoutStateService(db.NewRepositories(database).OIDCLogout, []byte(rateLimitTestSecretKey))
	if err := states.Save(context.Background(), session.SessionID, services.OIDCLogoutState{
		UserID: session.UserID, EndSessionEndpoint: signOutProvider + "/logout",
		IDTokenHint: "raw-id-token", PostLogoutRedirectURL: "https://tracker.example.com/login",
	}, time.Now()); err != nil {
		t.Fatalf("store the provider sign-out state: %v", err)
	}

	token, csrfCookie := issueCSRFFormCredentials(t, app)
	form := url.Values{"csrf_token": {token}}
	request := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", authCookie+"; "+csrfCookie)
	response := mustRateLimitedResponse(t, app, request)
	if location := response.Header.Get("Location"); response.StatusCode != http.StatusSeeOther || location != signOutBridgePath {
		t.Fatalf("sign-out answered %d to %q, want 303 to %s", response.StatusCode, location, signOutBridgePath)
	}
	pairs := make([]string, 0, 2)
	for _, cookie := range response.Cookies() {
		if strings.Contains(cookie.Name, "oidc") && cookie.Value != "" {
			pairs = append(pairs, cookie.Name+"="+cookie.Value)
		}
	}
	if len(pairs) != 2 {
		t.Fatalf("sign-out left %d provider cookies, want the bridge and the binder", len(pairs))
	}
	return strings.Join(pairs, "; ")
}

func sessionInAuthCookie(t *testing.T, authCookie string) *services.AuthSessionClaims {
	t.Helper()

	sealed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(authCookie, "ovumcy_auth=v2."))
	if err != nil {
		t.Fatalf("decode the session cookie: %v", err)
	}
	cipher, err := security.NewSecureCookieCipher([]byte(rateLimitTestHandlerSecretKey))
	if err != nil {
		t.Fatalf("build the cookie cipher: %v", err)
	}
	token, err := cipher.Open(sealed, []byte("ovumcy.cookie.ovumcy_auth"))
	if err != nil {
		t.Fatalf("open the session cookie: %v", err)
	}
	claims, err := services.ParseAuthSessionToken([]byte(rateLimitTestHandlerSecretKey), string(token), time.Now())
	if err != nil {
		t.Fatalf("read the session token: %v", err)
	}
	return claims
}

func loadSSORoute(t *testing.T, app *fiber.App, path string, cookies string) *http.Response {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Sec-Fetch-Mode", "navigate")
	request.Header.Set("Sec-Fetch-Dest", "document")
	request.Header.Set("Accept", "application/json")
	if cookies != "" {
		request.Header.Set("Cookie", cookies)
	}
	return mustRateLimitedResponse(t, app, request)
}

func spendSignInBudget(t *testing.T, app *fiber.App, loginMax int) {
	t.Helper()

	for range loginMax {
		if response := loadSSORoute(t, app, security.OIDCCallbackPath, ""); response.StatusCode == http.StatusTooManyRequests {
			t.Fatal("the budget was spent before this test spent it")
		}
	}
	if response := loadSSORoute(t, app, security.OIDCCallbackPath, ""); response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("callback past the budget answered %d, want 429", response.StatusCode)
	}
}

func TestASignOutReachesTheProviderWithTheSignInBudgetSpent(t *testing.T) {
	const loginMax = 2
	app, database := newProviderSignOutStack(t, loginMax)
	cookies := signOutTowardsProvider(t, app, database, "sign-out-budget@example.com")
	spendSignInBudget(t, app, loginMax)

	bridge := loadSSORoute(t, app, signOutBridgePath, cookies)
	if bridge.StatusCode != http.StatusOK || !strings.Contains(string(mustReadAll(t, bridge)), signOutRedirectPath) {
		t.Fatalf("sign-out page answered %d, want the hop to %s", bridge.StatusCode, signOutRedirectPath)
	}
	redirect := loadSSORoute(t, app, signOutRedirectPath, cookies)
	if location := redirect.Header.Get("Location"); redirect.StatusCode != http.StatusSeeOther || !strings.HasPrefix(location, signOutProvider+"/logout?") {
		t.Fatalf("sign-out answered %d to %q, want 303 to the provider", redirect.StatusCode, location)
	}

	if response := loadSSORoute(t, app, security.OIDCCallbackPath, cookies); response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("callback with the sign-out cookies answered %d, want 429: only the sign-out is uncounted", response.StatusCode)
	}
}

// A sign-out is not a sign-in attempt, so it takes none from the owner either.
func TestASignOutAtTheProviderSpendsNoSignInAttempt(t *testing.T) {
	const loginMax = 1
	app, database := newProviderSignOutStack(t, loginMax)
	cookies := signOutTowardsProvider(t, app, database, "sign-out-uncounted@example.com")
	for _, path := range append([]string{signOutBridgePath}, routableSpellings(signOutBridgePath)...) {
		if response := loadSSORoute(t, app, path, cookies); response.StatusCode != http.StatusOK {
			t.Fatalf("%s answered %d, want 200", path, response.StatusCode)
		}
	}
	spendSignInBudget(t, app, loginMax)
}

// Without the cookie a sign-out wrote, bound to this browser, the two routes
// are ordinary SSO requests and are counted.
func TestSignOutRoutesWithoutTheSignOutCookieAreCounted(t *testing.T) {
	const loginMax = 2
	seedApp, seedDatabase := newProviderSignOutStack(t, loginMax)
	cookies := signOutTowardsProvider(t, seedApp, seedDatabase, "sign-out-counted@example.com")
	bridge, binder, _ := strings.Cut(cookies, "; ")
	if !strings.HasPrefix(bridge, "ovumcy_oidc_logout_bridge=") {
		bridge, binder = binder, bridge
	}

	for name, presented := range map[string]string{
		"no cookie":              "",
		"a forged cookie":        "ovumcy_oidc_logout_bridge=v2.Zm9yZ2Vk; " + binder,
		"another browser's":      bridge,
		"only the browser's own": binder,
	} {
		for _, path := range []string{signOutBridgePath, signOutRedirectPath} {
			t.Run(name+" "+path, func(t *testing.T) {
				app, _ := newProviderSignOutStack(t, loginMax)
				for range loginMax {
					if response := loadSSORoute(t, app, path, presented); response.StatusCode != http.StatusSeeOther {
						t.Fatalf("answered %d inside the budget, want 303", response.StatusCode)
					}
				}
				if response := loadSSORoute(t, app, path, presented); response.StatusCode != http.StatusTooManyRequests {
					t.Fatalf("answered %d past the budget, want 429", response.StatusCode)
				}
			})
		}
	}
}
