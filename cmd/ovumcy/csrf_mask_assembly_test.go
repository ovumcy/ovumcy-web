package main

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// TestProductionAssemblyRendersAMaskedCSRFTokenPerRender pins the BREACH mask
// through the composition root rather than the api package's test app, which
// sets its own KeyGenerator. The mask passes any token that is not a 32-byte
// raw value through unchanged, so a generator or storage change in the
// production wiring would silently put the raw cookie token back on every
// page; this test is where that turns red.
func TestProductionAssemblyRendersAMaskedCSRFTokenPerRender(t *testing.T) {
	app := newCSRFGuardTestApp(t)

	load := func(cookie *http.Cookie) (*http.Cookie, string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/login", nil)
		request.Header.Set("Accept", "text/html")
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET /login: %v", err)
		}
		body := string(mustReadAll(t, response))
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET /login answered %d, want 200", response.StatusCode)
		}
		tokens := languageSwitchForms(t, body)
		if len(tokens) == 0 || tokens[0] == "" {
			t.Fatalf("GET /login rendered no /lang form with a csrf_token; the probe has nothing to read")
		}
		for _, issued := range response.Cookies() {
			if issued.Name == "ovumcy_csrf" {
				cookie = issued
			}
		}
		return cookie, tokens[0]
	}

	cookie, first := load(nil)
	if cookie == nil || cookie.Value == "" {
		t.Fatal("GET /login set no ovumcy_csrf cookie")
	}
	_, second := load(cookie)

	encoding := base64.RawURLEncoding.Strict()
	raw, err := encoding.DecodeString(cookie.Value)
	if err != nil || len(raw) != 32 {
		t.Fatalf("the production cookie token is not a 32-byte base64url value (err %v, %d bytes); the mask renders such a token raw", err, len(raw))
	}
	if first == second {
		t.Fatalf("two renders on one cookie carried the same token %q; the mask did not run", first)
	}
	for _, rendered := range []string{first, second} {
		if strings.Contains(rendered, cookie.Value) {
			t.Fatalf("rendered token %q carries the raw cookie token", rendered)
		}
		if decoded, err := encoding.DecodeString(rendered); err != nil || len(decoded) != 64 {
			t.Fatalf("rendered token %q is not pad ‖ (token XOR pad) (err %v)", rendered, err)
		}
	}

	for name, token := range map[string]string{"first": first, "second": second} {
		form := url.Values{"csrf_token": {token}, "lang": {"ru"}, "next": {"/login"}}
		request := httptest.NewRequest(http.MethodPost, "/lang", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(cookie)
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("POST /lang: %v", err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusSeeOther {
			t.Fatalf("the %s render's token was refused: POST /lang answered %d, want 303", name, response.StatusCode)
		}
	}
}
