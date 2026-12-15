package main

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
)

func firstEmbeddedStaticFile(t *testing.T) string {
	t.Helper()

	var found string
	err := fs.WalkDir(embeddedStaticAssets(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || found != "" || entry.IsDir() {
			return err
		}
		found = path
		return fs.SkipAll
	})
	if err != nil || found == "" {
		t.Fatalf("no embedded static file found: %v", err)
	}
	return found
}

func csrfCookieSet(response *http.Response) bool {
	name := api.CSRFCookieWireName(false) + "="
	for _, value := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(value, name) {
			return true
		}
	}
	return false
}

func TestCacheableStaticAndHealthProbesMintNoCSRFCookie(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)
	asset := "/static/" + firstEmbeddedStaticFile(t)

	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, "/healthz"},
		{http.MethodHead, "/healthz"},
		{http.MethodGet, "/readyz"},
		{http.MethodGet, asset},
		{http.MethodGet, asset + "?v=deadbeef"},
		{http.MethodHead, asset},
	} {
		response, err := app.Test(httptest.NewRequest(probe.method, probe.path, nil))
		if err != nil {
			t.Fatalf("%s %s: %v", probe.method, probe.path, err)
		}
		if cookies := response.Header.Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("%s %s must set no cookie, got %v", probe.method, probe.path, cookies)
		}
	}

	// A page that renders a form keeps its cookie, and so does the NotFound
	// page a missing /static path falls through to.
	for _, path := range []string{"/login", "/static/no-such-asset.js"} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if !csrfCookieSet(response) {
			t.Fatalf("GET %s must still mint the CSRF cookie its form needs", path)
		}
	}
}

func TestIsCookielessPublicReadRefusesEverythingButSafeReadsOfRealFiles(t *testing.T) {
	asset := "/static/" + firstEmbeddedStaticFile(t)
	for _, refused := range []struct{ method, path string }{
		{http.MethodPost, "/healthz"},
		{http.MethodPost, asset},
		{http.MethodOptions, "/readyz"},
		{http.MethodGet, "/static/"},
		{http.MethodGet, "/static/no-such-asset.js"},
		{http.MethodGet, "/static/../go.mod"},
		{http.MethodGet, "/static//" + strings.TrimPrefix(asset, "/static/")},
		{http.MethodGet, "/healthz/extra"},
		{http.MethodGet, "/login"},
	} {
		if isCookielessPublicRead(refused.method, refused.path) {
			t.Fatalf("%s %s must not skip the CSRF middleware", refused.method, refused.path)
		}
	}
}

func TestImportJSONPathNamesARegisteredRoute(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)
	for _, route := range app.GetRoutes() {
		if route.Method == fiber.MethodPost && route.Path == importJSONPath {
			return
		}
	}
	t.Fatalf("no POST route registered at %s; the large body cap points nowhere", importJSONPath)
}

func TestRequestBodyLimitForKeepsTheLargeCapForTheRestoreOnly(t *testing.T) {
	for _, tc := range []struct {
		method, uri string
		session     bool
		want        int
	}{
		{fiber.MethodPost, importJSONPath, true, maxRequestBodyBytes},
		{fiber.MethodPost, importJSONPath + "/", true, maxRequestBodyBytes},
		{fiber.MethodPost, strings.ToUpper(importJSONPath) + "?x=1", true, maxRequestBodyBytes},
		{fiber.MethodPost, importJSONPath, false, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPut, importJSONPath, true, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, importJSONPath + "x", true, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, "/api/v1/sessions", false, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, "/api/v1/users", false, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, "/auth/oidc/callback", false, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPut, "/api/v1/days/2026-01-01", true, maxOrdinaryRequestBodyBytes},
	} {
		if got := requestBodyLimitFor([]byte(tc.method), []byte(tc.uri), tc.session); got != tc.want {
			t.Fatalf("%s %s (session cookie %v): limit %d, want %d", tc.method, tc.uri, tc.session, got, tc.want)
		}
	}
	if maxOrdinaryRequestBodyBytes >= maxRequestBodyBytes {
		t.Fatalf("the ordinary cap %d must stay below the restore cap %d", maxOrdinaryRequestBodyBytes, maxRequestBodyBytes)
	}
}

// The refusal comes from the declared length alone: no body byte is sent, so a
// 413 here proves the cap applies before fasthttp reads or allocates the body.
func TestOversizedBodyIsRefusedBeforeRoutingOutsideTheRestore(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	app := newCalendarFeedNoCookieTestApp(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	time.Sleep(300 * time.Millisecond)
	address := listener.Addr().String()

	sessionCookie := api.AuthCookieWireName(false) + "=present"
	declareOnly := func(path, cookie string, length int) (int, string) {
		raw := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: %s\r\nAccept: application/json\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n", path, address, length)
		if cookie != "" {
			raw += "Cookie: " + cookie + "\r\n"
		}
		status, body, _ := sendRawRequest(t, address, raw+"Connection: close\r\n\r\n")
		return status, body
	}
	refused := func(what string, status int, body string) {
		t.Helper()
		if status != http.StatusRequestEntityTooLarge || !strings.Contains(body, "request_too_large") {
			t.Fatalf("%s: status %d body %q, want the mapped 413 request_too_large", what, status, body)
		}
	}

	for _, path := range []string{"/api/v1/sessions", "/api/v1/users", "/api/v1/password-resets", "/auth/oidc/callback", api.LanguageSwitchPath, "/api/v1/days/2026-01-01"} {
		status, body := declareOnly(path, sessionCookie, maxOrdinaryRequestBodyBytes+1)
		refused("POST "+path, status, body)
	}
	status, body := declareOnly(importJSONPath, "", maxOrdinaryRequestBodyBytes+1)
	refused("restore without a session cookie", status, body)
	status, body = declareOnly(importJSONPath, sessionCookie, maxRequestBodyBytes+1)
	refused("restore past its own cap", status, body)

	payload := strings.Repeat("a", maxOrdinaryRequestBodyBytes+1)
	status, body, _ = sendRawRequest(t, address, fmt.Sprintf(
		"POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nCookie: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		importJSONPath, address, sessionCookie, len(payload), payload))
	if status == http.StatusRequestEntityTooLarge {
		t.Fatalf("POST %s with %d bytes and a session cookie must stay under the restore cap (body %q)", importJSONPath, len(payload), body)
	}
}
