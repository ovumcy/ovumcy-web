package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

func ageAuthSessions(t *testing.T, database *gorm.DB, userID uint, unused time.Duration) {
	t.Helper()
	result := database.Model(&models.AuthSession{}).Where("user_id = ?", userID).Update("last_seen_at", time.Now().UTC().Add(-unused))
	if result.Error != nil || result.RowsAffected == 0 {
		t.Fatalf("age the sessions of %d: %d rows, %v", userID, result.RowsAffected, result.Error)
	}
}

func TestSetSessionIdleTimeoutsRefusesOutOfRange(t *testing.T) {
	handler := &Handler{authService: services.NewAuthService(nil)}
	for name, tc := range map[string]struct {
		ordinary, remembered time.Duration
		wantErr              bool
	}{
		"both off":              {},
		"shortest":              {ordinary: SessionIdleTimeoutMin, remembered: SessionIdleTimeoutMin},
		"longest":               {ordinary: SessionIdleTimeoutMax, remembered: RememberMeIdleTimeoutMax},
		"ordinary too short":    {ordinary: SessionIdleTimeoutMin - time.Second, wantErr: true},
		"ordinary too long":     {ordinary: SessionIdleTimeoutMax + time.Second, wantErr: true},
		"ordinary negative":     {ordinary: -time.Hour, wantErr: true},
		"remembered too short":  {remembered: SessionIdleTimeoutMin - time.Second, wantErr: true},
		"remembered too long":   {remembered: RememberMeIdleTimeoutMax + time.Second, wantErr: true},
		"remembered past seven": {remembered: 8 * 24 * time.Hour},
	} {
		if err := handler.SetSessionIdleTimeouts(tc.ordinary, tc.remembered); (err != nil) != tc.wantErr {
			t.Errorf("%s: err=%v, want refused=%v", name, err, tc.wantErr)
		}
	}
}

// ASVS V7.3.1, V7.1.1 (WEB-648): through the shipped defaults, a sign-in unused
// for 30 minutes is refused, a remembered one only after 7 days, and the refusal
// retracts the cookie and says why in the audit stream.
func TestASVS_V7_3_1_DefaultIdleTimeoutsEndAnUnusedSession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rememberMe bool
		unused     time.Duration
		wantOpen   bool
	}{
		{name: "ordinary, 29 minutes", unused: 29 * time.Minute, wantOpen: true},
		{name: "ordinary, 31 minutes", unused: 31 * time.Minute},
		{name: "remembered, 6 days", rememberMe: true, unused: 6 * 24 * time.Hour, wantOpen: true},
		{name: "remembered, 7 days", rememberMe: true, unused: 7*24*time.Hour + time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true})
			user := createOnboardingTestUser(t, database, "idle-default@example.com", "StrongPass1", true)
			cookie := issueIdleTestCookie(t, user, tc.rememberMe)

			open := func() (*http.Response, string) {
				request := httptest.NewRequest(http.MethodGet, "/settings", nil)
				request.Header.Set("Cookie", cookie)
				return captureAuditedRequest(t, app, request)
			}
			if first, _ := open(); first.StatusCode != http.StatusOK {
				t.Fatalf("control: a fresh session answers %d", first.StatusCode)
			}
			ageAuthSessions(t, database, user.ID, tc.unused)

			response, logged := open()
			if got := response.StatusCode == http.StatusOK; got != tc.wantOpen {
				t.Fatalf("after %s unused: status %d, want open=%v", tc.unused, response.StatusCode, tc.wantOpen)
			}
			if tc.wantOpen {
				return
			}
			if cleared := responseCookie(response.Cookies(), authCookieName); cleared == nil || cleared.Value != "" {
				t.Fatalf("the refused session keeps its cookie: %#v", cleared)
			}
			if !strings.Contains(logged, `reason="idle timeout"`) {
				t.Fatalf("the audit line does not name the idle timeout: %q", logged)
			}
			if again, _ := open(); again.StatusCode == http.StatusOK {
				t.Fatal("the ended session was accepted on its next request")
			}
		})
	}
}

// ASVS V7.4.1 (WEB-648): "Log out" on a page left open past the idle limit is a
// whole sign-out on both routes: the account's other sessions end, the browser
// caches go, and the provider sign-out starts. Control: any other request of the
// same idle session is refused.
func TestASVS_V7_4_1_SignOutPastTheIdleLimitIsAWholeSignOut(t *testing.T) {
	logoutState := services.OIDCLogoutState{
		EndSessionEndpoint:    testOIDCIssuerURL + "/oidc/logout",
		IDTokenHint:           "idle-id-token",
		PostLogoutRedirectURL: testOIDCPostLogoutRedirectURL,
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/logout"},
		{http.MethodDelete, "/api/v1/sessions/current"},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			app, database := newOnboardingTestAppWithOptions(t, providerLogoutTestAppOptions())
			user := createOnboardingTestUser(t, database, "idle-logout@example.com", "StrongPass1", true)
			authCookie := loginAndExtractAuthCookieWithCSRF(t, app, user.Email, "StrongPass1")
			logoutState.UserID = user.ID
			persistOIDCLogoutStateForAuthCookie(t, database, authCookie, logoutState)
			csrfCookie, csrfToken := mustCSRFPairForAuthCookie(t, app, authCookie)
			before := storedSessionVersion(t, database, user.ID)
			ageAuthSessions(t, database, user.ID, 31*time.Minute)

			form := url.Values{"csrf_token": {csrfToken}}
			request := httptest.NewRequest(route.method, route.path, strings.NewReader(form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.Header.Set("Cookie", joinCookieHeader(authCookie, cookiePair(csrfCookie), languageCookieName+"=ru"))
			response := mustAppResponse(t, app, request)

			assertStatusCode(t, response, http.StatusSeeOther)
			if location := response.Header.Get("Location"); location != oidcLogoutBridgePath {
				t.Errorf("redirected to %q, want the provider sign-out at %q", location, oidcLogoutBridgePath)
			}
			if got := response.Header.Get(headerClearSiteData); got != clearSiteDataCache {
				t.Errorf("Clear-Site-Data = %q, want %q", got, clearSiteDataCache)
			}
			for _, name := range []string{authCookieName, languageCookieName} {
				if cleared := responseCookie(response.Cookies(), name); cleared == nil || cleared.Value != "" {
					t.Errorf("%s is not retracted: %#v", name, cleared)
				}
			}
			if after := storedSessionVersion(t, database, user.ID); after != before+1 {
				t.Errorf("session version %d, want %d: the other sessions are still signed in", after, before+1)
			}
		})
	}

	t.Run("control", func(t *testing.T) {
		app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
		user := createOnboardingTestUser(t, database, "idle-logout-control@example.com", "StrongPass1", true)
		cookie := issueIdleTestCookie(t, user, false)
		open := func() int {
			request := httptest.NewRequest(http.MethodGet, "/settings", nil)
			request.Header.Set("Cookie", cookie)
			return mustAppResponse(t, app, request).StatusCode
		}
		if status := open(); status != http.StatusOK {
			t.Fatalf("a fresh session answers %d", status)
		}
		ageAuthSessions(t, database, user.ID, 31*time.Minute)
		if status := open(); status == http.StatusOK {
			t.Fatal("an idle session opened a page")
		}
	})
}

// ASVS V16.2.1: the audit line of a sign-out says when the session was already
// past its idle limit, on the success and on a refused write alike. Control: a
// sign-out inside the limit carries no such field.
func TestASVS_V16_2_1_ASignOutPastTheIdleLimitIsMarkedInTheAuditStream(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unused     time.Duration
		failWrite  bool
		wantStatus string
		wantIdle   bool
	}{
		{name: "inside the limit", unused: 5 * time.Minute, wantStatus: "success"},
		{name: "past the limit", unused: 31 * time.Minute, wantStatus: "success", wantIdle: true},
		{name: "past the limit, write refused", unused: 31 * time.Minute, failWrite: true, wantStatus: "failure", wantIdle: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true, enableCSRF: true})
			user := createOnboardingTestUser(t, database, "idle-audit@example.com", "StrongPass1", true)
			authCookie := loginAndExtractAuthCookieWithCSRF(t, app, user.Email, "StrongPass1")
			csrfCookie, csrfToken := mustCSRFPairForAuthCookie(t, app, authCookie)
			ageAuthSessions(t, database, user.ID, tc.unused)
			if tc.failWrite {
				if err := database.Exec(`CREATE TRIGGER fail_signout BEFORE UPDATE ON users BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
					t.Fatal(err)
				}
			}

			request := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(url.Values{"csrf_token": {csrfToken}}.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.Header.Set("Cookie", joinCookieHeader(authCookie, cookiePair(csrfCookie)))
			_, logged := captureAuditedRequest(t, app, request)

			line := securityEventLine(t, logged, "auth.logout", tc.wantStatus)
			if got := strings.Contains(line, `idle="true"`); got != tc.wantIdle {
				t.Fatalf("idle mark = %v, want %v in %q", got, tc.wantIdle, line)
			}
		})
	}
}

func storedSessionVersion(t *testing.T, database *gorm.DB, userID uint) int {
	t.Helper()
	var user models.User
	if err := database.First(&user, userID).Error; err != nil {
		t.Fatal(err)
	}
	return user.AuthSessionVersion
}

func issueIdleTestCookie(t *testing.T, user models.User, rememberMe bool) string {
	t.Helper()
	lifetime := defaultAuthTokenTTL
	if rememberMe {
		lifetime = rememberAuthTokenTTL
	}
	authService := services.NewAuthService(nil)
	authService.ConfigureSessionEpoch(testAuthSessionEpoch)
	token, _, err := authService.BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), user.ID, user.Role, user.AuthSessionVersion, lifetime, time.Now())
	if err != nil {
		t.Fatalf("build auth session token: %v", err)
	}
	return authCookieName + "=" + sealAuthCookieTokenForTest(t, token)
}

// The devices list says "currently signed in", so a device past its idle limit
// is not on it. Control: the same device before it idles.
func TestASVS_V7_3_1_AnIdleDeviceLeavesTheSignedInList(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "idle-list@example.com")
	hash := seedOtherDevice(t, ctx.database, ctx.user)
	if _, hashes := settingsPageSessionHashes(t, ctx, ctx.authCookie); len(hashes) != 1 || hashes[0] != hash {
		t.Fatalf("control: listed devices %v, want %s", hashes, hash)
	}
	if err := ctx.database.Model(&models.AuthSession{}).Where("sid_hash = ?", hash).Update("last_seen_at", time.Now().UTC().Add(-31*time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	if _, hashes := settingsPageSessionHashes(t, ctx, ctx.authCookie); len(hashes) != 0 {
		t.Fatalf("an idle device is still listed: %v", hashes)
	}
}
