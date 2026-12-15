package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// TestRequestBodyLimitGuardHoldsADecodedBodyToItsRouteCap: a compressed body
// decodes within the same per-route cap its wire body gets — the ordinary
// 256 KiB everywhere but the session-carrying JSON restore — instead of the
// app-wide BodyLimit, so a small unauthenticated upload cannot inflate to the
// restore's 16 MiB.
func TestRequestBodyLimitGuardHoldsADecodedBodyToItsRouteCap(t *testing.T) {
	t.Parallel()

	const restoreLimit = 4 * MaxOrdinaryRequestBodyBytes
	app := fiber.New(fiber.Config{BodyLimit: restoreLimit})
	app.Use(requestBodyLimitGuard(&Handler{}))
	reached := map[string]bool{}
	for _, path := range []string{"/api/v1/auth/login", ImportJSONPath} {
		app.Post(path, func(c fiber.Ctx) error {
			reached[path] = true
			_ = c.Body()
			return c.SendStatus(fiber.StatusNoContent)
		})
	}

	overOrdinary := bytes.Repeat([]byte("a"), MaxOrdinaryRequestBodyBytes+1)
	sessionCookie := AuthCookieWireName(false) + "=present"
	cases := []struct {
		name     string
		path     string
		cookie   string
		encoding string
		body     []byte
		want     int
	}{
		{"unauthenticated route", "/api/v1/auth/login", "", "gzip", gzipTestBody(t, overOrdinary), fiber.StatusRequestEntityTooLarge},
		{"restore without a session", ImportJSONPath, "", "gzip", gzipTestBody(t, overOrdinary), fiber.StatusRequestEntityTooLarge},
		{"inner stage of a stacked coding", "/api/v1/auth/login", "", "gzip, gzip", gzipTestBody(t, gzipTestBody(t, overOrdinary)), fiber.StatusRequestEntityTooLarge},
		{"coding behind an empty field line", "/api/v1/auth/login", "", "gzip", gzipTestBody(t, overOrdinary), fiber.StatusRequestEntityTooLarge},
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
		if tc.want == fiber.StatusRequestEntityTooLarge && reached[tc.path] {
			t.Fatalf("%s: expected the over-cap body to be refused before the route ran", tc.name)
		}
	}
}

func TestRequestBodyLimitForGivesTheRestoreCapOnlyToASessionPOST(t *testing.T) {
	t.Parallel()

	const restoreLimit = 16 << 20
	cases := []struct {
		method, uri string
		session     bool
		want        int
	}{
		{fiber.MethodPost, ImportJSONPath, true, restoreLimit},
		{fiber.MethodPost, "/API/v1/imports/json/?x=1", true, restoreLimit},
		{fiber.MethodPost, ImportJSONPath, false, MaxOrdinaryRequestBodyBytes},
		{fiber.MethodPut, ImportJSONPath, true, MaxOrdinaryRequestBodyBytes},
		{fiber.MethodPost, "/api/v1/days/2026-01-01", true, MaxOrdinaryRequestBodyBytes},
	}
	for _, tc := range cases {
		if got := RequestBodyLimitFor([]byte(tc.method), []byte(tc.uri), tc.session, restoreLimit); got != tc.want {
			t.Fatalf("%s %s session=%v: expected %d, got %d", tc.method, tc.uri, tc.session, tc.want, got)
		}
	}
}
