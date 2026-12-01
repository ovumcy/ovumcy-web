package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSecureFlashCookieEnabledWhenConfigured(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestAppWithCookieSecure(t, true)
	user := createOnboardingTestUser(t, database, "secure-cookies@example.com", "StrongPass1", true)

	response := mustAppResponse(t, app, secureCookieFormRequest(http.MethodPost, "/api/v1/sessions", url.Values{
		"email":    {user.Email},
		"password": {"WrongPass1"},
	}))
	assertStatusCode(t, response, http.StatusSeeOther)

	flashCookie := responseCookie(response.Cookies(), secureWireName(t, flashCookieName))
	if flashCookie == nil {
		t.Fatal("expected flash cookie on invalid login")
	}
	if !flashCookie.Secure {
		t.Fatal("expected flash cookie Secure=true when COOKIE_SECURE is enabled")
	}
}

func TestSecureLanguageCookieEnabledWhenConfigured(t *testing.T) {
	t.Parallel()

	app, _ := newOnboardingTestAppWithCookieSecure(t, true)
	form := url.Values{
		"lang": {"en"},
		"next": {"/login"},
	}
	request := httptest.NewRequest(http.MethodPost, "/lang", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusSeeOther)

	languageCookie := responseCookie(response.Cookies(), hostPrefixedPreferenceCookie(languageCookieName))
	if languageCookie == nil {
		t.Fatal("expected language cookie on language switch")
	}
	if !languageCookie.Secure {
		t.Fatal("expected language cookie Secure=true when COOKIE_SECURE is enabled")
	}
}

func TestSecureAuthCookieEnabledWhenConfigured(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestAppWithCookieSecure(t, true)
	user := createOnboardingTestUser(t, database, "secure-auth-cookie@example.com", "StrongPass1", true)

	response := mustAppResponse(t, app, secureCookieFormRequest(http.MethodPost, "/api/v1/sessions", url.Values{
		"email":    {user.Email},
		"password": {"StrongPass1"},
	}))
	assertStatusCode(t, response, http.StatusSeeOther)

	authCookie := responseCookie(response.Cookies(), secureWireName(t, authCookieName))
	if authCookie == nil {
		t.Fatal("expected auth cookie on valid login")
	}
	if !authCookie.HttpOnly {
		t.Fatal("expected auth cookie HttpOnly=true")
	}
	if !authCookie.Secure {
		t.Fatal("expected auth cookie Secure=true when COOKIE_SECURE is enabled")
	}
	if authCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected auth cookie SameSite=Lax, got %v", authCookie.SameSite)
	}
}

func TestSecureRecoveryCookieEnabledWhenConfigured(t *testing.T) {
	t.Parallel()

	app, _ := newOnboardingTestAppWithCookieSecure(t, true)
	registerResponse := mustAppResponse(t, app, secureCookieFormRequest(http.MethodPost, "/api/v1/users", url.Values{
		"email":            {"recovery-cookie-secure@example.com"},
		"password":         {"StrongPass1"},
		"confirm_password": {"StrongPass1"},
		"consent":          {"true"},
	}))
	assertStatusCode(t, registerResponse, http.StatusSeeOther)

	pickupCookie := responseCookie(registerResponse.Cookies(), secureWireName(t, registerPickupCookieName))
	if pickupCookie == nil {
		t.Fatal("expected pickup cookie after successful register")
	}
	if !pickupCookie.HttpOnly {
		t.Fatal("expected pickup cookie HttpOnly=true")
	}
	if !pickupCookie.Secure {
		t.Fatal("expected pickup cookie Secure=true when COOKIE_SECURE is enabled")
	}
	if pickupCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected pickup cookie SameSite=Lax, got %v", pickupCookie.SameSite)
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Cookie", secureWireName(t, registerPickupCookieName)+"="+pickupCookie.Value)
	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)

	recoveryCookie := responseCookie(pickupResponse.Cookies(), secureWireName(t, recoveryCodeCookieName))
	if recoveryCookie == nil {
		t.Fatal("expected recovery cookie after pickup")
	}
	if !recoveryCookie.HttpOnly {
		t.Fatal("expected recovery cookie HttpOnly=true")
	}
	if !recoveryCookie.Secure {
		t.Fatal("expected recovery cookie Secure=true when COOKIE_SECURE is enabled")
	}
	if recoveryCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected recovery cookie SameSite=Lax, got %v", recoveryCookie.SameSite)
	}
}

func secureCookieFormRequest(method string, target string, form url.Values) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request
}
