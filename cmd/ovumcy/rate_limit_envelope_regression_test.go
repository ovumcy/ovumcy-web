package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"gorm.io/gorm"
)

// The rate-limit refusals were the last family answering outside the app-wide
// envelope. Their JSON arm built a body of its own — the stable key plus
// retry_after_seconds, with no error_detail — so one refusal reached a client in
// two shapes depending on which layer produced it: the edge limiter's stripped
// body on POST /api/v1/sessions, and the service-level attempt budget's full
// envelope from the same endpoint a moment earlier.
//
// The tests below sweep the limiter surfaces rather than the two known bad
// ones. The surface table is checked against the real number of limiter
// registrations in configureFiberMiddleware, so a limiter added later cannot be
// left out of the sweep by omission.

// htmlArm is the shape a limiter refusal must take for a plain browser request
// — no HX-Request, no JSON Accept. It is not one answer for the whole app: an
// auth or settings form is a page flow and gets its flash redirect, an /api
// route without an Accept header is an API client and gets the envelope, and a
// page form with no HTMX behind it must get markup a browser can render.
type htmlArm int

const (
	htmlArmRedirect htmlArm = iota
	htmlArmEnvelope
	htmlArmPage
)

// rateLimitSurface is one limiter registration in configureFiberMiddleware,
// with the request that trips it and the answer it owes.
type rateLimitSurface struct {
	name         string
	method       string
	path         string
	key          string
	detailTarget string
	html         htmlArm
	htmlLocation string
	// spendWithSession spends the budget with a request that SUCCEEDS — a
	// real owner signing out — for a limiter that counts only answers below
	// 400; an unauthenticated spend would leave its budget untouched.
	spendWithSession bool
}

// rateLimitSurfaces enumerates every limiter the composition root registers.
// Kept in registration order so it reads against server.go, and pinned to the
// real registration count by TestRateLimitSurfaceTableCoversEveryLimiter.
var rateLimitSurfaces = []rateLimitSurface{
	{
		// WEB-72: the per-IP logout row refuses before the handler, so a plain
		// (no JSON Accept, no HX-Request) client must get the 429 envelope like
		// any other API rejection, never the 303 flash-redirect a signed-out
		// browser's own too-many-attempts refusal uses (Handler.Logout answers
		// that one directly, not through this table's path).
		name:         "logout",
		method:       http.MethodDelete,
		path:         "/api/v1/sessions/current",
		key:          "too_many_logout_attempts",
		detailTarget: "auth_form",
		html:         htmlArmEnvelope,
		// SkipFailedRequests: a refused DELETE no longer spends the row.
		spendWithSession: true,
	},
	{
		name:         "login",
		method:       http.MethodPost,
		path:         "/api/v1/sessions",
		key:          "too_many_login_attempts",
		detailTarget: "auth_form",
		html:         htmlArmRedirect,
		htmlLocation: "/login",
	},
	{
		name:         "register",
		method:       http.MethodPost,
		path:         "/api/v1/users",
		key:          "too_many_register_attempts",
		detailTarget: "auth_form",
		html:         htmlArmRedirect,
		htmlLocation: "/register",
	},
	{
		name:         "forgot password",
		method:       http.MethodPost,
		path:         "/api/v1/password-resets",
		key:          "too_many_forgot_password_attempts",
		detailTarget: "auth_form",
		html:         htmlArmRedirect,
		htmlLocation: "/forgot-password",
	},
	{
		name:         "sso",
		method:       http.MethodGet,
		path:         "/auth/oidc/start",
		key:          "too_many_sso_attempts",
		detailTarget: "auth_form",
		html:         htmlArmRedirect,
		htmlLocation: "/login",
	},
	{
		// The only public form in the app with no HTMX and no JavaScript behind
		// it, which is why its plain-HTML arm renders the refusal page: a refused
		// language switch is a full-page navigation, and the envelope arm painted
		// raw JSON into the browser window.
		name:         "language switch",
		method:       http.MethodPost,
		path:         api.LanguageSwitchPath,
		key:          "too many requests",
		detailTarget: "global",
		html:         htmlArmPage,
	},
	{
		name:         "api catch-all",
		method:       http.MethodGet,
		path:         "/api/v1/stats/overview",
		key:          "too many requests",
		detailTarget: "global",
		html:         htmlArmEnvelope,
	},
	{
		// A machine subscription surface: no page behind it, so it never takes
		// the fragment arm — but it answered a bodyless 429 until this change,
		// which is the same split in the other direction.
		name:         "calendar feed",
		method:       http.MethodGet,
		path:         api.CalendarFeedRateLimitPrefix + "/ABCDEFGHJKLMNPQRSTUVWXYZ23456789ABCDEFGHJKLMNP12.ics",
		key:          "too many requests",
		detailTarget: "global",
		html:         htmlArmEnvelope,
	},
	{
		// WEB-14 SEC-H5: GET /calendar’s own budget, outside every named
		// prefix RespondAPIRateLimited checks — no auth form, no settings
		// path, not /lang — so it falls to the same global spec the API
		// catch-all uses, envelope and all.
		name:         "calendar",
		method:       http.MethodGet,
		path:         "/calendar",
		key:          "too many requests",
		detailTarget: "global",
		html:         htmlArmEnvelope,
	},
	{
		// WEB-70: the 2FA login challenge verifies a credential (a TOTP code)
		// and used to draw on the /api catch-all alone. respondAuthError's
		// "/api/v1/sessions/2fa-challenge" case redirects a plain browser back
		// to the challenge page.
		name:         "totp challenge",
		method:       http.MethodPost,
		path:         "/api/v1/sessions/2fa-challenge",
		key:          "too_many_totp_challenge_attempts",
		detailTarget: "auth_form",
		html:         htmlArmRedirect,
		htmlLocation: "/auth/2fa",
	},
	{
		// WEB-70: the password-reset redeem verifies a credential (a signed
		// reset token, checked by ResolveUserByResetToken before any bcrypt
		// runs) with no service-level attempt budget behind it at all.
		// respondAuthError's "/api/v1/password-resets/redeem" case redirects
		// a plain browser back to the reset-password form.
		name:         "password reset redeem",
		method:       http.MethodPost,
		path:         "/api/v1/password-resets/redeem",
		key:          "too_many_password_reset_redeem_attempts",
		detailTarget: "auth_form",
		html:         htmlArmRedirect,
		htmlLocation: "/reset-password",
	},
	{
		// OVW-053: the probes sit outside /api with no session in front of
		// them, and /readyz queries storage on every request.
		name:         "readiness probe",
		method:       http.MethodGet,
		path:         "/readyz",
		key:          "too many requests",
		detailTarget: "global",
		html:         htmlArmEnvelope,
	},
	{
		name:         "liveness probe",
		method:       http.MethodGet,
		path:         "/healthz",
		key:          "too many requests",
		detailTarget: "global",
		html:         htmlArmEnvelope,
	},
}

// newRateLimitEnvelopeTestApp builds the REAL app — fiberConfig plus
// configureFiberMiddleware plus the real route table — with every budget spent
// after a single request, so the second request to any surface is refused by
// that surface's own limiter. A fresh app per surface keeps the buckets from
// leaking between them: several limiters count the same /api request, and a
// shared app would let one surface's exhaustion answer another's probe.
func newRateLimitEnvelopeTestApp(t *testing.T, handler *api.Handler, surface rateLimitSurface) *fiber.App {
	t.Helper()

	// A session spend passes the /api catch-all twice before the probe —
	// the sign-in, then the sign-out — and the probe must be refused by the
	// surface's own row, never by the catch-all behind it.
	apiMax := 1
	if surface.spendWithSession {
		apiMax = 2
	}
	return newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		RateLimits: rateLimitSettings{
			LoginMax:                  1,
			LoginWindow:               time.Minute,
			ForgotPasswordMax:         1,
			ForgotPasswordWindow:      time.Minute,
			RegisterMax:               1,
			RegisterWindow:            time.Minute,
			TOTPChallengeMax:          1,
			TOTPChallengeWindow:       time.Minute,
			PasswordResetRedeemMax:    1,
			PasswordResetRedeemWindow: time.Minute,
			LogoutMax:                 1,
			LogoutWindow:              time.Minute,
			APIMax:                    apiMax,
			APIWindow:                 time.Minute,
			CalendarFeedMax:           1,
			CalendarFeedWindow:        time.Minute,
			CalendarMax:               1,
			CalendarWindow:            time.Minute,
		},
	}, handler)
}

// spendBudgetAndProbe burns the single allowed request on a surface and returns
// the response to the one that follows it, which the limiter must refuse.
func spendBudgetAndProbe(t *testing.T, app *fiber.App, database *gorm.DB, surface rateLimitSurface, headers map[string]string) *http.Response {
	t.Helper()

	if surface.spendWithSession {
		spend := logOutWithSession(t, app, database, "rate-limit-envelope@example.com")
		_ = spend.Body.Close()
		if spend.StatusCode >= http.StatusBadRequest {
			t.Fatalf("%s spend with a real session answered %d; the budget was not spent by a success", surface.name, spend.StatusCode)
		}
		return sendRateLimitProbe(t, app, surface, headers)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		request := httptest.NewRequest(surface.method, surface.path, strings.NewReader(""))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Sec-Fetch-Site", "same-origin")
		for name, value := range headers {
			request.Header.Set(name, value)
		}

		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("%s request %d failed: %v", surface.name, attempt, err)
		}
		if attempt == 2 {
			return response
		}
		_ = response.Body.Close()
		if response.StatusCode == http.StatusTooManyRequests {
			t.Fatalf("%s refused the one request its budget allows", surface.name)
		}
	}
	return nil
}

// sendRateLimitProbe sends the one request past a spent budget.
func sendRateLimitProbe(t *testing.T, app *fiber.App, surface rateLimitSurface, headers map[string]string) *http.Response {
	t.Helper()

	request := httptest.NewRequest(surface.method, surface.path, strings.NewReader(""))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("%s probe failed: %v", surface.name, err)
	}
	return response
}

// TestEveryRateLimiterAnswersThroughTheSharedEnvelope is the JSON half: a
// refusal from any limiter carries {error, error_detail} with the surface's
// stable key, plus retry_after_seconds as an EXTENSION member rather than in
// place of the envelope. The stable keys are asserted per surface because they
// are already in the operator contract — one status keeps one key, and this
// change must not renumber them.
//
// ASVS V2.4.1: every limiter, the /api catch-all included, is spent to its 429.
func TestEveryRateLimiterAnswersThroughTheSharedEnvelope(t *testing.T) {
	handler, database := newRateLimitTestHandlerAndDB(t)

	for _, surface := range rateLimitSurfaces {
		t.Run(surface.name, func(t *testing.T) {
			app := newRateLimitEnvelopeTestApp(t, handler, surface)
			response := spendBudgetAndProbe(t, app, database, surface, map[string]string{"Accept": "application/json"})
			defer func() { _ = response.Body.Close() }()

			if response.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("%s past its budget: status = %d, want 429", surface.name, response.StatusCode)
			}
			body := mustReadAll(t, response)

			payload := map[string]any{}
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("%s must answer the shared JSON envelope, got %q: %v", surface.name, body, err)
			}
			if payload["error"] != surface.key {
				t.Fatalf("%s error key = %v, want %q — the stable keys are already in the operator contract", surface.name, payload["error"], surface.key)
			}
			detail, ok := payload["error_detail"].(map[string]any)
			if !ok {
				t.Fatalf("%s answered without error_detail: %q — a rate-limit refusal is enveloped like every other rejection", surface.name, body)
			}
			if detail["key"] != surface.key || detail["category"] != "rate_limited" || detail["target"] != surface.detailTarget {
				t.Fatalf("%s error_detail = %v, want key=%q category=rate_limited target=%q", surface.name, detail, surface.key, surface.detailTarget)
			}

			// The extension member survives the move onto the shared envelope:
			// clients already depend on it, and it stays bounded by the
			// Retry-After header it is derived from.
			retryAfter, ok := payload["retry_after_seconds"].(float64)
			if !ok {
				t.Fatalf("%s dropped retry_after_seconds from the envelope: %q", surface.name, body)
			}
			header := strings.TrimSpace(response.Header.Get("Retry-After"))
			if header == "" {
				t.Fatalf("%s answered without a Retry-After header", surface.name)
			}
			if retryAfter < 1 || retryAfter > 60 {
				t.Fatalf("%s retry_after_seconds = %v, want integer seconds inside the 60s window", surface.name, retryAfter)
			}
			if header != strconv.Itoa(int(retryAfter)) {
				t.Fatalf("%s retry_after_seconds %v disagrees with Retry-After %q — the body must echo the header, not a second view of the timer", surface.name, retryAfter, header)
			}
		})
	}
}

// TestEveryRateLimiterAnswersABrowserWithoutRawJSON is the HTML half. A plain
// browser request carries no HX-Request and no JSON Accept, and each surface
// owes that request the shape its own flow needs: the auth forms keep their
// flash redirect, an /api path without an Accept header is an API client and
// keeps the envelope, and the language switch — the one public form with no
// HTMX behind it — must render markup instead of painting JSON into the window.
func TestEveryRateLimiterAnswersABrowserWithoutRawJSON(t *testing.T) {
	handler, database := newRateLimitTestHandlerAndDB(t)

	for _, surface := range rateLimitSurfaces {
		t.Run(surface.name, func(t *testing.T) {
			app := newRateLimitEnvelopeTestApp(t, handler, surface)
			response := spendBudgetAndProbe(t, app, database, surface, map[string]string{
				"Accept":          "text/html,application/xhtml+xml",
				"Accept-Language": "en",
			})
			defer func() { _ = response.Body.Close() }()

			body := string(mustReadAll(t, response))

			switch surface.html {
			case htmlArmRedirect:
				if response.StatusCode != http.StatusSeeOther {
					t.Fatalf("%s browser refusal: status = %d, want 303 back to the form", surface.name, response.StatusCode)
				}
				if location := response.Header.Get("Location"); location != surface.htmlLocation {
					t.Fatalf("%s browser refusal redirected to %q, want %q", surface.name, location, surface.htmlLocation)
				}
			case htmlArmEnvelope:
				if response.StatusCode != http.StatusTooManyRequests {
					t.Fatalf("%s browser refusal: status = %d, want 429", surface.name, response.StatusCode)
				}
				payload := map[string]any{}
				if err := json.Unmarshal([]byte(body), &payload); err != nil {
					t.Fatalf("%s must keep the envelope for a client that asked for no format, got %q", surface.name, body)
				}
				if _, ok := payload["error_detail"]; !ok {
					t.Fatalf("%s answered without error_detail: %q", surface.name, body)
				}
				if strings.TrimSpace(response.Header.Get("Retry-After")) == "" {
					t.Fatalf("%s browser refusal answered without a Retry-After header", surface.name)
				}
			case htmlArmPage:
				if response.StatusCode != http.StatusTooManyRequests {
					t.Fatalf("%s browser refusal: status = %d, want 429", surface.name, response.StatusCode)
				}
				if contentType := response.Header.Get("Content-Type"); !strings.HasPrefix(contentType, fiber.MIMETextHTML) {
					t.Fatalf("%s browser refusal content type = %q, want text/html — markup labelled text/plain renders as tags", surface.name, contentType)
				}
				if strings.TrimSpace(response.Header.Get("Retry-After")) == "" {
					t.Fatalf("%s browser refusal answered without a Retry-After header", surface.name)
				}
				if strings.Contains(body, `"error_detail"`) {
					t.Fatalf("%s painted the JSON envelope into a full-page navigation: %q", surface.name, body)
				}
				if !strings.Contains(body, `class="status-error"`) {
					t.Fatalf("%s browser refusal is not the shared status fragment: %q", surface.name, body)
				}
				// The stable key rides next to the localized copy, so the assertion
				// never has to pin the copy itself.
				if !strings.Contains(body, `data-flash-key="common.error.too_many_requests"`) {
					t.Fatalf("%s browser refusal carries no stable flash key: %q", surface.name, body)
				}
				// The same refusal page every other /lang refusal answers (WEB-264):
				// the shared layout, its lang, and the link back to `/`, which a
				// form with no `next` field resolves to.
				requireNativeFormRefusalPage(t, surface.name, body, "en", "common.error.too_many_requests", "/")
				// The limiter answers ahead of the CSRF middleware, so not even
				// its cookie may ride on the refusal.
				for _, cookie := range response.Cookies() {
					t.Errorf("%s: the rate-limited refusal page set the cookie %q", surface.name, cookie.Name)
				}
			}
		})
	}
}

// TestRateLimitedHTMXFlowsRenderLocalizedCopy pins the browser-facing arm of the
// keys that had no copy at all. Three of the five auth limiters were mapped onto
// locale entries; the logout and registration keys were not, so an HTMX refusal
// rendered the machine key itself as the visible message in every language.
func TestRateLimitedHTMXFlowsRenderLocalizedCopy(t *testing.T) {
	handler, database := newRateLimitTestHandlerAndDB(t)

	cases := []struct {
		surface  rateLimitSurface
		flashKey string
	}{
		{surface: rateLimitSurfaces[0], flashKey: "auth.error.too_many_logout_attempts"},
		{surface: rateLimitSurfaces[1], flashKey: "auth.error.too_many_login_attempts"},
		{surface: rateLimitSurfaces[2], flashKey: "auth.error.too_many_register_attempts"},
		{surface: rateLimitSurfaces[3], flashKey: "auth.error.too_many_forgot_password_attempts"},
		{surface: rateLimitSurfaces[4], flashKey: "auth.error.too_many_sso_attempts"},
		{surface: rateLimitSurfaces[9], flashKey: "auth.error.too_many_totp_challenge_attempts"},
		{surface: rateLimitSurfaces[10], flashKey: "auth.error.too_many_password_reset_redeem_attempts"},
	}

	for _, testCase := range cases {
		t.Run(testCase.surface.name, func(t *testing.T) {
			app := newRateLimitEnvelopeTestApp(t, handler, testCase.surface)
			response := spendBudgetAndProbe(t, app, database, testCase.surface, map[string]string{
				"HX-Request":      "true",
				"Accept-Language": "en",
			})
			defer func() { _ = response.Body.Close() }()

			body := string(mustReadAll(t, response))
			if !strings.Contains(body, `class="status-error"`) {
				t.Fatalf("%s htmx refusal is not the shared status fragment: %q", testCase.surface.name, body)
			}
			if !strings.Contains(body, `data-flash-key="`+testCase.flashKey+`"`) {
				t.Fatalf("%s htmx refusal carries no localized key, got %q", testCase.surface.name, body)
			}
			if strings.Contains(body, ">"+testCase.surface.key+"<") {
				t.Fatalf("%s rendered its machine key as the visible message: %q", testCase.surface.name, body)
			}
		})
	}
}

// TestRateLimitSurfaceTableCoversEveryLimiter is what makes the two sweeps above
// a sweep rather than a fix plus an allowlist: it counts the limiter
// registrations in the real configureFiberMiddleware and requires one table row
// per registration, so a limiter added later fails this test until it declares
// the answer it owes.
func TestRateLimitSurfaceTableCoversEveryLimiter(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("server.go"))
	if err != nil {
		t.Fatalf("read server.go: %v", err)
	}

	body := string(source)
	start := strings.Index(body, "func configureFiberMiddleware(")
	if start < 0 {
		t.Fatal("configureFiberMiddleware not found in server.go — update this guard alongside the rename")
	}
	end := strings.Index(body[start:], "\n}\n")
	if end < 0 {
		t.Fatal("could not find the end of configureFiberMiddleware")
	}

	registrations := strings.Count(body[start:start+end], "limiter.New(")
	if registrations == 0 {
		t.Fatal("counted no limiter registrations — the guard is measuring the wrong thing")
	}
	if registrations != len(rateLimitSurfaces) {
		t.Fatalf("configureFiberMiddleware registers %d limiters but the surface table has %d rows; every limiter declares the answer it owes", registrations, len(rateLimitSurfaces))
	}
}

// TestLogoutPathAlsoAnswersThroughTheAppWideAPICatchAllLimiter covers the
// SECOND limiter that reaches DELETE /api/v1/sessions/current: the app-wide
// "/api" catch-all (server.go's app.Use("/api", limiter.New(...)), the same
// mount the "api catch-all" row in rateLimitSurfaces drives on a different
// path), mounted behind the narrower per-IP logout row that the "logout" row
// above spends. WEB-72 fixed the redirect by adding a non-redirecting case in
// respondAuthError, not by removing the path from isV1AuthFormPath — so this
// limiter must keep building the exact spec it always did (auth_form target,
// key "too many requests") for a JSON client, while a plain client now gets
// that spec's 429 + Retry-After instead of the 303 to /login it used to get,
// and an HTMX client is unaffected either way. Drives the real
// configureFiberMiddleware, with the per-IP logout row's own budget left wide
// so only the catch-all trips.
func TestLogoutPathAlsoAnswersThroughTheAppWideAPICatchAllLimiter(t *testing.T) {
	minimalRuntimeEnv(t)
	limits := loadRateLimits(t)
	limits.APIMax = 1
	limits.APIWindow = time.Minute

	newCatchAllTrippedApp := func(t *testing.T) *fiber.App {
		t.Helper()
		handler, _ := newRateLimitTestHandlerAndDB(t)
		app := newFiberApp(runtimeConfig{Location: time.UTC, DefaultLanguage: "en", RateLimits: limits}, handler)
		spend := deleteCurrentSession(t, app, "", "")
		_ = spend.Body.Close()
		return app
	}

	t.Run("json keeps the auth_form target", func(t *testing.T) {
		app := newCatchAllTrippedApp(t)
		request := httptest.NewRequest(http.MethodDelete, "/api/v1/sessions/current", strings.NewReader(""))
		request.Header.Set("Accept", "application/json")
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("probe failed: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429", response.StatusCode)
		}
		payload := map[string]any{}
		if err := json.Unmarshal(mustReadAll(t, response), &payload); err != nil {
			t.Fatalf("unmarshal envelope: %v", err)
		}
		detail, ok := payload["error_detail"].(map[string]any)
		if !ok || detail["target"] != "auth_form" {
			t.Fatalf("error_detail = %v, want target=auth_form — the catch-all limiter must keep the spec it always built for this path", payload["error_detail"])
		}
		if strings.TrimSpace(response.Header.Get("Retry-After")) == "" {
			t.Fatal("answered without a Retry-After header")
		}
	})

	t.Run("plain client gets 429 not a redirect", func(t *testing.T) {
		app := newCatchAllTrippedApp(t)
		request := httptest.NewRequest(http.MethodDelete, "/api/v1/sessions/current", strings.NewReader(""))
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("probe failed: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429 — before WEB-72 this fell to respondAuthError's default arm and redirected to /login", response.StatusCode)
		}
		if strings.TrimSpace(response.Header.Get("Retry-After")) == "" {
			t.Fatal("answered without a Retry-After header")
		}
		if !strings.Contains(string(mustReadAll(t, response)), `"error_detail"`) {
			t.Fatal("expected the mapped-error envelope")
		}
	})

	t.Run("htmx is unaffected", func(t *testing.T) {
		app := newCatchAllTrippedApp(t)
		request := httptest.NewRequest(http.MethodDelete, "/api/v1/sessions/current", strings.NewReader(""))
		request.Header.Set("HX-Request", "true")
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("probe failed: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429", response.StatusCode)
		}
		body := string(mustReadAll(t, response))
		if !strings.Contains(body, `class="status-error"`) {
			t.Fatalf("expected the shared status fragment, got %q", body)
		}
		if strings.Contains(body, `"error_detail"`) {
			t.Fatalf("painted the JSON envelope into an HTMX fragment: %q", body)
		}
	})
}
