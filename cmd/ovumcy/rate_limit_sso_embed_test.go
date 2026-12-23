package main

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

type ssoRequest struct {
	method, path           string
	site, mode, dest, hint string
	cookie, webSocketKey   string
}

type ssoLimitFixture struct {
	app     *fiber.App
	reached map[string]int
}

func newSSOLimitFixture(t *testing.T, loginMax int) *ssoLimitFixture {
	t.Helper()
	fixture := &ssoLimitFixture{app: fiber.New(), reached: map[string]int{}}
	configureFiberMiddleware(fixture.app, runtimeConfig{
		RateLimits: rateLimitSettings{
			LoginMax: loginMax, LoginWindow: time.Minute,
			ForgotPasswordMax: 8, ForgotPasswordWindow: time.Hour,
			APIMax: 300, APIWindow: time.Minute,
		},
	}, newRateLimitTestHandler(t))
	fixture.app.All("/auth/oidc/*", func(c fiber.Ctx) error {
		// Clone: c.Path() points into a buffer the next request overwrites.
		fixture.reached[strings.Clone(strings.ToLower(c.Path()))]++
		return c.SendStatus(http.StatusNoContent)
	})
	return fixture
}

func (fixture *ssoLimitFixture) send(t *testing.T, sent ssoRequest) *http.Response {
	t.Helper()
	request := httptest.NewRequest(sent.method, sent.path, nil)
	request.RemoteAddr = "203.0.113.10:43123"
	for name, value := range map[string]string{
		"Sec-Fetch-Site": sent.site, "Sec-Fetch-Mode": sent.mode, "Sec-Fetch-Dest": sent.dest,
		"Sec-Purpose": sent.hint, "Cookie": sent.cookie, "Sec-WebSocket-Key": sent.webSocketKey,
	} {
		if value != "" {
			request.Header.Set(name, value)
		}
	}
	return mustRateLimitedResponse(t, fixture.app, request)
}

func (fixture *ssoLimitFixture) requireReached(t *testing.T, name string, sent ssoRequest) {
	t.Helper()
	if response := fixture.send(t, sent); response.StatusCode != http.StatusNoContent {
		t.Fatalf("%s: got %d, want the route reached", name, response.StatusCode)
	}
}

func (fixture *ssoLimitFixture) requireSentToLogin(t *testing.T, name string, sent ssoRequest) *http.Response {
	t.Helper()
	before := fixture.reached[strings.ToLower(sent.path)]
	response := fixture.send(t, sent)
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/login" {
		t.Fatalf("%s: got %d to %q, want 303 to /login", name, response.StatusCode, response.Header.Get("Location"))
	}
	if fixture.reached[strings.ToLower(sent.path)] != before {
		t.Fatalf("%s reached the route", name)
	}
	return response
}

var (
	ownSSOStart      = ssoRequest{method: http.MethodGet, path: "/auth/oidc/start", site: "same-origin", mode: "navigate", dest: "document"}
	linkedSSOStart   = ssoRequest{method: http.MethodGet, path: "/auth/oidc/start", site: "cross-site", mode: "navigate", dest: "document"}
	providerFormPost = ssoRequest{method: http.MethodPost, path: security.OIDCCallbackPath, site: "cross-site", mode: "navigate", dest: "document"}
	providerRedirect = ssoRequest{method: http.MethodGet, path: security.OIDCCallbackPath, site: "cross-site", mode: "navigate", dest: "document"}
)

// A page the owner visits can embed SSO routes as often as it likes: nothing
// starts, and the owner's own start and the provider's return keep their whole
// budget.
func TestEmbeddedSSORequestsSpendNoSignInAttempt(t *testing.T) {
	fixture := newSSOLimitFixture(t, 3)
	for name, embed := range map[string]ssoRequest{
		"image of the start":       {method: http.MethodGet, path: "/auth/oidc/start", site: "cross-site", mode: "no-cors", dest: "image"},
		"start in another case":    {method: http.MethodGet, path: "/AUTH/OIDC/Start/", site: "cross-site", mode: "no-cors", dest: "image"},
		"frame of the start":       {method: http.MethodGet, path: "/auth/oidc/start", site: "cross-site", mode: "navigate", dest: "iframe"},
		"fetch of the start":       {method: http.MethodGet, path: "/auth/oidc/start", site: "same-site", mode: "no-cors", dest: "empty"},
		"fetch naming only a mode": {method: http.MethodGet, path: "/auth/oidc/start", site: "cross-site", mode: "no-cors"},
		"prefetch of the start":    {method: http.MethodGet, path: "/auth/oidc/start", site: "same-origin", mode: "navigate", dest: "document", hint: "prefetch"},
		"own frame of the start":   {method: http.MethodGet, path: "/auth/oidc/start", site: "same-origin", mode: "navigate", dest: "iframe"},
		"image of the callback":    {method: http.MethodGet, path: security.OIDCCallbackPath, site: "cross-site", mode: "no-cors", dest: "image"},
		"post to the callback":     {method: http.MethodPost, path: security.OIDCCallbackPath, site: "cross-site", mode: "no-cors", dest: "empty"},
		// Chromium states no Fetch Metadata on a handshake.
		"websocket to the start":    {method: http.MethodGet, path: "/auth/oidc/start", webSocketKey: "AAAAAAAAAAAAAAAAAAAAAA=="},
		"websocket to the callback": {method: http.MethodGet, path: security.OIDCCallbackPath, webSocketKey: "AAAAAAAAAAAAAAAAAAAAAA=="},
		"image of the logout":       {method: http.MethodGet, path: "/auth/oidc/logout", site: "cross-site", mode: "no-cors", dest: "image"},
	} {
		for range 4 {
			response := fixture.requireSentToLogin(t, name, embed)
			if cookies := response.Header.Values("Set-Cookie"); len(cookies) != 0 {
				t.Fatalf("%s wrote %d cookie(s)", name, len(cookies))
			}
		}
	}

	fixture.requireReached(t, "own start", ownSSOStart)
	fixture.requireReached(t, "provider form post", providerFormPost)
	fixture.requireReached(t, "provider redirect", providerRedirect)
	fixture.requireSentToLogin(t, "own start past the budget", ownSSOStart)
}

// A start from elsewhere that is a page load may start a flow, so it is
// counted: apart from the owner's own budget, and up to the same number.
func TestSSOStartsFromElsewhereHaveABudgetOfTheirOwn(t *testing.T) {
	fixture := newSSOLimitFixture(t, 2)
	bookmark := linkedSSOStart
	bookmark.site = "none"
	fixture.requireReached(t, "link", linkedSSOStart)
	fixture.requireReached(t, "bookmark", bookmark)
	for range 3 {
		fixture.requireSentToLogin(t, "link past the budget", linkedSSOStart)
		fixture.requireSentToLogin(t, "bookmark past the budget", bookmark)
	}

	fixture.requireReached(t, "own start", ownSSOStart)
	fixture.requireReached(t, "provider form post", providerFormPost)
	fixture.requireSentToLogin(t, "own start past the budget", ownSSOStart)
}

// The router folds case and trailing slashes, so a link in another spelling
// reaches the start and must draw on the same separate budget.
func TestSSOStartsFromElsewhereAreSplitOffInEverySpelling(t *testing.T) {
	for _, path := range append([]string{linkedSSOStart.path}, routableSpellings(linkedSSOStart.path)...) {
		for _, site := range []string{"cross-site", "same-site", "none"} {
			fixture := newSSOLimitFixture(t, 1)
			foreign, own := linkedSSOStart, ownSSOStart
			foreign.path, foreign.site, own.path = path, site, path
			name := site + " " + path
			fixture.requireReached(t, name, foreign)
			fixture.requireSentToLogin(t, name+" past the budget", foreign)
			fixture.requireSentToLogin(t, "canonical spelling after "+name, linkedSSOStart)
			fixture.requireReached(t, "own start after "+name, own)
			fixture.requireSentToLogin(t, "own start past the budget, "+path, ownSSOStart)
		}
	}
}

// A browser without Fetch Metadata is counted on the owner's budget, as before.
func TestSSORequestsWithoutFetchMetadataAreCounted(t *testing.T) {
	fixture := newSSOLimitFixture(t, 1)
	bare := ssoRequest{method: http.MethodGet, path: "/auth/oidc/start"}
	fixture.requireReached(t, "bare start", bare)
	fixture.requireSentToLogin(t, "second bare start", bare)
	fixture.requireSentToLogin(t, "own start after it", ownSSOStart)
}

// An embedding page can learn whether a redirect stayed on this origin (its own
// Content-Security-Policy reports one that left), so the answer must not depend
// on what the browser holds for this server.
func TestAnEmbeddedSSOStartAnswersTheSameWithAndWithoutAFlowCookie(t *testing.T) {
	fixture := newSSOLimitFixture(t, 8)
	var logged bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(writer) })

	embed := ssoRequest{method: http.MethodGet, path: "/auth/oidc/start", site: "cross-site", mode: "no-cors", dest: "image"}
	answer := func(cookie string) string {
		t.Helper()
		embed.cookie = cookie
		response := fixture.requireSentToLogin(t, "embed", embed)
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatalf("read the body: %v", err)
		}
		response.Header.Del("Date")
		var headers bytes.Buffer
		if err := response.Header.Write(&headers); err != nil {
			t.Fatalf("write the headers: %v", err)
		}
		return headers.String() + string(body)
	}
	if without, with := answer(""), answer("__Host-ovumcy_oidc_binder=anything"); without != with {
		t.Fatalf("the answer depends on the cookie:\n%s\n---\n%s", without, with)
	}
}
