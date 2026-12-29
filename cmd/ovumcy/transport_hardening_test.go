package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/valyala/fasthttp"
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

// The restore's cap goes to a session the production login issued, never to a
// cookie that merely carries the session cookie's name.
func TestRequestBodyLimitForKeepsTheLargeCapForTheRestoreOnly(t *testing.T) {
	handler, database := newRateLimitTestHandlerAndDB(t)
	app := newCalendarFeedTestApp(t, handler, 100000)
	session := loginOnProductionStack(t, app, database, "body-cap-restore@example.com")
	forged := api.AuthCookieWireName(false) + "=present"
	for _, tc := range []struct {
		method, uri, cookie string
		want                int
	}{
		{fiber.MethodPost, importJSONPath, session, maxRequestBodyBytes},
		{fiber.MethodPost, importJSONPath + "/", session, maxRequestBodyBytes},
		{fiber.MethodPost, strings.ToUpper(importJSONPath) + "?x=1", session, maxRequestBodyBytes},
		{fiber.MethodPost, importJSONPath, "", maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, importJSONPath, forged, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPut, importJSONPath, session, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, importJSONPath + "x", session, maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, "/api/v1/sessions", "", maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, "/api/v1/users", "", maxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, "/auth/oidc/callback", "", maxOrdinaryRequestBodyBytes},
		{fiber.MethodPut, "/api/v1/days/2026-01-01", session, maxOrdinaryRequestBodyBytes},
	} {
		header := &fasthttp.RequestHeader{}
		header.SetMethod(tc.method)
		header.SetRequestURI(tc.uri)
		if tc.cookie != "" {
			header.Set("Cookie", tc.cookie)
		}
		if got := handler.RequestBodyLimitFor(header, maxRequestBodyBytes); got != tc.want {
			t.Fatalf("%s %s (cookie %q): limit %d, want %d", tc.method, tc.uri, tc.cookie, got, tc.want)
		}
	}
	if maxOrdinaryRequestBodyBytes >= maxRequestBodyBytes {
		t.Fatalf("the ordinary cap %d must stay below the restore cap %d", maxOrdinaryRequestBodyBytes, maxRequestBodyBytes)
	}
}

// The refusal comes from the declared length alone: no body byte is sent, so a
// 413 here proves the cap applies before fasthttp reads or allocates the body.
// ASVS V5.2.1, with the two gzip cap tests in internal/api/imports_regressions_test.go.
func TestOversizedBodyIsRefusedBeforeRoutingOutsideTheRestore(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	handler, database := newRateLimitTestHandlerAndDB(t)
	app := newCalendarFeedTestApp(t, handler, 100000)
	sessionCookie := loginOnProductionStack(t, app, database, "body-cap-wire@example.com")
	forgedCookie := api.AuthCookieWireName(false) + "=present"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	time.Sleep(300 * time.Millisecond)
	address := listener.Addr().String()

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
	// A restore is refused for its missing session, not for a size it may have.
	for what, cookie := range map[string]string{"without a session cookie": "", "with a forged session cookie": forgedCookie} {
		status, body := declareOnly(importJSONPath, cookie, maxOrdinaryRequestBodyBytes+1)
		if status != http.StatusUnauthorized || !strings.Contains(body, `"unauthorized"`) {
			t.Fatalf("restore %s: status %d body %q, want the mapped 401", what, status, body)
		}
		status, body = declareOnly(importJSONPath, cookie, maxRequestBodyBytes+1)
		refused("restore past its own cap "+what, status, body)
	}
	status, body := declareOnly(importJSONPath, sessionCookie, maxRequestBodyBytes+1)
	refused("restore past its own cap", status, body)

	payload := strings.Repeat("a", maxOrdinaryRequestBodyBytes+1)
	status, body, _ = sendRawRequest(t, address, fmt.Sprintf(
		"POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nCookie: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		importJSONPath, address, sessionCookie, len(payload), payload))
	if status == http.StatusRequestEntityTooLarge {
		t.Fatalf("POST %s with %d bytes and a session cookie must stay under the restore cap (body %q)", importJSONPath, len(payload), body)
	}
}

// TestCompressedFormIsCappedBeforeTheCSRFExtractorBindsIt: the CSRF token
// extractor binds a urlencoded or multipart body, and fiber decodes a
// compressed one against the app-wide BodyLimit. A small compressed form that
// decodes past the ordinary cap must be answered 413 ahead of that bind, not
// inflated and then refused 403 for its missing token.
func TestCompressedFormIsCappedBeforeTheCSRFExtractorBindsIt(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)

	multipartBody := func(size int) (string, []byte) {
		var buffer bytes.Buffer
		writer := multipart.NewWriter(&buffer)
		if err := writer.WriteField("email", strings.Repeat("a", size)); err != nil {
			t.Fatalf("write multipart field: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close multipart writer: %v", err)
		}
		return writer.FormDataContentType(), buffer.Bytes()
	}
	gzipped := func(raw []byte) []byte {
		var buffer bytes.Buffer
		writer := gzip.NewWriter(&buffer)
		if _, err := writer.Write(raw); err != nil {
			t.Fatalf("gzip body: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close gzip writer: %v", err)
		}
		return buffer.Bytes()
	}
	send := func(contentType string, body []byte) (int, string) {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/sessions", bytes.NewReader(body))
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("Content-Encoding", "gzip")
		request.Header.Set("Accept", "application/json")
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		payload, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(payload)
	}

	overType, over := multipartBody(maxOrdinaryRequestBodyBytes + 1)
	urlencodedOver := []byte("email=" + strings.Repeat("a", maxOrdinaryRequestBodyBytes+1))
	for _, tc := range []struct {
		name, contentType string
		body              []byte
	}{
		{"multipart", overType, gzipped(over)},
		// The binder refuses this one undecoded; the case pins the 413 order.
		{"urlencoded", fiber.MIMEApplicationForm, gzipped(urlencodedOver)},
	} {
		if len(tc.body) >= maxOrdinaryRequestBodyBytes {
			t.Fatalf("%s: the compressed body (%d bytes) must fit the wire cap, or this proves only the wire check", tc.name, len(tc.body))
		}
		status, body := send(tc.contentType, tc.body)
		if status != http.StatusRequestEntityTooLarge || !strings.Contains(body, "request_too_large") {
			t.Fatalf("%s+gzip decoding past the ordinary cap: status %d body %q, want the mapped 413 request_too_large", tc.name, status, body)
		}
	}

	withinType, within := multipartBody(1024)
	if status, body := send(withinType, gzipped(within)); status != http.StatusForbidden {
		t.Fatalf("multipart+gzip inside the cap with no token: status %d body %q, want the CSRF 403", status, body)
	}
}

// Under COOKIE_SECURE the session travels as __Host-ovumcy_auth: the restore's
// cap must follow that wire name, and the unprefixed name a sibling subdomain
// could plant must not earn it.
func TestRequestBodyLimitForReadsTheSessionUnderItsSecureWireName(t *testing.T) {
	handler, database := newRateLimitTestHandlerAndDBWith(t, time.UTC, true)
	settings := uniformRateLimits(t, 100000, time.Hour)
	app := newFiberApp(runtimeConfig{Location: time.UTC, DefaultLanguage: "en", CookieSecure: true, RateLimits: settings}, handler)
	session := loginOnProductionStackNamed(t, app, database, "body-cap-secure@example.com", "__Host-ovumcy_csrf", "__Host-ovumcy_auth")
	unprefixed := "ovumcy_auth=" + strings.TrimPrefix(session, "__Host-ovumcy_auth=")
	for _, tc := range []struct {
		cookie string
		want   int
	}{
		{session, maxRequestBodyBytes},
		{unprefixed, maxOrdinaryRequestBodyBytes},
	} {
		header := &fasthttp.RequestHeader{}
		header.SetMethod(fiber.MethodPost)
		header.SetRequestURI(importJSONPath)
		header.Set("Cookie", tc.cookie)
		if got := handler.RequestBodyLimitFor(header, maxRequestBodyBytes); got != tc.want {
			t.Fatalf("cookie %q: limit %d, want %d", strings.SplitN(tc.cookie, "=", 2)[0], got, tc.want)
		}
	}
}
