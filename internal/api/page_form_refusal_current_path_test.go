package api

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestIsPlainPagePathRefusesEmptyRelativeAndOverlongPaths(t *testing.T) {
	t.Parallel()

	for path, want := range map[string]bool{
		"":                             false,
		"calendar":                     false,
		"/" + strings.Repeat("a", 128): false,
		"/" + strings.Repeat("a", 127): true,
		"/settings/data-export_1":      true,
		"/a//b":                        false,
	} {
		if got := isPlainPagePath(path); got != want {
			t.Fatalf("isPlainPagePath(%.20q) = %v, want %v", path, got, want)
		}
	}
}

// TestLanguageSwitchRefusalBackLinkReflectsOnlyAPlainPagePath: the refusal is
// what a cross-site post reaches, so its back link keeps a plain page path and
// the allowlisted query only; any other `next`, a provider sign-in route and the
// two-factor setup page among them, sends the browser to "/".
func TestLanguageSwitchRefusalBackLinkReflectsOnlyAPlainPagePath(t *testing.T) {
	t.Parallel()

	ctx := newRefusalPageContext(t, "lang-refusal-back-link@example.com")
	for next, want := range map[string]string{
		"/calendar?month=2026-01&error=leak-probe": "/calendar?month=2026-01",
		"/Leak-Probe":                     "/",
		"/static/leak-probe.js":           "/",
		"/settings/%3Cleak-probe%3E":      "/",
		"https://example.com/leak-probe":  "/",
		"/auth/oidc/start":                "/",
		"/auth/oidc/start/?month=2026-01": "/",
		"/settings/2fa":                   "/",
		"/settings/2fa/":                  "/",
		"/auth/2fa":                       "/auth/2fa",
	} {
		request := languageSwitchRequest("ru", next, "")
		request.Header.Set("Accept", noJSBrowserAccept)
		response := mustAppResponse(t, ctx.app, request)
		body := mustReadBodyString(t, response.Body)
		_ = response.Body.Close()
		assertStatusCode(t, response, http.StatusForbidden)

		_, section, found := strings.Cut(body, "data-page-form-refusal")
		section, _, closed := strings.Cut(section, "</section>")
		if !found || !closed {
			t.Fatalf("next %q: refusal page lacks its content section: %s", next, body)
		}
		_, href, found := strings.Cut(section, `<a href="`)
		href, _, closed = strings.Cut(href, `"`)
		if !found || !closed {
			t.Fatalf("next %q: refusal page has no back link: %s", next, section)
		}
		if got := html.UnescapeString(href); got != want {
			t.Fatalf("next %q: back link = %q, want %q", next, got, want)
		}
	}
}

// TestLanguageSwitchRefusalReadsNextOnlyFromAPlainFormBody: a refusal can run
// ahead of the body-limit guard, so a multipart or encoded body is never parsed
// for its back link; the urlencoded form the switcher sends still is.
func TestLanguageSwitchRefusalReadsNextOnlyFromAPlainFormBody(t *testing.T) {
	t.Parallel()

	ctx := newRefusalPageContext(t, "lang-refusal-body-kind@example.com")
	multipart := "--b\r\nContent-Disposition: form-data; name=\"next\"\r\n\r\n/calendar\r\n--b--\r\n"
	for _, tc := range []struct {
		name, contentType, encoding, body, want string
	}{
		{"multipart", "multipart/form-data; boundary=b", "", multipart, "/"},
		{"encoded form", "application/x-www-form-urlencoded", "identity", "next=%2Fcalendar", "/"},
		{"plain form with charset", "application/x-www-form-urlencoded; charset=UTF-8", "", "next=%2Fcalendar", "/calendar"},
	} {
		request := httptest.NewRequest(http.MethodPost, LanguageSwitchPath, strings.NewReader(tc.body))
		request.Header.Set("Content-Type", tc.contentType)
		if tc.encoding != "" {
			request.Header.Set("Content-Encoding", tc.encoding)
		}
		request.Header.Set("Accept", noJSBrowserAccept)
		response := mustAppResponse(t, ctx.app, request)
		body := mustReadBodyString(t, response.Body)
		_ = response.Body.Close()

		_, section, _ := strings.Cut(body, "data-page-form-refusal")
		_, href, found := strings.Cut(section, `<a href="`)
		href, _, closed := strings.Cut(href, `"`)
		if !found || !closed {
			t.Fatalf("%s: refusal page (status %d) has no back link: %s", tc.name, response.StatusCode, body)
		}
		if got := html.UnescapeString(href); got != tc.want {
			t.Fatalf("%s: back link = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestLanguageSwitchRefusalPageFiltersItsOwnAddressQuery submits the language
// switch the way a page that is not ours would — no CSRF token, a `next` path
// carrying an address the app never asked for — and reads the refusal page's
// layout: the footer's privacy link renders the page's own address, and that
// address goes through the same query allowlist every other page's does. A
// `next` query outside it never reaches the layout; an allowlisted parameter of
// the right shape still does, so the check cannot pass on a layout that renders
// no address at all. The switcher, the other reader of that address, is absent
// here: the CSRF refusal left it no token to post (WEB-293).
func TestLanguageSwitchRefusalPageFiltersItsOwnAddressQuery(t *testing.T) {
	t.Parallel()

	ctx := newRefusalPageContext(t, "lang-refusal-current-path@example.com")
	request := languageSwitchRequest("ru", "/?email=leak-probe%40example.com&error=leak-probe&month=2026-01", "")
	request.Header.Set("Accept", noJSBrowserAccept)
	response := mustAppResponse(t, ctx.app, request)
	defer func() { _ = response.Body.Close() }()

	assertStatusCode(t, response, http.StatusForbidden)
	body := mustReadBodyString(t, response.Body)
	// The refusal's own back link is pinned by
	// TestLanguageSwitchRefusalBackLinkReflectsOnlyAPlainPagePath; the layout
	// around it is what is read here.
	before, rest, found := strings.Cut(body, "data-page-form-refusal")
	_, after, closed := strings.Cut(rest, "</section>")
	if !found || !closed {
		t.Fatalf("refusal page lacks its content section: %s", body)
	}
	layout := before + after
	if strings.Contains(layout, "leak-probe") {
		t.Fatalf("the refusal page's layout renders a query outside the current-path allowlist: %s", layout)
	}

	const want = "/?month=2026-01"
	if strings.Contains(layout, `action="/lang"`) {
		t.Fatalf("the CSRF refusal page offers a language switch with no token to post: %s", layout)
	}
	_, privacy, found := strings.Cut(layout, `href="/privacy?back=`)
	privacy, _, closed = strings.Cut(privacy, `"`)
	if !found || !closed {
		t.Fatalf("the refusal page renders no privacy link: %s", layout)
	}
	if back, err := url.QueryUnescape(html.UnescapeString(privacy)); err != nil || back != want {
		t.Fatalf("the privacy link carries back=%q (%v), want the filtered address %q", back, err, want)
	}
}
