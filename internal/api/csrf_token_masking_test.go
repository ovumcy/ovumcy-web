package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// csrfMaskingFixture loads /login twice on one CSRF cookie and returns the
// cookie with the two tokens the pages rendered.
func csrfMaskingFixture(t *testing.T) (*http.Cookie, string, string, func(form url.Values, header string, cookie *http.Cookie) int) {
	t.Helper()
	app, _ := newOnboardingTestAppWithCSRF(t)

	load := func(cookie *http.Cookie) (*http.Cookie, string) {
		request := httptest.NewRequest(http.MethodGet, "/login", nil)
		if cookie != nil {
			request.Header.Set("Cookie", cookiePair(cookie))
		}
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("load /login: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("expected /login status 200, got %d", response.StatusCode)
		}
		return responseCookie(response.Cookies(), "ovumcy_csrf"), extractCSRFTokenFromAuthPage(t, mustReadBodyString(t, response.Body))
	}

	cookie, first := load(nil)
	if cookie == nil || strings.TrimSpace(cookie.Value) == "" {
		t.Fatal("expected the first /login to set the csrf cookie")
	}
	_, second := load(cookie)

	post := func(form url.Values, header string, cookie *http.Cookie) int {
		form.Set("lang", "ru")
		form.Set("next", "/login")
		request := httptest.NewRequest(http.MethodPost, "/lang", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if header != "" {
			request.Header.Set("X-CSRF-Token", header)
		}
		if cookie != nil {
			request.Header.Set("Cookie", cookiePair(cookie))
		}
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("POST /lang: %v", err)
		}
		_ = response.Body.Close()
		return response.StatusCode
	}
	return cookie, first, second, post
}

func TestCSRFTokenIsMaskedFreshlyOnEveryRenderAndEachRenderValidates(t *testing.T) {
	cookie, first, second, post := csrfMaskingFixture(t)

	if first == second {
		t.Fatalf("two renders on one csrf cookie carried the same token %q; the rendered token must be re-masked per render", first)
	}
	for _, rendered := range []string{first, second} {
		if strings.Contains(rendered, cookie.Value) {
			t.Fatalf("rendered token %q carries the raw cookie token %q", rendered, cookie.Value)
		}
		if unmaskCSRFToken(rendered) != cookie.Value {
			t.Fatalf("rendered token %q does not unmask to the cookie token", rendered)
		}
	}

	for name, token := range map[string]string{"first render": first, "second render": second} {
		if status := post(url.Values{"csrf_token": {token}}, "", cookie); status != http.StatusSeeOther {
			t.Fatalf("%s via the form field: expected 303, got %d", name, status)
		}
		if status := post(url.Values{}, token, cookie); status != http.StatusSeeOther {
			t.Fatalf("%s via the X-CSRF-Token header: expected 303, got %d", name, status)
		}
	}
}

func TestCSRFStillAcceptsTheRawCookieToken(t *testing.T) {
	cookie, _, _, post := csrfMaskingFixture(t)

	if status := post(url.Values{"csrf_token": {cookie.Value}}, "", cookie); status != http.StatusSeeOther {
		t.Fatalf("raw token via the form field: expected 303, got %d", status)
	}
	if status := post(url.Values{}, cookie.Value, cookie); status != http.StatusSeeOther {
		t.Fatalf("raw token via the header: expected 303, got %d", status)
	}
}

func TestCSRFRefusesATamperedOrMalformedMaskedToken(t *testing.T) {
	cookie, first, _, post := csrfMaskingFixture(t)

	decoded, err := csrfTokenEncoding.DecodeString(first)
	if err != nil || len(decoded) != 2*csrfTokenBytes {
		t.Fatalf("rendered token %q is not a %d-byte masked value: %v", first, 2*csrfTokenBytes, err)
	}
	flip := func(index int) string {
		tampered := append([]byte(nil), decoded...)
		tampered[index] ^= 0x01
		return csrfTokenEncoding.EncodeToString(tampered)
	}

	refused := map[string]string{
		"pad bit flipped":         flip(0),
		"masked bit flipped":      flip(2*csrfTokenBytes - 1),
		"one character longer":    first + "A",
		"one character shorter":   first[:len(first)-1],
		"masked length, not b64":  strings.Repeat("!", len(first)),
		"raw length, not b64":     strings.Repeat("!", len(cookie.Value)),
		"raw token, bit flipped":  flipRawToken(t, cookie.Value),
		"unrelated well-formed":   maskCSRFToken(NewCSRFToken()),
		"padded base64 of masked": first + "==",
	}
	for name, token := range refused {
		if status := post(url.Values{"csrf_token": {token}}, "", cookie); status != http.StatusForbidden {
			t.Errorf("%s via the form field: expected 403, got %d", name, status)
		}
		if status := post(url.Values{}, token, cookie); status != http.StatusForbidden {
			t.Errorf("%s via the header: expected 403, got %d", name, status)
		}
	}

	// No cookie at all: neither an empty token nor a validly masked one passes.
	if status := post(url.Values{"csrf_token": {""}}, "", nil); status != http.StatusForbidden {
		t.Errorf("empty token without a cookie: expected 403, got %d", status)
	}
	if status := post(url.Values{"csrf_token": {first}}, "", nil); status != http.StatusForbidden {
		t.Errorf("masked token without a cookie: expected 403, got %d", status)
	}
	empty := &http.Cookie{Name: cookie.Name, Value: ""}
	if status := post(url.Values{"csrf_token": {""}}, "", empty); status != http.StatusForbidden {
		t.Errorf("empty token with an empty cookie: expected 403, got %d", status)
	}

	// Positive anchor on the same app and cookie.
	if status := post(url.Values{"csrf_token": {first}}, "", cookie); status != http.StatusSeeOther {
		t.Fatalf("anchor: the untampered render must still validate, got %d", status)
	}
}

func flipRawToken(t *testing.T, raw string) string {
	t.Helper()
	decoded, err := csrfTokenEncoding.DecodeString(raw)
	if err != nil || len(decoded) != csrfTokenBytes {
		t.Fatalf("cookie token %q is not a %d-byte raw value: %v", raw, csrfTokenBytes, err)
	}
	decoded[0] ^= 0x01
	return csrfTokenEncoding.EncodeToString(decoded)
}

func TestUnmaskCSRFTokenPassesAnythingButAMaskedValueThroughUnchanged(t *testing.T) {
	raw := NewCSRFToken()
	if got := unmaskCSRFToken(maskCSRFToken(raw)); got != raw {
		t.Fatalf("round trip: got %q, want %q", got, raw)
	}
	for _, input := range []string{
		"",
		raw,
		"x",
		strings.Repeat("A", csrfTokenEncoding.EncodedLen(2*csrfTokenBytes)-1),
		strings.Repeat("=", csrfTokenEncoding.EncodedLen(2*csrfTokenBytes)),
		strings.Repeat("\x00", csrfTokenEncoding.EncodedLen(2*csrfTokenBytes)),
	} {
		if got := unmaskCSRFToken(input); got != input {
			t.Errorf("unmaskCSRFToken(%q) = %q, want the input unchanged", input, got)
		}
	}
	// A value that is not a raw token is not masked either: an empty context
	// token stays empty, which the layout reads as "no CSRF on this page".
	if got := maskCSRFToken(""); got != "" {
		t.Fatalf("maskCSRFToken(\"\") = %q, want empty", got)
	}
}

// base64URLRunInMarkup matches a maximal run of base64url characters. A masked
// token is a run of exactly maskedCSRFTokenLength; matching whole runs, rather
// than a fixed width between consumed delimiters, keeps a second token one
// character after the first from being skipped.
var base64URLRunInMarkup = regexp.MustCompile(`[A-Za-z0-9_-]+`)

// unmaskRenderedCSRFTokens replaces every masked token in body with the raw
// token it carries, so two renders on one CSRF cookie compare equal exactly
// when they differ only in the per-render pad. Tests comparing whole bodies for
// an existence oracle use it; the pad is the only intended difference.
func unmaskRenderedCSRFTokens(body string) string {
	return base64URLRunInMarkup.ReplaceAllStringFunc(body, func(run string) string {
		if len(run) != maskedCSRFTokenLength {
			return run
		}
		return unmaskCSRFToken(run)
	})
}

func TestUnmaskRenderedCSRFTokensFoldsOnlyThePad(t *testing.T) {
	raw := NewCSRFToken()
	first := `<input name="csrf_token" value="` + maskCSRFToken(raw) + `">`
	second := `<input name="csrf_token" value="` + maskCSRFToken(raw) + `">`
	if first == second {
		t.Fatal("fixture: two masks of one token rendered identically")
	}
	if unmaskRenderedCSRFTokens(first) != unmaskRenderedCSRFTokens(second) {
		t.Fatal("two masks of one token still differ after unmasking")
	}
	other := `<input name="csrf_token" value="` + maskCSRFToken(NewCSRFToken()) + `">`
	if unmaskRenderedCSRFTokens(first) == unmaskRenderedCSRFTokens(other) {
		t.Fatal("masks of two different tokens compare equal after unmasking")
	}

	// Adjacent tokens: one separator character, and none at all at the body's
	// edges. A run of 86 that is part of a longer run is not a token.
	pair := maskCSRFToken(raw) + `"` + maskCSRFToken(raw)
	if got, want := unmaskRenderedCSRFTokens(pair), raw+`"`+raw; got != want {
		t.Fatalf("two tokens one character apart: got %q, want %q", got, want)
	}
	longer := maskCSRFToken(raw) + "A"
	if got := unmaskRenderedCSRFTokens(longer); got != longer {
		t.Fatalf("a run longer than a masked token was rewritten: %q", got)
	}
}

func TestMaskCSRFTokenMasksEveryMintedToken(t *testing.T) {
	raw := NewCSRFToken()
	first, second := maskCSRFToken(raw), maskCSRFToken(raw)
	for _, masked := range []string{first, second} {
		if len(masked) != maskedCSRFTokenLength || masked == raw {
			t.Fatalf("maskCSRFToken(%q) = %q, want a fresh %d-character mask", raw, masked, maskedCSRFTokenLength)
		}
	}
	if first == second {
		t.Fatal("two masks of one token are identical; the pad is not fresh per call")
	}
}
