package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// The mapped error envelope is an APP-WIDE contract: every rejection the app
// emits carries {error, error_detail} with a stable key, negotiated into the
// shared status fragment for the browser flows. It used to hold for exactly
// three statuses — the two pre-routing rejections (413, 431) and the
// request-budget 503 — while every other explicit *fiber.Error fell through to
// `c.Status(code).SendString(fiberErr.Message)`, i.e. the framework's bare
// English regardless of what the client asked for. That covered the CSRF 403
// (every mutating route), the `POST /lang` 400, the OIDC logout-bridge 400, the
// calendar-feed 500, and anything fiber raises for a request it cannot route.
//
// The tests below are the class sweep for that defect, not a fix for its four
// known instances: the first walks statuses rather than call sites, so a status
// nothing raises today is covered the day something starts raising it.

// transportEnvelopeExpectation is the enveloped answer one status must produce.
type transportEnvelopeExpectation struct {
	key      string
	category string
}

// transportEnvelopeStatuses enumerates the statuses an explicit *fiber.Error can
// carry. Three of them deliberately share a spec defined elsewhere, so one
// status keeps one key no matter which layer produced it: 401 with the auth
// guard, 404 with the route-level not-found, 429 with the rate limiters.
var transportEnvelopeStatuses = map[int]transportEnvelopeExpectation{
	fiber.StatusBadRequest:                  {key: "bad_request", category: "validation"},
	fiber.StatusUnauthorized:                {key: "unauthorized", category: "unauthorized"},
	fiber.StatusForbidden:                   {key: "forbidden", category: "forbidden"},
	fiber.StatusNotFound:                    {key: "not found", category: "not_found"},
	fiber.StatusMethodNotAllowed:            {key: "method_not_allowed", category: "validation"},
	fiber.StatusRequestEntityTooLarge:       {key: "request_too_large", category: "too_large"},
	fiber.StatusUnsupportedMediaType:        {key: "unsupported_media_type", category: "validation"},
	fiber.StatusTooManyRequests:             {key: "too many requests", category: "rate_limited"},
	fiber.StatusRequestHeaderFieldsTooLarge: {key: "request_headers_too_large", category: "too_large"},
	fiber.StatusInternalServerError:         {key: "internal_error", category: "internal"},
	fiber.StatusServiceUnavailable:          {key: "service_unavailable", category: "internal"},
	// Not in the mapped table: an unlisted status must still be enveloped, from
	// its class rather than from fiber's text. 418 and 507 are chosen because
	// nothing in the app raises them, so only the fallback can answer them.
	fiber.StatusTeapot:              {key: "request_rejected", category: "validation"},
	fiber.StatusInsufficientStorage: {key: "internal_error", category: "internal"},
}

// TestOvumcyErrorHandlerEnvelopesEveryFiberErrorStatus is the no-allowlist half
// of the contract: it drives the real top-level handler with one explicit
// *fiber.Error per status and requires the mapped envelope every time. A status
// added to the mapped table later inherits the assertion by being named here;
// one that is never added is still covered by the two fallback rows.
func TestOvumcyErrorHandlerEnvelopesEveryFiberErrorStatus(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: newOvumcyErrorHandler(newRateLimitTestHandler(t), false)})
	app.Get("/probe/:status", func(c fiber.Ctx) error {
		status, err := strconv.Atoi(c.Params("status"))
		if err != nil {
			return err
		}
		// A message no client may ever see, standing in for the internal detail a
		// wrapped error can carry.
		return fiber.NewError(status, "ovumcy-internal-detail-marker")
	})

	for status, want := range transportEnvelopeStatuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/probe/"+strconv.Itoa(status), nil)
			request.Header.Set("Accept", "application/json")

			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("probe %d: %v", status, err)
			}
			defer func() { _ = response.Body.Close() }()

			if response.StatusCode != status {
				t.Fatalf("status = %d, want %d — the handler must preserve an explicit fiber error's status", response.StatusCode, status)
			}
			body := mustReadAll(t, response)
			if strings.Contains(string(body), "ovumcy-internal-detail-marker") {
				t.Fatalf("the fiber error's message reached the response body: %q", body)
			}
			if bare := http.StatusText(status); bare != "" && strings.TrimSpace(string(body)) == bare {
				t.Fatalf("status %d answered with the framework's bare text %q; the envelope is app-wide", status, body)
			}
			assertTransportErrorEnvelope(t, body, want.key, want.category)
		})
	}
}

// TestCSRFDenialAnswersThroughTheEnvelope covers the widest instance of the
// defect: the CSRF middleware answers `fiber.ErrForbidden` for every mutating
// route, so before this change every CSRF refusal in the app — API client and
// browser alike — was the bare string "Forbidden". Probed on POST
// /api/v1/sessions (the login form): one of the plain auth-form pages WEB-84
// moves off the raw envelope for a plain browser Accept — see "browser
// accept" below. Logout (POST /logout, DELETE /api/v1/sessions/current) is
// deliberately not the probe here any more: its own answer is a decision for
// a separate issue, and TestCSRFDenialOnLogoutStaysEnveloped pins it
// unchanged.
//
// The HTMX arm is the browser-facing half: the app's own forms submit through
// HTMX, so an expired token there must render the shared status-error fragment
// with a stable key rather than dumping framework text into the page.
func TestCSRFDenialAnswersThroughTheEnvelope(t *testing.T) {
	app := newCSRFGuardTestApp(t)

	t.Run("json client", func(t *testing.T) {
		response := csrfDeniedRequest(t, app, http.MethodPost, "/api/v1/sessions", map[string]string{"Accept": "application/json"})
		defer func() { _ = response.Body.Close() }()

		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", response.StatusCode)
		}
		body := mustReadAll(t, response)
		if strings.TrimSpace(string(body)) == "Forbidden" {
			t.Fatalf("csrf denial answered with fiber's bare text: %q", body)
		}
		// The CSRF refusal answers under a key of its own, not the 403 the role
		// guards share, so a client can tell a stale token from a forbidden account.
		assertTransportErrorEnvelope(t, body, "csrf_refused", "forbidden")
	})

	// A plain browser form post (no HX-Request, Accept: text/html) to a plain
	// auth-form page now shares the HTMX branch's shared status-error fragment
	// (WEB-84), not the JSON envelope's non-HTMX branch it used to share: the
	// envelope painted into the browser window as text is exactly the defect
	// this moves off of. JSON/HTMX callers on this same route are unchanged —
	// the "json client" and "htmx flow" subtests pin that.
	t.Run("browser accept", func(t *testing.T) {
		response := csrfDeniedRequest(t, app, http.MethodPost, "/api/v1/sessions", map[string]string{"Accept": "text/html,application/xhtml+xml"})
		defer func() { _ = response.Body.Close() }()

		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", response.StatusCode)
		}
		body := mustReadAll(t, response)
		if json.Valid(body) {
			t.Fatalf("csrf denial painted the raw JSON envelope into the browser: %q", body)
		}
		contentType := response.Header.Get(fiber.HeaderContentType)
		if !strings.HasPrefix(contentType, fiber.MIMETextHTML) ||
			!strings.Contains(string(body), `class="status-error"`) ||
			!strings.Contains(string(body), `data-flash-key="common.error.csrf_refused"`) {
			t.Fatalf("expected the shared page-form status fragment, got %q (%q)", contentType, body)
		}
	})

	t.Run("htmx flow", func(t *testing.T) {
		response := csrfDeniedRequest(t, app, http.MethodPost, "/api/v1/sessions", map[string]string{"HX-Request": "true"})
		defer func() { _ = response.Body.Close() }()

		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", response.StatusCode)
		}
		body := string(mustReadAll(t, response))
		if strings.TrimSpace(body) == "Forbidden" {
			t.Fatalf("csrf denial answered with fiber's bare text: %q", body)
		}
		if !strings.Contains(body, `class="status-error"`) {
			t.Fatalf("expected the shared status-error fragment for an HTMX flow, got %q", body)
		}
		// The stable key rides next to the localized copy, so the assertion never
		// has to pin the copy itself.
		if !strings.Contains(body, `data-flash-key="common.error.csrf_refused"`) {
			t.Fatalf("expected the stable flash key on the HTMX csrf fragment, got %q", body)
		}
	})
}

// TestCSRFDenialOnLogoutStaysEnveloped pins WEB-84's explicit exclusion:
// logout is not one of the plain-form auth pages this issue moves to the
// page-form fragment. No <form> can submit DELETE, and POST /logout replaces
// the page the owner was already looking at rather than re-rendering a form
// the owner is about to retry — so its own answer (flash-redirect, fragment,
// or the envelope kept here) is a decision for a separate issue. A CSRF
// refusal on either logout route keeps answering the mapped JSON envelope for
// a plain browser Accept, same as before this PR.
func TestCSRFDenialOnLogoutStaysEnveloped(t *testing.T) {
	app := newCSRFGuardTestApp(t)

	for _, route := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "DELETE /api/v1/sessions/current", method: http.MethodDelete, path: "/api/v1/sessions/current"},
		{name: "POST /logout", method: http.MethodPost, path: "/logout"},
	} {
		t.Run(route.name, func(t *testing.T) {
			response := csrfDeniedRequest(t, app, route.method, route.path, map[string]string{"Accept": "text/html,application/xhtml+xml"})
			defer func() { _ = response.Body.Close() }()

			if response.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", response.StatusCode)
			}
			assertTransportErrorEnvelope(t, mustReadAll(t, response), "csrf_refused", "forbidden")
		})
	}
}

// plainAuthFormPageProbeRoutes is the WEB-84 sweep: every plain (no HTMX, no
// JavaScript interception assumed) browser-form auth route whose CSRF refusal
// now answers the shared page-form status fragment instead of the JSON
// envelope for a plain browser Accept. "Recovery" folds into forgot/reset
// password below — there is no separate recovery route. /auth/oidc/start,
// /auth/oidc/callback and the logout bridge carry no entry: start and the
// bridge are GET-only (CSRF never validates a safe method) and the callback is
// CSRF-exempt, protected instead by the sealed one-time state cookie.
// /auth/oidc/link-confirm carries no entry either — its route is unreachable
// today and a sibling issue removes it.
// back is the fixed page each route's fragment must link to — the page that
// renders the form the refusal was submitted from. None of these forms carry
// a `next` field, unlike POST /lang, so the fragment cannot read the back
// link from the request; it comes from api.plainAuthFormPageBackPaths
// instead. Read from routes.go, not guessed.
var plainAuthFormPageProbeRoutes = []struct {
	name string
	path string
	back string
}{
	{name: "login", path: "/api/v1/sessions", back: "/login"},
	{name: "register", path: "/api/v1/users", back: "/register"},
	{name: "forgot-password", path: "/api/v1/password-resets", back: "/forgot-password"},
	{name: "reset-password", path: "/api/v1/password-resets/redeem", back: "/reset-password"},
	{name: "2fa challenge", path: "/api/v1/sessions/2fa-challenge", back: "/auth/2fa"},
}

// TestCSRFDenialOnPlainAuthFormPagesAnswersTheFragment is the per-route sweep
// WEB-84 asks for: a CSRF-refused plain browser POST to any of these routes
// must answer the page-form refusal page (the shared layout around the status,
// the /lang shape, #862, WEB-264), never the raw JSON envelope — while a JSON or HTMX caller on the SAME route
// keeps the mapped envelope / HTMX fragment unchanged.
func TestCSRFDenialOnPlainAuthFormPagesAnswersTheFragment(t *testing.T) {
	app := newCSRFGuardTestApp(t)

	for _, route := range plainAuthFormPageProbeRoutes {
		t.Run(route.name, func(t *testing.T) {
			t.Run("browser accept", func(t *testing.T) {
				response := csrfDeniedRequest(t, app, http.MethodPost, route.path, map[string]string{"Accept": "text/html,application/xhtml+xml"})
				defer func() { _ = response.Body.Close() }()

				if response.StatusCode != http.StatusForbidden {
					t.Fatalf("status = %d, want 403", response.StatusCode)
				}
				body := mustReadAll(t, response)
				if json.Valid(body) {
					t.Fatalf("%s: csrf denial painted the raw JSON envelope into the browser: %q", route.name, body)
				}
				contentType := response.Header.Get(fiber.HeaderContentType)
				if !strings.HasPrefix(contentType, fiber.MIMETextHTML) ||
					!strings.Contains(string(body), `class="status-error"`) ||
					!strings.Contains(string(body), `data-flash-key="common.error.csrf_refused"`) {
					t.Fatalf("%s: expected the shared page-form status fragment, got %q (%q)", route.name, contentType, body)
				}
				// The whole refusal page (WEB-264), its one link back to the
				// form's own page, and no cookie beyond the CSRF middleware's own.
				requireNativeFormRefusalPage(t, route.name, string(body), "en", "common.error.csrf_refused", route.back)
				requireOnlyCSRFCookie(t, route.name, response)
			})

			t.Run("json client", func(t *testing.T) {
				response := csrfDeniedRequest(t, app, http.MethodPost, route.path, map[string]string{"Accept": "application/json"})
				defer func() { _ = response.Body.Close() }()

				if response.StatusCode != http.StatusForbidden {
					t.Fatalf("status = %d, want 403", response.StatusCode)
				}
				assertTransportErrorEnvelope(t, mustReadAll(t, response), "csrf_refused", "forbidden")
			})

			t.Run("htmx flow", func(t *testing.T) {
				response := csrfDeniedRequest(t, app, http.MethodPost, route.path, map[string]string{"HX-Request": "true"})
				defer func() { _ = response.Body.Close() }()

				if response.StatusCode != http.StatusForbidden {
					t.Fatalf("status = %d, want 403", response.StatusCode)
				}
				body := string(mustReadAll(t, response))
				if !strings.Contains(body, `class="status-error"`) || !strings.Contains(body, `data-flash-key="common.error.csrf_refused"`) {
					t.Fatalf("%s: expected the shared status-error fragment for an HTMX flow, got %q", route.name, body)
				}
				// The bare HTMX status-error fragment (apiError's HTMX arm, via
				// localizedStatusErrorMarkup) carries no back link — only the
				// plain-auth-form-page branch's sendStatusFragmentWithBackLink adds
				// one. Asserting its absence here is what makes this subtest catch a
				// dropped HTMX exclusion in isPlainAuthFormPageNavigation: without the
				// exclusion an HTMX request would take the plain-auth-form-page branch
				// instead and this fragment would carry the fixed <a href="...home
				// page..."> back link the "browser accept" subtest above already
				// requires.
				if strings.Contains(body, "<a href=") {
					t.Fatalf("%s: expected the bare HTMX fragment with no back link, got %q", route.name, body)
				}
			})
		})
	}
}

// TestUnmatchedRouteAnswersThroughTheEnvelope pins the request the framework
// itself rejects. The composition root's NotFound catch-all is what keeps this
// out of fiber's own 404 text; the assertion is that a path nobody registered
// answers in the app's format, whichever layer ends up producing it — so
// removing the catch-all cannot silently restore "Cannot GET /...".
func TestUnmatchedRouteAnswersThroughTheEnvelope(t *testing.T) {
	app := newCSRFGuardTestApp(t)

	request := httptest.NewRequest(http.MethodGet, "/no-such-route-exists", nil)
	request.Header.Set("Accept", "application/json")

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("unmatched route request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", response.StatusCode)
	}
	body := mustReadAll(t, response)
	if strings.Contains(string(body), "Cannot GET") {
		t.Fatalf("unmatched route answered with fiber's bare text: %q", body)
	}
	assertTransportErrorEnvelope(t, body, "not found", "not_found")
}

// TestLanguageSwitchRejectionAnswersThroughTheEnvelope covers the one app
// handler that returns a naked fiber sentinel on a validation failure.
// It is a public, unauthenticated route reachable from every page's language
// switcher, so its rejection was the bare "Bad Request" for anyone who
// submitted the form without a language.
//
// Driven through the real middleware stack (newCSRFGuardTestApp -> the actual
// composition-root wiring, CSRF included), for all three carriers: a JSON
// caller keeps the mapped envelope, while a plain HTML navigation — this
// route's primary client, with no HTMX and no JavaScript behind it — gets the
// localized status an HTMX request already got, as a page in the shared layout
// (WEB-264), matching the route's 429 and 500. WEB-71.
func TestLanguageSwitchRejectionAnswersThroughTheEnvelope(t *testing.T) {
	app := newCSRFGuardTestApp(t)
	token, cookie := issueCSRFFormCredentials(t, app)

	clients := []struct {
		name     string
		headers  map[string]string
		fragment bool
	}{
		{name: "JSON caller", headers: map[string]string{"Accept": fiber.MIMEApplicationJSON}},
		{name: "form submission", fragment: true},
		{name: "HTMX request", headers: map[string]string{"HX-Request": "true", "Accept": fiber.MIMEApplicationJSON}, fragment: true},
	}

	for _, client := range clients {
		t.Run(client.name, func(t *testing.T) {
			form := url.Values{"csrf_token": {token}, "lang": {"   "}, "next": {"/calendar"}}
			request := httptest.NewRequest(http.MethodPost, "/lang", strings.NewReader(form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.Header.Set("Cookie", cookie)
			for name, value := range client.headers {
				request.Header.Set(name, value)
			}

			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("language switch request failed: %v", err)
			}
			defer func() { _ = response.Body.Close() }()

			// 400 rather than 403 is itself part of the assertion: it proves
			// the request carried a valid token and reached the handler, so
			// the rejection under test is the handler's own and not the CSRF
			// middleware's.
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 — a blank language must be refused by the handler, not by CSRF", response.StatusCode)
			}
			body := mustReadAll(t, response)
			if strings.TrimSpace(string(body)) == "Bad Request" {
				t.Fatalf("language switch rejection answered with fiber's bare text: %q", body)
			}
			contentType := response.Header.Get(fiber.HeaderContentType)
			if client.fragment {
				if !strings.HasPrefix(contentType, fiber.MIMETextHTML) || json.Valid(body) ||
					!strings.Contains(string(body), `class="status-error"`) ||
					!strings.Contains(string(body), `data-flash-key="common.error.bad_request"`) {
					t.Fatalf("%s: answered 400 as %q (%q), want the text/html status fragment carrying the bad_request key", client.name, contentType, body)
				}
				if client.headers["HX-Request"] == "" {
					requireNativeFormRefusalPage(t, client.name, string(body), "en", "common.error.bad_request", "/calendar")
					requireOnlyCSRFCookie(t, client.name, response)
				}
				return
			}
			assertTransportErrorEnvelope(t, body, "bad_request", "validation")
		})
	}
}

// envelopeExemptRoutes is the closed set of registered routes whose rejections
// deliberately answer OUTSIDE the app-wide envelope, each with the reason it is
// exempt. It is a declared set rather than an inference because the exemption is
// a decision: adding a route here is how a fixed-body answer gets agreed, and
// the sweep below refuses to let one appear without that step.
//
// All three are public, cookieless and consumed by something other than a client
// of this API — an operator's health check, a calendar application — so the
// envelope's own justification (a client that learned to parse {error,
// error_detail} for one rejection must not meet bare English on the next) does
// not reach them, while its costs do: the envelope negotiates its shape from the
// caller's Accept/HX-Request headers and carries localized copy, which would let
// an anonymous caller pick the shape of the answer on a surface that has no UI.
//
// The feed's exemption covers its NOT-FOUND answer, not the route wholesale:
// the 404 must stay one fixed, cause-free status-text body ("Not Found") for a
// malformed token, an unknown selector, a wrong verifier and a disabled feed
// alike, so it cannot take an envelope that varies with the caller's headers.
// Its per-IP 429 is the opposite case — a limiter refusal answers through the
// same negotiated path on every route (RespondCalendarFeedRateLimited), pinned
// by the rate-limit envelope regressions — and this sweep never sees it: the
// probe token provokes only the 404.
var envelopeExemptRoutes = map[string]string{
	"GET /healthz": "liveness probe: a fixed one-word JSON body in both outcomes, parsed by the container health check",
	"GET /readyz":  "readiness probe: a fixed one-word JSON body in both outcomes, and it must never name the engine, the path, or the error",
	"GET /calendar/feed/:token.ics": "cookieless .ics feed: one identical, cause-free 404 — the fixed status-text body — for a malformed " +
		"token, an unknown selector, a wrong verifier and a disabled feed alike (docs/SECURITY_INVARIANTS.md -> Calendar feed " +
		"subscription); its per-IP 429 answers the shared limiter envelope like every other route",
}

// TestEveryRejectionOutsideTheDeclaredExemptionsCarriesTheEnvelope walks the
// REAL route table and answers the question the status sweep above cannot: that
// one drives statuses through the top-level ErrorHandler, so it never sees a
// handler that answers with c.SendStatus and reaches no ErrorHandler at all.
// docs/openapi.yaml claimed the envelope covered every rejection the server
// emits; the calendar feed's 404 and its rate-limited 429 were both bare status
// text at the time, and no status-driven test could have noticed. (The 429 has
// since joined the shared limiter path; the 404's fixed text is the declared
// exemption.)
//
// The sweep is routes, not call sites, so a route added later inherits the
// assertion by existing. It requires both halves to be observed — at least one
// enveloped rejection and at least one exempt one — because a sweep that
// happened to provoke no rejection at all would otherwise pass having checked
// nothing.
func TestEveryRejectionOutsideTheDeclaredExemptionsCarriesTheEnvelope(t *testing.T) {
	app := newCSRFGuardTestApp(t)

	registered := map[string]struct{}{}
	for _, route := range app.GetRoutes(true) {
		registered[route.Method+" "+route.Path] = struct{}{}
	}
	for key := range envelopeExemptRoutes {
		if _, ok := registered[key]; !ok {
			t.Fatalf("exempt route %q is not registered — an exemption that names nothing hides the next route that needs one", key)
		}
	}

	enveloped, exempt := 0, 0
	for _, route := range app.GetRoutes(true) {
		if route.Method != fiber.MethodGet {
			// Safe methods only: a mutating probe is refused by CSRF before it
			// reaches its handler, which measures the middleware rather than the
			// route (TestCSRFDenialAnswersThroughTheEnvelope owns that case).
			continue
		}
		key := route.Method + " " + route.Path
		reason, isExempt := envelopeExemptRoutes[key]

		request := httptest.NewRequest(http.MethodGet, concreteEnvelopeProbePath(route.Path), nil)
		request.Header.Set("Accept", "application/json")
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		body := mustReadAll(t, response)
		_ = response.Body.Close()

		if response.StatusCode < 400 {
			continue
		}
		if isExempt {
			exempt++
			if bytes.Contains(body, []byte("error_detail")) {
				t.Errorf("%s answered %d with the mapped envelope, but it is declared exempt (%s) — if this is the feed's rate-limit 429 the envelope is correct and the sweep gained a probe it never had (see the exemption comment); otherwise remove the exemption or the envelope", key, response.StatusCode, reason)
			}
			continue
		}
		enveloped++
		if !bytes.Contains(body, []byte("error_detail")) {
			t.Errorf("%s answered %d outside the envelope with %q. Either route it through the mapped error path, or declare it in envelopeExemptRoutes and say so in docs/openapi.yaml", key, response.StatusCode, body)
		}
	}

	if enveloped == 0 || exempt == 0 {
		t.Fatalf("the sweep observed %d enveloped and %d exempt rejections; it needs both to be meaningful — recheck route discovery", enveloped, exempt)
	}
}

// concreteEnvelopeProbePath turns a registered route pattern into a requestable
// path. A ":param" carrying a literal suffix keeps it (the calendar feed's
// ".ics" is part of the pattern, not of the parameter), so a route added later
// with a parameter this file has never seen still resolves.
func concreteEnvelopeProbePath(routePath string) string {
	known := map[string]string{":date": "2026-01-15", ":id": "1"}
	segments := strings.Split(routePath, "/")
	for index, segment := range segments {
		if !strings.HasPrefix(segment, ":") {
			continue
		}
		if value, ok := known[segment]; ok {
			segments[index] = value
			continue
		}
		if _, suffix, hasSuffix := strings.Cut(segment, "."); hasSuffix {
			segments[index] = "probe." + suffix
			continue
		}
		segments[index] = "probe"
	}
	return strings.Join(segments, "/")
}

// TestProbeEndpointsKeepFixedOneWordBodies is the positive half of two of the
// three declared exemptions. /healthz and /readyz answer fixed one-word JSON in
// both outcomes: they are unauthenticated, so a localized envelope would put
// translated text — and a shape that varies with the caller's Accept header —
// on the surface an operator's probe parses. The feed's half of the same
// contract is `TestCalendarFeedReturnsBare404WithoutOracleForBadTokens`; its
// 429 answers the shared limiter envelope, owned by the rate-limit negotiation
// tests.
func TestProbeEndpointsKeepFixedOneWordBodies(t *testing.T) {
	app := newCSRFGuardTestApp(t)

	for _, path := range []string{"/healthz", "/readyz"} {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			request.Header.Set("Accept", "application/json")

			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("probe %s: %v", path, err)
			}
			defer func() { _ = response.Body.Close() }()

			body := mustReadAll(t, response)
			payload := map[string]any{}
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("%s must answer JSON, got %q: %v", path, body, err)
			}
			if _, ok := payload["error_detail"]; ok {
				t.Fatalf("%s must not carry the mapped error envelope, got %q", path, body)
			}
			if len(payload) != 1 {
				t.Fatalf("%s must answer a fixed one-word body, got %q", path, body)
			}
		})
	}
}

// csrfDeniedRequest sends a token-less mutation to method+path, so the CSRF
// middleware refuses it before any handler runs — the shared probe behind
// every CSRF-denial test in this file.
func csrfDeniedRequest(t *testing.T, app *fiber.App, method string, path string, headers map[string]string) *http.Response {
	t.Helper()

	request := httptest.NewRequest(method, path, strings.NewReader(""))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for name, value := range headers {
		request.Header.Set(name, value)
	}

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("token-less %s %s failed: %v", method, path, err)
	}
	return response
}

var csrfTokenMetaPattern = regexp.MustCompile(`<meta name="csrf-token" content="([^"]+)"`)

// issueCSRFFormCredentials fetches a page and returns the token/cookie pair a
// real form submission carries, so a test can reach a handler that sits behind
// the CSRF middleware.
func issueCSRFFormCredentials(t *testing.T, app *fiber.App) (string, string) {
	t.Helper()

	return issueCSRFFormCredentialsNamed(t, app, "ovumcy_csrf")
}

// issueCSRFFormCredentialsNamed is issueCSRFFormCredentials for a stack whose
// CSRF cookie goes out under csrfCookieName (`__Host-ovumcy_csrf` under
// COOKIE_SECURE).
func issueCSRFFormCredentialsNamed(t *testing.T, app *fiber.App, csrfCookieName string) (string, string) {
	t.Helper()

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/login", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("login page request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	match := csrfTokenMetaPattern.FindStringSubmatch(string(mustReadAll(t, response)))
	if len(match) < 2 || strings.TrimSpace(match[1]) == "" {
		t.Fatal("expected the login page to carry a csrf token meta tag")
	}

	for _, candidate := range response.Cookies() {
		if candidate.Name == csrfCookieName {
			return match[1], candidate.Name + "=" + candidate.Value
		}
	}
	t.Fatalf("expected the csrf middleware to set the %s cookie", csrfCookieName)
	return "", ""
}

func mustReadAll(t *testing.T, response *http.Response) []byte {
	t.Helper()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return body
}
