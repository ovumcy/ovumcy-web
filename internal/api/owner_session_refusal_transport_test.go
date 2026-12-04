package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// newOwnerSessionRefusalHarness is a handler on the production wiring whose
// requests carry a session for an owner a revocation has since passed: the
// request authenticated at version v, the stored row is at v+1, as after a
// clear-data that committed between AuthRequired and the write.
func newOwnerSessionRefusalHarness(t *testing.T) (*Handler, *fiber.App, *gorm.DB, models.User) {
	t.Helper()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "ovumcy-refusal.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	manager, err := i18n.NewManager("en")
	if err != nil {
		t.Fatalf("init i18n: %v", err)
	}
	handler, err := NewHandler(testAppSecretKey, time.UTC, manager, false, newTestHandlerDependencies(database, manager))
	if err != nil {
		t.Fatalf("init handler: %v", err)
	}

	owner := createOnboardingTestUser(t, database, "refusal-transport@example.com", "StrongPass1", true)
	if err := database.Model(&models.User{}).Where("id = ?", owner.ID).
		Update("auth_session_version", gorm.Expr("auth_session_version + 1")).Error; err != nil {
		t.Fatalf("revoke the session: %v", err)
	}

	app := fiber.New()
	app.Use(handler.LanguageMiddleware)
	app.Use(func(c fiber.Ctx) error {
		stale := owner
		c.Locals(contextUserKey, &stale)
		c.SetContext(services.WithOwnerSession(c.Context(), stale.ID, stale.AuthSessionVersion))
		return c.Next()
	})
	app.Post("/api/v1/symptoms", handler.CreateSymptom)
	app.Post("/test/day-refusal", func(c fiber.Ctx) error {
		return handler.respondMappedError(c, mapDayUpsertError(services.ErrAuthSessionVersionChanged))
	})
	return handler, app, database, owner
}

// TestStaleSessionSymptomCreateAnswersSignedOutOnEveryTransport: the fenced
// catalogue write refuses the revoked session, and the answer is the signed-out
// one on each transport, never the catalogue re-rendered for a session that no
// longer exists.
func TestStaleSessionSymptomCreateAnswersSignedOutOnEveryTransport(t *testing.T) {
	cases := []struct {
		name         string
		headers      map[string]string
		wantStatus   int
		wantLocation string
		wantHXRedir  string
		wantBody     string
	}{
		{
			name:       "json",
			headers:    map[string]string{"Accept": "application/json"},
			wantStatus: http.StatusUnauthorized,
			wantBody:   `"error":"unauthorized"`,
		},
		{
			name:        "htmx",
			headers:     map[string]string{"HX-Request": "true", "Accept": "text/html"},
			wantStatus:  http.StatusOK,
			wantHXRedir: "/login",
		},
		{
			name:         "no-js form",
			headers:      map[string]string{"Accept": "text/html"},
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/login",
		},
		{
			// A script's fetch would follow a 303 to a 200 and read the refused
			// write as saved (25-timezone-sync.js, 52-dashboard.js).
			name:       "fetch without accept",
			headers:    map[string]string{},
			wantStatus: http.StatusUnauthorized,
			wantBody:   `"error":"unauthorized"`,
		},
		{
			name:       "fetch default accept",
			headers:    map[string]string{"Accept": "*/*", "X-Requested-With": "XMLHttpRequest"},
			wantStatus: http.StatusUnauthorized,
			wantBody:   `"error":"unauthorized"`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			handler, app, database, owner := newOwnerSessionRefusalHarness(t)

			request := httptest.NewRequest(http.MethodPost, "/api/v1/symptoms", strings.NewReader("name=Stale+write&icon=%E2%9C%A8"))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for key, value := range testCase.headers {
				request.Header.Set(key, value)
			}
			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer func() { _ = response.Body.Close() }()
			body := mustReadBodyString(t, response.Body)

			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("expected %d, got %d: %s", testCase.wantStatus, response.StatusCode, body)
			}
			if got := response.Header.Get("Location"); got != testCase.wantLocation {
				t.Fatalf("expected Location %q, got %q", testCase.wantLocation, got)
			}
			if got := response.Header.Get("HX-Redirect"); got != testCase.wantHXRedir {
				t.Fatalf("expected HX-Redirect %q, got %q", testCase.wantHXRedir, got)
			}
			if testCase.wantBody != "" && !strings.Contains(body, testCase.wantBody) {
				t.Fatalf("expected body to carry %s, got %s", testCase.wantBody, body)
			}
			if strings.Contains(body, "settings-symptoms") {
				t.Fatal("the catalogue was rendered for a revoked session")
			}
			assertRefusalLeavesTheSessionCookie(t, response, handler)
			if testCase.wantStatus != http.StatusUnauthorized {
				flash := decodeFlashCookieForTest(t, responseCookieValue(response.Cookies(), handler.cookieName(flashCookieSpec)))
				if flash.AuthError != unauthorizedErrorKey {
					t.Fatalf("expected the sign-in page's notice to ride flash.AuthError, got %+v", flash)
				}
			} else if cookie := responseCookie(response.Cookies(), handler.cookieName(flashCookieSpec)); cookie != nil {
				t.Fatalf("expected no flash on the 401 envelope, got Set-Cookie %q", cookie.String())
			}

			var custom int64
			if err := database.Model(&models.SymptomType{}).Where("user_id = ? AND is_builtin = ?", owner.ID, false).Count(&custom).Error; err != nil {
				t.Fatalf("count symptoms: %v", err)
			}
			if custom != 0 {
				t.Fatalf("expected the refused write to store nothing, found %d custom symptoms", custom)
			}
		})
	}
}

// assertRefusalLeavesTheSessionCookie: the refusal writes no auth Set-Cookie. A
// response that lands after the same browser was re-issued a session (the
// clear-data that revoked this request re-issues one) would otherwise drop the
// fresh cookie; the stale one is cleared by the next request's authentication.
func assertRefusalLeavesTheSessionCookie(t *testing.T, response *http.Response, handler *Handler) {
	t.Helper()
	if cookie := responseCookie(response.Cookies(), handler.cookieName(authCookieSpec)); cookie != nil {
		t.Fatalf("expected the refusal to leave the session cookie alone, got Set-Cookie %q", cookie.String())
	}
}

// TestStaleSessionDayWriteKeepsTheFragment: a day write's refusal stays the
// in-place 401 fragment, so the entry being typed is not navigated away.
func TestStaleSessionDayWriteKeepsTheFragment(t *testing.T) {
	handler, app, _, _ := newOwnerSessionRefusalHarness(t)

	request := httptest.NewRequest(http.MethodPost, "/test/day-refusal", nil)
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Accept", "text/html")
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body := mustReadBodyString(t, response.Body)

	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", response.StatusCode, body)
	}
	if got := response.Header.Get("HX-Redirect"); got != "" {
		t.Fatalf("expected no HX-Redirect on a day write, got %q", got)
	}
	if !strings.Contains(body, unauthorizedErrorKey) {
		t.Fatalf("expected the 401 fragment to carry its key, got %s", body)
	}
	assertRefusalLeavesTheSessionCookie(t, response, handler)
}
