package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

const (
	prefillKnownEmail   = "known-owner@example.com"
	prefillUnknownEmail = "other-owner@example.com"
)

func signedOutFormRequest(path string, form url.Values) *http.Request {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept-Language", "en")
	return request
}

// openedFlash is the decrypted flash of a response, field by field.
func openedFlash(t *testing.T, response *http.Response) map[string]any {
	t.Helper()
	raw := responseCookieValue(response.Cookies(), flashCookieName)
	if raw == "" {
		return nil
	}
	codec, err := newSecureCookieCodec([]byte("test-secret-key"))
	if err != nil {
		t.Fatalf("codec: %v", err)
	}
	decoded, err := codec.open(flashCookieName, raw)
	if err != nil {
		t.Fatalf("open flash: %v", err)
	}
	fields := map[string]any{}
	if err := json.Unmarshal(decoded, &fields); err != nil {
		t.Fatalf("decode flash: %v", err)
	}
	return fields
}

// answerShape is everything a client can tell about an answer apart from the
// random bytes of a sealed value: status, headers, and each cookie's name,
// length and attributes.
func answerShape(t *testing.T, response *http.Response) []string {
	t.Helper()
	shape := []string{fmt.Sprintf("status %d", response.StatusCode), "body " + mustReadBodyString(t, response.Body)}
	for name, values := range response.Header {
		if name == "Set-Cookie" || name == "Date" || name == "X-Request-Id" {
			continue
		}
		shape = append(shape, name+": "+strings.Join(values, ","))
	}
	for _, cookie := range response.Cookies() {
		shape = append(shape, fmt.Sprintf("cookie %s len=%d path=%s httponly=%t secure=%t samesite=%d maxage=%d expires=%t",
			cookie.Name, len(cookie.Value), cookie.Path, cookie.HttpOnly, cookie.Secure, cookie.SameSite, cookie.MaxAge, !cookie.Expires.IsZero()))
	}
	sort.Strings(shape)
	return shape
}

func pageAfter(t *testing.T, app *fiber.App, response *http.Response) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, response.Header.Get("Location"), nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", flashCookieName+"="+responseCookieValue(response.Cookies(), flashCookieName))
	page := mustAppResponse(t, app, request)
	assertStatusCode(t, page, http.StatusOK)
	return mustReadBodyString(t, page.Body)
}

func TestRefusedSignedOutFormsAnswerAKnownAndAnUnknownEmailAlike(t *testing.T) {
	if len(prefillKnownEmail) != len(prefillUnknownEmail) {
		t.Fatal("the two addresses must be of one length")
	}
	for _, tc := range []struct {
		name string
		path string
		form url.Values
	}{
		{"wrong password", "/api/v1/sessions", url.Values{"password": {"WrongPass1"}}},
		{"empty password", "/api/v1/sessions", url.Values{"password": {""}}},
		{"weak password", "/api/v1/users", url.Values{"password": {"1234567"}, "confirm_password": {"1234567"}, "consent": {"true"}}},
		{"passwords differ", "/api/v1/users", url.Values{"password": {"StrongPass1"}, "confirm_password": {"StrongPass2"}, "consent": {"true"}}},
		{"no consent", "/api/v1/users", url.Values{"password": {"StrongPass1"}, "confirm_password": {"StrongPass1"}}},
		{"wrong recovery code", "/api/v1/password-resets", url.Values{"recovery_code": {"OVUM-AAAA-BBBB-CCCC"}, "password": {"WrongPass1"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, database := newOnboardingTestApp(t)
			createOnboardingTestUser(t, database, prefillKnownEmail, "StrongPass1", true)

			answer := func(email string) (*http.Response, []string, string) {
				form := maps.Clone(tc.form)
				form.Set("email", email)
				response := mustAppResponse(t, app, signedOutFormRequest(tc.path, form))
				shape := answerShape(t, response)
				for field := range openedFlash(t, response) {
					if field != "auth_error" && field != "auth_email" && field != "forgot_password_email" && field != "expires_at" {
						t.Fatalf("the flash carries the unexpected field %q", field)
					}
				}
				page := pageAfter(t, app, response)
				if !strings.Contains(page, `value="`+email+`"`) {
					t.Fatalf("the refused page does not hold the typed email %q", email)
				}
				for _, secret := range []string{tc.form.Get("password"), tc.form.Get("recovery_code")} {
					if secret != "" && strings.Contains(page, secret) {
						t.Fatalf("the refused page holds a submitted secret")
					}
				}
				return response, shape, strings.ReplaceAll(page, email, "EMAIL")
			}

			_, knownShape, knownPage := answer(prefillKnownEmail)
			_, unknownShape, unknownPage := answer(prefillUnknownEmail)
			if !slices.Equal(knownShape, unknownShape) {
				t.Fatalf("answers differ:\n%q\n%q", knownShape, unknownShape)
			}
			if knownPage != unknownPage {
				t.Fatal("the pages behind the two answers differ beyond the address")
			}
		})
	}
}

// Malformed and over-long input never enters the cookie, and a legal address
// with markup characters is escaped where it is shown.
func TestRefusedSignInBoundsAndEscapesTheEchoedEmail(t *testing.T) {
	app, _ := newOnboardingTestApp(t)
	refuse := func(email string) *http.Response {
		return mustAppResponse(t, app, signedOutFormRequest("/api/v1/sessions", url.Values{"email": {email}, "password": {"WrongPass1"}}))
	}

	for _, email := range []string{`"><script>alert(1)</script>`, strings.Repeat("a", 4000) + "@example.com"} {
		response := refuse(email)
		if got := openedFlash(t, response)["auth_email"]; got != nil {
			t.Fatalf("an unusable address entered the flash: %.40v", got)
		}
		if size := len(responseCookieValue(response.Cookies(), flashCookieName)); size > 400 {
			t.Fatalf("flash cookie grew to %d bytes", size)
		}
	}

	page := pageAfter(t, app, refuse("a&b'c@example.com"))
	if !strings.Contains(page, `value="a&amp;b&#39;c@example.com"`) {
		t.Fatal("the echoed address is not escaped in the field")
	}
}

func TestLanguageSwitchCarriesTheTypedEmailToASignedOutPageOnly(t *testing.T) {
	app, _ := newOnboardingTestApp(t)
	switchLanguage := func(next string, email string) *http.Response {
		response := mustAppResponse(t, app, signedOutFormRequest("/lang", url.Values{"lang": {"de"}, "next": {next}, "email": {email}}))
		assertStatusCode(t, response, http.StatusSeeOther)
		if location := response.Header.Get("Location"); location != next {
			t.Fatalf("redirected to %q, want %q", location, next)
		}
		return response
	}

	for _, next := range []string{"/login", "/register", "/forgot-password"} {
		response := switchLanguage(next, "Typed@Example.com")
		if strings.Contains(responseCookieValue(response.Cookies(), flashCookieName), "typed@") {
			t.Fatal("the address is readable in the cookie")
		}
		page := pageAfter(t, app, response)
		if !strings.Contains(page, `value="typed@example.com"`) {
			t.Fatalf("%s does not hold the typed email after the switch", next)
		}
		if next == "/forgot-password" && strings.Contains(page, `id="recovery-code"`) {
			t.Fatal("a language switch moved recovery on to its second step")
		}
	}

	for _, refused := range []*http.Response{
		switchLanguage("/privacy", "typed@example.com"),
		switchLanguage("/login", ""),
		switchLanguage("/login", "not an address"),
	} {
		if responseCookieValue(refused.Cookies(), flashCookieName) != "" {
			t.Fatal("expected no flash cookie")
		}
	}
}
