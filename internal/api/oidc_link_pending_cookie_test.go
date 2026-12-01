package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestOIDCLinkPendingCookieSetterRefusesAPayloadThatNamesNoOneOrNothing: a
// pending link with no owner or no identity key is never sealed, and the
// setter retracts any earlier value instead.
func TestOIDCLinkPendingCookieSetterRefusesAPayloadThatNamesNoOneOrNothing(t *testing.T) {
	t.Parallel()

	handler := newSealedExpirySweepHandler()
	for name, tc := range map[string]struct {
		userID uint
		claims security.OIDCClaims
	}{
		"zero owner":     {userID: 0, claims: security.OIDCClaims{Issuer: "https://id.example.com", Subject: "sub"}},
		"blank issuer":   {userID: sealedExpirySweepUserID, claims: security.OIDCClaims{Subject: "sub"}},
		"blank subject":  {userID: sealedExpirySweepUserID, claims: security.OIDCClaims{Issuer: "https://id.example.com"}},
		"spaces subject": {userID: sealedExpirySweepUserID, claims: security.OIDCClaims{Issuer: "https://id.example.com", Subject: "  "}},
	} {
		var setErr error
		response := runSealedCookieProbeRequest(t, nil, func(c fiber.Ctx) error {
			setErr = handler.setOIDCLinkPendingCookie(c, tc.userID, 1, tc.claims)
			return nil
		})
		_ = response.Body.Close()
		if setErr == nil {
			t.Fatalf("%s: expected the setter to refuse", name)
		}
		if cookie := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); cookie == nil || strings.TrimSpace(cookie.Value) != "" {
			t.Fatalf("%s: expected the refusal to retract the cookie, got %v", name, cookie)
		}
	}
}

// TestOIDCLinkPendingCookieReaderRefusesAPayloadMissingItsVersionOrIdentity:
// a sealed value without a session version or an identity key is refused and
// retracted, never read as version 1 or as an empty identity to link.
func TestOIDCLinkPendingCookieReaderRefusesAPayloadMissingItsVersionOrIdentity(t *testing.T) {
	t.Parallel()

	handler := newSealedExpirySweepHandler()
	base := oidcLinkPendingCookiePayload{
		UserID:         sealedExpirySweepUserID,
		SessionVersion: 1,
		Epoch:          testAuthSessionEpoch,
		Issuer:         "https://id.example.com",
		Subject:        "sub",
		ExpiresAt:      time.Now().Add(time.Minute),
	}
	for name, mutate := range map[string]func(*oidcLinkPendingCookiePayload){
		"no session version": func(p *oidcLinkPendingCookiePayload) { p.SessionVersion = 0 },
		"no issuer":          func(p *oidcLinkPendingCookiePayload) { p.Issuer = "" },
		"no subject":         func(p *oidcLinkPendingCookiePayload) { p.Subject = " " },
		"missing epoch":      func(p *oidcLinkPendingCookiePayload) { p.Epoch = "" },
		"other epoch":        func(p *oidcLinkPendingCookiePayload) { p.Epoch = otherTestAuthSessionEpoch },
	} {
		payload := base
		mutate(&payload)
		plaintext, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("%s: marshal: %v", name, err)
		}
		sealed := resealSealedPayloadForSweep(t, handler, oidcLinkPendingCookieName, plaintext)

		var readErr error
		response := runSealedCookieProbeRequest(t, map[string]string{secureWireName(t, oidcLinkPendingCookieName): sealed}, func(c fiber.Ctx) error {
			_, readErr = handler.parseOIDCLinkPendingCookie(c, sealedExpirySweepUserID)
			return nil
		})
		_ = response.Body.Close()
		if readErr == nil {
			t.Fatalf("%s: expected the reader to refuse", name)
		}
		if cookie := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); cookie == nil || strings.TrimSpace(cookie.Value) != "" {
			t.Fatalf("%s: expected the refusal to retract the cookie, got %v", name, cookie)
		}
	}
}

func postOIDCIdentityLinkConfirmJSON(t *testing.T, fixture *oidcStepupFixture, pendingCookie string) *http.Response {
	t.Helper()
	csrfCookie, csrfToken := fixture.settingsCSRF(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/users/current/oidc/link/confirm", strings.NewReader(url.Values{"csrf_token": {csrfToken}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", joinCookieHeader(settingsCookieHeader(fixture.authCookie, csrfCookie), pendingCookie))
	return mustAppResponse(t, fixture.app, request)
}

// TestOIDCIdentityLinkConfirmRefusesWhileOIDCIsOff: with OIDC switched off
// after the callback parked an identity, the confirm links nothing and drops
// the pending link.
func TestOIDCIdentityLinkConfirmRefusesWhileOIDCIsOff(t *testing.T) {
	t.Parallel()

	fixture := newOIDCStepupFixture(t, "settings-oidc-link-confirm-off@example.com")
	pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
	fixture.oidcStub.enabled = false

	response := postOIDCIdentityLinkConfirmJSON(t, fixture, pendingCookie)
	defer func() { _ = response.Body.Close() }()

	if fixture.oidcStub.lastConfirmLinkUserID != 0 {
		t.Fatal("a confirm while OIDC is off must link nothing")
	}
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", response.StatusCode)
	}

	// The confirmation page itself has nothing to offer while OIDC is off.
	request := httptest.NewRequest(http.MethodGet, oidcLinkConfirmPagePath, nil)
	request.Header.Set("Cookie", joinCookieHeader(fixture.authCookie, pendingCookie))
	page := mustAppResponse(t, fixture.app, request)
	_ = page.Body.Close()
	if page.StatusCode != http.StatusSeeOther || page.Header.Get("Location") != "/settings" {
		t.Fatalf("expected the page to send the owner to /settings while OIDC is off, got %d to %q", page.StatusCode, page.Header.Get("Location"))
	}
	if cookie := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); cookie == nil || strings.TrimSpace(cookie.Value) != "" {
		t.Fatalf("expected the pending link to be dropped, got %v", cookie)
	}
}

// TestOIDCIdentityLinkConfirmMapsALinkRefusal: an identity claimed by another
// account between the callback and the confirm is refused with the claimed
// spec and spends the pending link; a storage fault keeps it for a retry. A
// holder sign-in stops short of (services.SignInStop) gets the account-
// unavailable reply in both cases, never a 500 (WEB-480).
func TestOIDCIdentityLinkConfirmMapsALinkRefusal(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		err         error
		want        APIErrorSpec
		keepPending bool
	}{
		"claimed elsewhere":                    {err: services.ErrOIDCLinkFailed, want: settingsOIDCIdentityLinkClaimedErrorSpec()},
		"holder sign-in refuses":               {err: services.ErrOIDCAccountUnavailable, want: authOIDCAccountUnavailableErrorSpec()},
		"holder forced reset cannot be issued": {err: services.ErrPasswordResetTokenInvalidPasswordState, want: authOIDCAccountUnavailableErrorSpec()},
		"storage fault":                        {err: services.ErrOIDCIdentityResolveFailed, want: authOIDCUnavailableErrorSpec(), keepPending: true},
	} {
		fixture := newOIDCStepupFixture(t, "settings-oidc-link-confirm-refusal@example.com")
		pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
		fixture.oidcStub.confirmLinkErr = tc.err

		response := postOIDCIdentityLinkConfirmJSON(t, fixture, pendingCookie)
		key := readAPIError(t, response.Body)
		_ = response.Body.Close()

		if response.StatusCode != tc.want.Status || key != tc.want.Key {
			t.Fatalf("%s: expected %d %q, got %d %q", name, tc.want.Status, tc.want.Key, response.StatusCode, key)
		}
		cookie := responseCookie(response.Cookies(), secureWireName(t, oidcLinkPendingCookieName))
		if kept := cookie == nil; kept != tc.keepPending {
			t.Fatalf("%s: pending link kept=%t, want %t (cookie %v)", name, kept, tc.keepPending, cookie)
		}
	}
}

// TestPendingCookieSettersRefuseToSealWhenTheServiceHoldsNoSessionEpoch: with
// no epoch configured (or no auth service at all) neither pending cookie is
// sealed, a link cookie already riding is retracted, and no payload is minted
// that every reader would then refuse or, worse, compare against an empty epoch.
func TestPendingCookieSettersRefuseToSealWhenTheServiceHoldsNoSessionEpoch(t *testing.T) {
	t.Parallel()

	for name, authService := range map[string]*services.AuthService{
		"service without an epoch": {},
		"no service":               nil,
	} {
		handler := newSealedExpirySweepHandler()
		handler.authService = authService

		var linkErr error
		linkResponse := runSealedCookieProbeRequest(t, nil, func(c fiber.Ctx) error {
			linkErr = handler.setOIDCLinkPendingCookie(c, sealedExpirySweepUserID, 1, security.OIDCClaims{Issuer: "https://id.example.com", Subject: "sub"})
			return nil
		})
		_ = linkResponse.Body.Close()
		if linkErr == nil || !strings.Contains(linkErr.Error(), services.ErrAuthSessionEpochUnavailable.Error()) {
			t.Fatalf("%s: the link setter must refuse with the epoch-unavailable error, got %v", name, linkErr)
		}
		if cookie := responseCookie(linkResponse.Cookies(), secureWireName(t, oidcLinkPendingCookieName)); cookie == nil || strings.TrimSpace(cookie.Value) != "" {
			t.Fatalf("%s: the link setter must retract the cookie, got %v", name, cookie)
		}

		var totpErr error
		totpResponse := runSealedCookieProbeRequest(t, nil, func(c fiber.Ctx) error {
			totpErr = handler.setTOTPPendingCookie(c, sealedExpirySweepUserID, 1, false, "")
			return nil
		})
		_ = totpResponse.Body.Close()
		if totpErr == nil || !strings.Contains(totpErr.Error(), services.ErrAuthSessionEpochUnavailable.Error()) {
			t.Fatalf("%s: the totp setter must refuse with the epoch-unavailable error, got %v", name, totpErr)
		}
		if cookie := responseCookie(totpResponse.Cookies(), secureWireName(t, totpPendingCookieName)); cookie != nil && strings.TrimSpace(cookie.Value) != "" {
			t.Fatalf("%s: the totp setter must not seal a cookie, got %v", name, cookie)
		}
		if handler.sessionEpochCurrent(testAuthSessionEpoch) {
			t.Fatalf("%s: a handler without an epoch must call no claim current", name)
		}
	}
}
