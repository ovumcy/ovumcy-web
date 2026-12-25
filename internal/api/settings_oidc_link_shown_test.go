package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/security"
)

var oidcLinkShownInput = regexp.MustCompile(`name="shown_identity" value="([^"]+)"`)

// Two link flows in one browser: the second replaces the pending identity while
// the first one's confirmation page is still open.
func TestOIDCIdentityLinkConfirmLinksOnlyTheIdentityThePageShowed(t *testing.T) {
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
			t.Fatal("the confirmation page does not say which identity it showed")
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

	_, firstShown := flow("first-subject")
	pending, secondShown := flow("second-subject")
	for _, shown := range [][]string{{firstShown}, {secondShown, firstShown}} {
		refused := confirm(pending, shown...)
		if fixture.oidcStub.lastConfirmLinkUserID != 0 {
			t.Fatalf("a page showing the first identity linked %q", fixture.oidcStub.lastConfirmLinkClaims.Subject)
		}
		flash := responseCookie(refused.Cookies(), secureWireName(t, flashCookieName))
		if refused.StatusCode != http.StatusSeeOther || refused.Header.Get("Location") != "/settings" || flash == nil ||
			decodeFlashCookieForTest(t, flash.Value).SettingsError != "oidc link identity changed" {
			t.Fatalf("refusal = %d %q", refused.StatusCode, refused.Header.Get("Location"))
		}
		if spent := responseCookie(refused.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); spent == nil || spent.Value != "" {
			t.Fatalf("the pending link is still usable: %v", spent)
		}
	}

	confirm(pending, secondShown)
	if got := fixture.oidcStub.lastConfirmLinkClaims.Subject; got != "second-subject" {
		t.Fatalf("the page showing the pending identity linked %q", got)
	}
}

// A confirm that names no shown identity is answered as before.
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
