package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

var oidcLinkShownInput = regexp.MustCompile(`name="shown_identity" value="([^"]+)"`)

// Two link flows in one browser: the second replaces the pending link while the
// first one's confirmation page is still open.
func TestOIDCIdentityLinkConfirmLinksOnlyTheLinkThePageShowed(t *testing.T) {
	t.Parallel()
	fixture := newOIDCStepupFixture(t, "settings-oidc-link-shown@example.com")
	linkMovesSessionVersion(t, fixture)

	flow := func(subject string) (string, string) {
		fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: subject}
		pending := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
		request := httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
		request.Header.Set("Accept", noJSBrowserAccept)
		request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, pending))
		page := mustAppResponse(t, fixture.app, request)
		match := oidcLinkShownInput.FindStringSubmatch(mustReadBodyString(t, page.Body))
		if match == nil {
			t.Fatal("the confirmation page does not say which link it showed")
		}
		return pending, match[1]
	}
	confirm := func(pending string, shown ...string) *http.Response {
		csrfCookie, csrfToken := loadSettingsCSRFContextNamed(t, fixture.app, fixture.authCookie, CSRFCookieWireName(fixture.cookieSecure))
		form := url.Values{"csrf_token": {csrfToken}, "shown_identity": shown}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/oidc/link/confirm", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Accept", noJSBrowserAccept)
		request.Header.Set("Cookie", joinCookieHeader(settingsCookieHeader(fixture.authCookie, csrfCookie), pending))
		return mustAppResponse(t, fixture.app, request)
	}
	requireRefused := func(what string, refused *http.Response) {
		if fixture.oidcStub.lastConfirmLinkUserID != 0 {
			t.Fatalf("%s linked %q", what, fixture.oidcStub.lastConfirmLinkClaims.Subject)
		}
		flash := responseCookie(refused.Cookies(), secureWireName(t, flashCookieName))
		if refused.StatusCode != http.StatusSeeOther || refused.Header.Get("Location") != "/settings" || flash == nil ||
			decodeFlashCookieForTest(t, flash.Value).SettingsError != "oidc link identity changed" {
			t.Fatalf("%s: refusal = %d %q", what, refused.StatusCode, refused.Header.Get("Location"))
		}
		if dropped := responseCookie(refused.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); dropped == nil || dropped.Value != "" {
			t.Fatalf("%s: the browser was not told to drop the pending link: %v", what, dropped)
		}
	}

	_, firstShown := flow("first-subject")
	pending, secondShown := flow("second-subject")
	requireRefused("the first page", confirm(pending, firstShown))
	requireRefused("a right copy beside a wrong one", confirm(pending, secondShown, firstShown))

	// Another account parks the very same identity in the same browser.
	_, ownShown := flow("shared-subject")
	other := createOnboardingTestUser(t, fixture.database, "settings-oidc-link-other@example.com", "StrongPass1", true)
	fixture.user = other
	fixture.authCookie = loginAndExtractAuthCookieNamed(t, fixture.app, other.Email, "StrongPass1", secureWireName(t, authCookieName))
	otherPending, _ := flow("shared-subject")
	requireRefused("the first account's page", confirm(otherPending, ownShown))

	fresh, shown := flow("fresh-subject")
	confirm(fresh, shown)
	if got := fixture.oidcStub.lastConfirmLinkClaims.Subject; got != "fresh-subject" {
		t.Fatalf("the page showing the pending link linked %q", got)
	}
}

// A confirm that names no shown link is answered as before.
func TestOIDCIdentityLinkConfirmWithoutShownIdentityStillLinks(t *testing.T) {
	t.Parallel()
	fixture := newOIDCStepupFixture(t, "settings-oidc-link-unnamed@example.com")
	fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: "https://id.example.com", Subject: "unnamed-subject"}
	linkMovesSessionVersion(t, fixture)
	confirmOIDCIdentityLinkThroughStepup(t, fixture)
	if got := fixture.oidcStub.lastConfirmLinkClaims.Subject; got != "unnamed-subject" {
		t.Fatalf("linked %q", got)
	}
}

// Every copy sent must match, in either body encoding. A pending link sealed by
// an earlier release has no id, so a confirm naming one
// is not from the page that showed it.
func TestOIDCLinkPageShowsComparesEveryIDSent(t *testing.T) {
	multipartField := func(value string) string {
		return "--b\r\nContent-Disposition: form-data; name=\"shown_identity\"\r\n\r\n" + value + "\r\n--b--\r\n"
	}
	for _, tc := range []struct {
		name, id, body string
		want           bool
	}{
		{"multipart, its own field", "abc", multipartField("abc"), true},
		{"multipart, another link's field", "abc", multipartField("def"), false},
		{"no id, no field", "", "", true},
		{"no id, a field", "", "shown_identity=anything", false},
		{"no id, an empty field", "", "shown_identity=", false},
		{"an id, its own field", "abc", "shown_identity=abc", true},
		{"an id, an empty field", "abc", "shown_identity=", false},
	} {
		app := fiber.New()
		var got bool
		app.Post("/", func(c fiber.Ctx) error {
			got = oidcLinkPageShows(c, oidcLinkPendingCookiePayload{ID: tc.id})
			return nil
		})
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if strings.HasPrefix(tc.body, "--b") {
			request.Header.Set("Content-Type", "multipart/form-data; boundary=b")
		}
		mustAppResponse(t, app, request)
		if got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
