package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// Another month opens as another page, so the title and the heading, the two
// things a screen reader says first, name the month in every language.
func TestCalendarTitleAndHeadingNameTheMonth(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-month-title@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	for lang, want := range map[string]struct{ page, month string }{
		"en": {"Calendar", "March 2026"},
		"ru": {"Календарь", "Март 2026"},
		"es": {"Calendario", "Marzo 2026"},
		"fr": {"Calendrier", "Mars 2026"},
		"de": {"Kalender", "März 2026"},
		"it": {"Calendario", "Marzo 2026"},
		"da": {"Kalender", "Marts 2026"},
		"ms": {"Kalendar", "Mac 2026"},
	} {
		request := httptest.NewRequest(http.MethodGet, "/calendar?month=2026-03", nil)
		request.Header.Set("Accept-Language", lang)
		request.Header.Set("Cookie", authCookie)
		response := mustAppResponse(t, app, request)
		assertStatusCode(t, response, http.StatusOK)
		document := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))

		textOf := func(tag string) string {
			node := htmlFindElement(document, func(node *html.Node) bool {
				return node.Type == html.ElementNode && node.Data == tag
			})
			if node == nil {
				t.Fatalf("%s: expected a <%s>", lang, tag)
			}
			return strings.Join(strings.Fields(htmlNodeText(node)), " ")
		}
		if got := textOf("title"); got != "Ovumcy | "+want.page+" | "+want.month {
			t.Errorf("%s: title = %q", lang, got)
		}
		if got := textOf("h1"); got != want.page+" "+want.month {
			t.Errorf("%s: heading = %q", lang, got)
		}
	}
}
