package main

import (
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The securityHeadersMiddleware tests in main_test.go mount the middleware on
// a bare fiber app and compare against the constant it emits, so they hold
// with the production mount removed and with any policy the constant names.
// These two read the headers off the app newFiberApp assembles.

// TestSecurityHeadersReachPagesAndAPIOnTheProductionStack requests one HTML
// page and one /api/v1 route through the production middleware chain and
// route table.
func TestSecurityHeadersReachPagesAndAPIOnTheProductionStack(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)

	for _, path := range []string{"/login", "/api/v1/users/current"} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		_ = response.Body.Close()
		if response.StatusCode == http.StatusNotFound {
			t.Fatalf("GET %s answered 404: the probe no longer reaches a real route", path)
		}
		assertDefaultSecurityHeaders(t, response, false)
	}
}

// TestSecurityHeadersSurviveAStaticMissOnTheProductionStack covers the path
// where fasthttp's file server resets the response before the static
// middleware falls through to the NotFound page: a directory with no index, the
// mount root, and an absent file. Each must answer with the full header set and
// no-store, like any other rendered page.
func TestSecurityHeadersSurviveAStaticMissOnTheProductionStack(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)

	for _, path := range []string{"/static/css/", "/static/", "/static/js/absent.js"} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s answered %d: the probe no longer reaches the static miss", path, response.StatusCode)
		}
		assertDefaultSecurityHeaders(t, response, false)
	}
}

// TestNoStoreReachesPathsThatOnlyShareTheStaticPrefixOnTheProductionStack
// covers paths the /static mount never serves but whose spelling starts with
// it: they reach the NotFound page, which renders for whoever is signed in, so
// the static exemption from no-store must stop at the segment boundary.
func TestNoStoreReachesPathsThatOnlyShareTheStaticPrefixOnTheProductionStack(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)

	for _, path := range []string{"/staticfoo", "/static.js", "/staticx/app.js"} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s answered %d: the probe no longer reaches the NotFound page", path, response.StatusCode)
		}
		assertDefaultSecurityHeaders(t, response, false)
	}
}

// TestCrawlersAreToldToStayOutOnTheProductionStack pins both halves of the
// opt-out: every response asks not to be indexed or followed, and /robots.txt
// disallows the whole instance for a crawler that reads it before fetching.
func TestCrawlersAreToldToStayOutOnTheProductionStack(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)

	for _, path := range []string{"/login", "/robots.txt"} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			t.Fatalf("read GET %s body: %v", path, err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET %s answered %d, want 200", path, response.StatusCode)
		}
		if got := response.Header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Fatalf("GET %s: X-Robots-Tag = %q, want %q", path, got, "noindex, nofollow")
		}
		if path != "/robots.txt" {
			continue
		}
		if got := response.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Fatalf("GET /robots.txt: Content-Type = %q, want text/plain; charset=utf-8", got)
		}
		if got := string(body); got != "User-agent: *\nDisallow: /\n" {
			t.Fatalf("GET /robots.txt body = %q", got)
		}
	}
}

// TestContentSecurityPolicyIsServedVerbatimOnTheProductionStack pins the whole
// served string as a literal, independent of the constant that emits it: the
// directive-set test below tolerates reordering and spacing, this one makes
// any change to the policy a reviewed edit of this line.
func TestContentSecurityPolicyIsServedVerbatimOnTheProductionStack(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)

	const want = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'; worker-src 'none'; require-trusted-types-for 'script'; trusted-types ovumcy-htmx ovumcy"
	for _, path := range []string{"/login", "/api/v1/users/current"} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		_ = response.Body.Close()
		if got := response.Header.Get("Content-Security-Policy"); got != want {
			t.Fatalf("GET %s: Content-Security-Policy =\n  %q\nwant\n  %q", path, got, want)
		}
	}
}

// TestContentSecurityPolicyNamesNoOtherOriginOnTheProductionStack pins the
// policy the browser receives as literals, not through the constant that
// emits it: the instance loads no script, style, image, font, frame or
// connection from another origin, which is what keeps analytics, telemetry
// and third-party identifiers out of every page.
// The Trusted Types directives list a sink group and policy names, which load
// nothing; the source check skips them and the want map pins them whole.
var trustedTypesDirectives = map[string]bool{"require-trusted-types-for": true, "trusted-types": true}

func TestContentSecurityPolicyNamesNoOtherOriginOnTheProductionStack(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/login", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("GET /login failed: %v", err)
	}
	_ = response.Body.Close()

	policy := response.Header.Get("Content-Security-Policy")
	if policy == "" {
		t.Fatal("GET /login carries no Content-Security-Policy")
	}
	got := map[string][]string{}
	for _, directive := range strings.Split(policy, ";") {
		fields := strings.Fields(directive)
		if len(fields) == 0 {
			continue
		}
		if _, repeated := got[fields[0]]; repeated {
			t.Errorf("directive %s appears twice in %q", fields[0], policy)
		}
		got[fields[0]] = fields[1:]
		if trustedTypesDirectives[fields[0]] {
			continue
		}
		for _, source := range fields[1:] {
			lower := strings.ToLower(source)
			if strings.Contains(lower, "http:") || strings.Contains(lower, "https:") || strings.Contains(lower, "//") || strings.Contains(lower, "*") {
				t.Errorf("%s allows %s: a page may then load from another origin", fields[0], source)
			}
			switch source {
			case "'self'", "'none'", "data:":
			default:
				t.Errorf("%s allows %s, which is neither 'self', 'none' nor data:", fields[0], source)
			}
		}
	}

	want := map[string][]string{
		"default-src":     {"'self'"},
		"script-src":      {"'self'"},
		"style-src":       {"'self'"},
		"img-src":         {"'self'", "data:"},
		"font-src":        {"'self'"},
		"connect-src":     {"'self'"},
		"manifest-src":    {"'self'"},
		"object-src":      {"'none'"},
		"base-uri":        {"'self'"},
		"form-action":     {"'self'"},
		"frame-ancestors": {"'none'"},
		"worker-src":      {"'none'"},
		// Policy names, not sources: exactly the two the client creates, with
		// no "default" policy and no 'allow-duplicates' (WEB-575).
		"require-trusted-types-for": {"'script'"},
		"trusted-types":             {"ovumcy-htmx", "ovumcy"},
	}
	if !maps.EqualFunc(got, want, func(a, b []string) bool { return strings.Join(a, " ") == strings.Join(b, " ") }) {
		t.Errorf("Content-Security-Policy = %q\nparsed %v\nwant   %v", policy, got, want)
	}
}
