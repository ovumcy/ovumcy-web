package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/valyala/fasthttp"
)

// bodyCapTestHandler can verify a session cookie minted by
// issueAuthCookieForUser, which the restore's larger cap requires.
func bodyCapTestHandler() *Handler {
	return &Handler{secretKey: []byte(testAppSecretKey), authService: authServiceUnderTestEpoch()}
}

// chooseBodyLimitFromTheHead installs the server hook the binary installs, which
// is where a restore gets the slot its larger cap depends on. An app with a cap
// below the ordinary one keeps it.
func chooseBodyLimitFromTheHead(app *fiber.App, handler *Handler) {
	limit := app.Config().BodyLimit
	app.Server().HeaderReceived = func(header *fasthttp.RequestHeader) fasthttp.RequestConfig {
		return fasthttp.RequestConfig{MaxRequestBodySize: min(handler.RequestBodyLimitFor(header, limit), limit)}
	}
}

func bodyCapTestSessionCookie(t *testing.T) string {
	t.Helper()
	return issueAuthCookieForUser(t, models.User{ID: 1, Role: models.RoleOwner, AuthSessionVersion: 1})
}

// TestRequestBodyLimitGuardHoldsADecodedBodyToItsRouteCap: a compressed body
// decodes within the same per-route cap its wire body gets — the ordinary
// 256 KiB everywhere but the JSON restore under a verified session — instead
// of the app-wide BodyLimit, so a small unauthenticated upload cannot inflate
// to the restore's 16 MiB, whatever cookie it carries.
func TestRequestBodyLimitGuardHoldsADecodedBodyToItsRouteCap(t *testing.T) {
	t.Parallel()

	const restoreLimit = 4 * MaxOrdinaryRequestBodyBytes
	app := fiber.New(fiber.Config{BodyLimit: restoreLimit})
	handler := bodyCapTestHandler()
	chooseBodyLimitFromTheHead(app, handler)
	app.Use(requestBodyLimitGuard(handler))
	reached := map[string]bool{}
	for _, path := range []string{"/api/v1/auth/login", ImportJSONPath} {
		app.Post(path, func(c fiber.Ctx) error {
			reached[path] = true
			_ = c.Body()
			return c.SendStatus(fiber.StatusNoContent)
		})
	}

	overOrdinary := bytes.Repeat([]byte("a"), MaxOrdinaryRequestBodyBytes+1)
	sessionCookie := bodyCapTestSessionCookie(t)
	forgedCookie := AuthCookieWireName(false) + "=present"
	cases := []struct {
		name     string
		path     string
		cookie   string
		encoding string
		body     []byte
		want     int
	}{
		{"unauthenticated route", "/api/v1/auth/login", "", "gzip", gzipTestBody(t, overOrdinary), fiber.StatusRequestEntityTooLarge},
		{"restore without a session", ImportJSONPath, "", "gzip", gzipTestBody(t, overOrdinary), fiber.StatusUnauthorized},
		{"inner stage of a stacked coding", "/api/v1/auth/login", "", "gzip, gzip", gzipTestBody(t, gzipTestBody(t, overOrdinary)), fiber.StatusRequestEntityTooLarge},
		{"coding behind an empty field line", "/api/v1/auth/login", "", "gzip", gzipTestBody(t, overOrdinary), fiber.StatusRequestEntityTooLarge},
		{"restore with a forged session cookie", ImportJSONPath, forgedCookie, "gzip", gzipTestBody(t, overOrdinary), fiber.StatusUnauthorized},
		{"restore with a session", ImportJSONPath, sessionCookie, "gzip", gzipTestBody(t, overOrdinary), fiber.StatusNoContent},
		{"ordinary route inside its cap", "/api/v1/auth/login", "", "gzip", gzipTestBody(t, overOrdinary[1:]), fiber.StatusNoContent},
	}
	for _, tc := range cases {
		clear(reached)
		request := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(tc.body))
		request.Header.Set("Content-Encoding", tc.encoding)
		request.Header.Set("Accept", "application/json")
		if tc.name == "coding behind an empty field line" {
			request.Header = http.Header{"Content-Encoding": {"", "gzip"}, "Accept": {"application/json"}}
		}
		if tc.cookie != "" {
			request.Header.Set("Cookie", tc.cookie)
		}
		response := mustAppResponse(t, app, request)
		if response.StatusCode != tc.want {
			t.Fatalf("%s: expected %d, got %d", tc.name, tc.want, response.StatusCode)
		}
		if tc.want != fiber.StatusNoContent && reached[tc.path] {
			t.Fatalf("%s: expected the over-cap body to be refused before the route ran", tc.name)
		}
	}
}

// A restore whose session does not verify gets the ordinary cap, so a file past
// it is refused for the session, never for its size. Only a file past the
// restore's own limit is too large, signed in or not.
func TestARestorePastTheOrdinaryCapNamesTheEndedSession(t *testing.T) {
	t.Parallel()

	const restoreLimit = 4 * MaxOrdinaryRequestBodyBytes
	expiredToken, _, err := authServiceUnderTestEpoch().BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), 1, models.RoleOwner, 1, time.Hour, time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("build expired token: %v", err)
	}
	expired := AuthCookieWireName(false) + "=" + sealAuthCookieTokenForTest(t, expiredToken)
	session := bodyCapTestSessionCookie(t)
	handler := bodyCapTestHandler()
	app := fiber.New(fiber.Config{BodyLimit: restoreLimit})
	for _, tc := range []struct {
		name, path, cookie string
		length             int
		want               int
		wantKey            string
	}{
		{"no cookie", ImportJSONPath, "", MaxOrdinaryRequestBodyBytes + 1, fiber.StatusUnauthorized, "unauthorized"},
		{"expired cookie", ImportJSONPath, expired, MaxOrdinaryRequestBodyBytes + 1, fiber.StatusUnauthorized, "unauthorized"},
		{"expired cookie at the restore limit", ImportJSONPath, expired, restoreLimit, fiber.StatusUnauthorized, "unauthorized"},
		{"expired cookie, file too large", ImportJSONPath, expired, restoreLimit + 1, fiber.StatusRequestEntityTooLarge, "request_too_large"},
		{"valid cookie, file too large", ImportJSONPath, session, restoreLimit + 1, fiber.StatusRequestEntityTooLarge, "request_too_large"},
		{"valid cookie, no slot", ImportJSONPath, session, restoreLimit, fiber.StatusTooManyRequests, "too many requests"},
		{"another route without a cookie", "/api/v1/sessions", "", MaxOrdinaryRequestBodyBytes + 1, fiber.StatusRequestEntityTooLarge, "request_too_large"},
	} {
		// The answer is chosen from the head alone, so no body is sent.
		request := &fasthttp.RequestCtx{}
		request.Request.Header.SetMethod(fiber.MethodPost)
		request.Request.SetRequestURI(tc.path)
		request.Request.Header.Set("Accept", "application/json")
		request.Request.Header.SetContentLength(tc.length)
		if tc.cookie != "" {
			request.Request.Header.Set("Cookie", tc.cookie)
		}
		c := app.AcquireCtx(request)
		err := handler.RespondRequestBodyOverLimit(c)
		app.ReleaseCtx(c)
		status, body := request.Response.StatusCode(), string(request.Response.Body())
		if err != nil || status != tc.want || !strings.Contains(body, `"error":"`+tc.wantKey+`"`) {
			t.Errorf("%s: status %d, body %s, err %v; want %d %q", tc.name, status, body, err, tc.want, tc.wantKey)
		}
	}
}

func TestRequestBodyLimitForGivesTheRestoreCapOnlyToAVerifiedSessionPOST(t *testing.T) {
	t.Parallel()

	const restoreLimit = 16 << 20
	handler := bodyCapTestHandler()
	session := bodyCapTestSessionCookie(t)
	sessionValue := strings.TrimPrefix(session, AuthCookieWireName(false)+"=")
	expired, _, err := authServiceUnderTestEpoch().BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), 1, models.RoleOwner, 1, time.Hour, time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("build expired token: %v", err)
	}
	otherEpoch := &services.AuthService{}
	otherEpoch.ConfigureSessionEpoch("another-instance-epoch")
	foreign, _, err := otherEpoch.BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), 1, models.RoleOwner, 1, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("build foreign-epoch token: %v", err)
	}
	cases := []struct {
		name, method, uri, cookie string
		want                      int
	}{
		{"verified session", fiber.MethodPost, ImportJSONPath, session, restoreLimit},
		{"verified session, path spelling", fiber.MethodPost, "/API/v1/imports/json/?x=1", session, restoreLimit},
		{"no cookie", fiber.MethodPost, ImportJSONPath, "", MaxOrdinaryRequestBodyBytes},
		{"forged cookie", fiber.MethodPost, ImportJSONPath, AuthCookieWireName(false) + "=present", MaxOrdinaryRequestBodyBytes},
		{"forged sealed-looking cookie", fiber.MethodPost, ImportJSONPath, AuthCookieWireName(false) + "=" + secureCookieVersion + ".AAAA", MaxOrdinaryRequestBodyBytes},
		{"expired session", fiber.MethodPost, ImportJSONPath, AuthCookieWireName(false) + "=" + sealAuthCookieTokenForTest(t, expired), MaxOrdinaryRequestBodyBytes},
		{"session of another epoch", fiber.MethodPost, ImportJSONPath, AuthCookieWireName(false) + "=" + sealAuthCookieTokenForTest(t, foreign), MaxOrdinaryRequestBodyBytes},
		{"verified value under another cookie name", fiber.MethodPost, ImportJSONPath, "ovumcy_other=" + sessionValue, MaxOrdinaryRequestBodyBytes},
		{"verified session, other method", fiber.MethodPut, ImportJSONPath, session, MaxOrdinaryRequestBodyBytes},
		{"verified session, other route", fiber.MethodPost, "/api/v1/days/2026-01-01", session, MaxOrdinaryRequestBodyBytes},
	}
	for _, tc := range cases {
		header := &fasthttp.RequestHeader{}
		header.SetMethod(tc.method)
		header.SetRequestURI(tc.uri)
		if tc.cookie != "" {
			header.Set("Cookie", tc.cookie)
		}
		if got := handler.RequestBodyLimitFor(header, restoreLimit); got != tc.want {
			t.Fatalf("%s (%s %s): expected %d, got %d", tc.name, tc.method, tc.uri, tc.want, got)
		}
	}

	unverifiable := &Handler{secretKey: []byte(testAppSecretKey)}
	header := &fasthttp.RequestHeader{}
	header.SetMethod(fiber.MethodPost)
	header.SetRequestURI(ImportJSONPath)
	header.Set("Cookie", session)
	if got := unverifiable.RequestBodyLimitFor(header, restoreLimit); got != MaxOrdinaryRequestBodyBytes {
		t.Fatalf("handler without an auth service: expected %d, got %d", MaxOrdinaryRequestBodyBytes, got)
	}
}
