package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The pages believe a success only with this mark, so every answer they wait for
// carries it, and a page the server renders does not: a refused save that ended
// on the sign-in page must not read as stored.
func TestOnlyAPIAnswersCarryTheOwnAnswerMark(t *testing.T) {
	fixture := newPatchMergeFixture(t, "own-answer@example.com")
	for name, sent := range map[string]struct {
		method, path, contentType, body string
		marked                          bool
	}{
		"a day save":       {http.MethodPatch, fixture.path, "application/x-www-form-urlencoded", "mood=3", true},
		"a deleted day":    {http.MethodDelete, fixture.path, "", "", true},
		"a JSON export":    {http.MethodGet, "/api/v1/exports/json", "", "", true},
		"a CSV export":     {http.MethodGet, "/api/v1/exports/csv", "", "", true},
		"a restore":        {http.MethodPost, "/api/v1/imports/json", "application/json", `{"entries":[]}`, true},
		"the sign-in page": {http.MethodGet, "/login", "", "", false},
		"the privacy page": {http.MethodGet, "/privacy", "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(sent.method, sent.path, strings.NewReader(sent.body))
			request.Header.Set("Cookie", fixture.authCookie)
			if sent.contentType != "" {
				request.Header.Set("Content-Type", sent.contentType)
			}
			response := mustAppResponse(t, fixture.app, request)
			if got := response.Header.Get(ownAnswerHeader) == "1"; got != sent.marked {
				t.Fatalf("%s %s answered %d with the mark %v, want %v", sent.method, sent.path, response.StatusCode, got, sent.marked)
			}
		})
	}
}
