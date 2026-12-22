package main

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var documentedRoute = regexp.MustCompile("`((?:GET|POST|PUT|PATCH|DELETE) /[^` ]*)`")

// documentedRoutes returns the routes a section of the authorization document
// names, up to the next heading.
func documentedRoutes(t *testing.T, document string, heading string) map[string]bool {
	t.Helper()
	_, section, found := strings.Cut(document, "\n"+heading+"\n")
	if !found {
		t.Fatalf("the authorization document has no section %q", heading)
	}
	section, _, _ = strings.Cut(section, "\n#")
	routes := map[string]bool{}
	for _, match := range documentedRoute.FindAllStringSubmatch(section, -1) {
		if routes[match[1]] {
			t.Errorf("%q names %s twice", heading, match[1])
		}
		routes[match[1]] = true
	}
	return routes
}

// ASVS V8.1.1: the authorization document defines who may call each function.
// Its two route lists are the route table of the production app, split by
// whether the route runs AuthRequired.
func TestASVS_V8_1_1_TheDocumentedRouteAccessIsTheRouteTable(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "security", "authorization.md"))
	if err != nil {
		t.Fatalf("read the authorization document: %v", err)
	}
	document := strings.ReplaceAll(string(raw), "\r\n", "\n")
	open := documentedRoutes(t, document, "### Open to Anyone")
	owner := documentedRoutes(t, document, "### Signed-in Owner")

	// Registered only with OIDC_RESPONSE_MODE=query, which this app does not set.
	const queryModeCallback = "GET /auth/oidc/callback"
	if !open[queryModeCallback] {
		t.Errorf("the document no longer names %s", queryModeCallback)
	}
	delete(open, queryModeCallback)

	app := newCSRFGuardTestApp(t)
	authRequired := middlewareFuncName(t, newRateLimitTestHandler(t).AuthRequired)
	mounts := prefixMounts(app)
	seen := map[string]bool{}
	sessionBound := 0
	for _, route := range app.GetRoutes(true) {
		if route.Method == http.MethodHead {
			continue
		}
		key := route.Method + " " + route.Path
		seen[key] = true
		if chainContains(route, mounts, authRequired) {
			sessionBound++
			if !owner[key] || open[key] {
				t.Errorf("%s needs a session; the document lists it under signed-in owner: %t, under open to anyone: %t", key, owner[key], open[key])
			}
			continue
		}
		if !open[key] || owner[key] {
			t.Errorf("%s needs no session; the document lists it under open to anyone: %t, under signed-in owner: %t", key, open[key], owner[key])
		}
	}
	if sessionBound == 0 || sessionBound == len(seen) {
		t.Fatalf("%d of %d routes read as session-bound: the split sees nothing", sessionBound, len(seen))
	}
	for _, documented := range []map[string]bool{open, owner} {
		for key := range documented {
			if !seen[key] {
				t.Errorf("the document names %s, which the app does not serve", key)
			}
		}
	}
}
