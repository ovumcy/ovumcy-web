package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEveryExportRouteRefusesAPageOfAnotherAccount(t *testing.T) {
	exportsRefuseAPageOfAnotherAccount(t, false)
}

func TestEveryExportRouteRefusesAPageOfAnotherAccountPostgres(t *testing.T) {
	exportsRefuseAPageOfAnotherAccount(t, true)
}

// exportsRefuseAPageOfAnotherAccount drives every export route the router
// registers: a page of the first account, used after the second signed in,
// gets no file and no figure of the second's. A request that names no account
// is a script's and is answered as before.
func exportsRefuseAPageOfAnotherAccount(t *testing.T, postgres bool) {
	t.Helper()
	fixture := newDayFormAccountFixtureWithOptions(t, "export-binding", onboardingTestAppOptions{postgres: postgres})

	routes := 0
	for _, route := range fixture.app.GetRoutes(true) {
		if route.Method != http.MethodGet || !strings.HasPrefix(route.Path, "/api/v1/exports/") {
			continue
		}
		routes++

		for _, tc := range []struct {
			name     string
			bindings []string
			status   int
		}{
			{"the other account's page", []string{fixture.firstBinding}, http.StatusConflict},
			{"one good copy beside a stale one", []string{fixture.secondBinding, fixture.firstBinding}, http.StatusConflict},
			{"an empty binding", []string{""}, http.StatusConflict},
			{"its own page", []string{fixture.secondBinding}, http.StatusOK},
			{"a script", nil, http.StatusOK},
		} {
			request := httptest.NewRequest(http.MethodGet, route.Path, nil)
			request.Header.Set("Cookie", fixture.secondCookie)
			for _, binding := range tc.bindings {
				request.Header.Add(dayFormAccountWireHeader, binding)
			}
			response := mustAppResponse(t, fixture.app, request)
			body := mustReadBodyString(t, response.Body)
			label := route.Path + ", " + tc.name
			if response.StatusCode != tc.status {
				t.Errorf("%s: status %d, want %d (%s)", label, response.StatusCode, tc.status, body)
				continue
			}
			if tc.status != http.StatusConflict {
				continue
			}
			if !strings.Contains(body, "export account changed") {
				t.Errorf("%s: the refusal must carry its own reason, got %q", label, body)
			}
			if disposition := response.Header.Get("Content-Disposition"); disposition != "" {
				t.Errorf("%s: a refused export must send no file, got %q", label, disposition)
			}
		}
	}
	if routes < 4 {
		t.Fatalf("walked %d export routes, the summary and three downloads were expected", routes)
	}
}
