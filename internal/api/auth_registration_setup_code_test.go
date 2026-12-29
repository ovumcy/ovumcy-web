package api

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

func testAppSetupCode(t *testing.T) string {
	t.Helper()
	code, err := security.SetupCode([]byte(testAppSecretKey))
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}
	return code
}

func setupCodeSignUpForm(email, code string) url.Values {
	return url.Values{
		"email":            {email},
		"password":         {"StrongPass1"},
		"confirm_password": {"StrongPass1"},
		"consent":          {"true"},
		"setup_code":       {code},
	}
}

func accountCount(t *testing.T, database *gorm.DB) int64 {
	t.Helper()
	var count int64
	if err := database.Model(&models.User{}).Count(&count).Error; err != nil {
		t.Fatalf("count users: %v", err)
	}
	return count
}

// TestFirstSignUpAsksForTheSetupCode walks the browser form of an empty
// first-owner server: the page asks for the code, a wrong one comes back as a
// message that names the command, and the right one creates the account. Neither
// the server's code nor the typed one reaches the log or a page.
func TestFirstSignUpAsksForTheSetupCode(t *testing.T) {
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{registrationMode: services.RegistrationModeFirstOwner, auditLogEnabled: true})
	const wrongCode = "WRNG-WRNG-WRNG-WRNG"
	code := testAppSetupCode(t)

	originalWriter := log.Writer()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(originalWriter)

	page := func(cookie string) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/register", nil)
		request.Header.Set("Accept-Language", "en")
		if cookie != "" {
			request.Header.Set("Cookie", flashCookieName+"="+cookie)
		}
		return mustReadBodyString(t, mustAppResponse(t, app, request).Body)
	}
	submit := func(typed string) *http.Response {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(setupCodeSignUpForm("first-owner@example.com", typed).Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return mustAppResponse(t, app, request)
	}

	if htmlElementByID(mustParseHTMLDocument(t, page("")), "register-setup-code") == nil {
		t.Fatal("the first sign-up page must have the setup code field")
	}

	refused := submit(wrongCode)
	if refused.StatusCode != http.StatusSeeOther || refused.Header.Get("Location") != "/register" {
		t.Fatalf("a wrong code: status %d to %q, want 303 to /register", refused.StatusCode, refused.Header.Get("Location"))
	}
	answer := page(responseCookieValue(refused.Cookies(), flashCookieName))
	if htmlAuthErrorByKey(mustParseHTMLDocument(t, answer), "auth.error.setup_code_invalid") == nil || !strings.Contains(answer, "ovumcy setup-code") {
		t.Fatal("the refusal must name the command that prints the code")
	}
	if strings.Contains(answer, wrongCode) || strings.Contains(answer, code) {
		t.Fatal("the page repeats a setup code")
	}
	if got := accountCount(t, database); got != 0 {
		t.Fatalf("a refused sign-up created %d account(s)", got)
	}

	accepted := submit(strings.ToLower(code))
	if accepted.StatusCode != http.StatusSeeOther || accepted.Header.Get("Location") != "/register/welcome" {
		t.Fatalf("the right code: status %d to %q, want 303 to /register/welcome", accepted.StatusCode, accepted.Header.Get("Location"))
	}
	if got := accountCount(t, database); got != 1 {
		t.Fatalf("got %d accounts, want 1", got)
	}
	if !strings.Contains(logged.String(), "setup code invalid") {
		t.Fatal("the refusal left no line: this test would not see a logged code either")
	}
	for _, secret := range []string{wrongCode, code, strings.ToLower(code)} {
		if strings.Contains(logged.String(), secret) {
			t.Fatal("a setup code reached the log")
		}
	}
}

func TestFirstSignUpRefusesAMissingOrWrongSetupCodeOverJSON(t *testing.T) {
	app, database := newOnboardingTestAppWithRegistrationMode(t, services.RegistrationModeFirstOwner)
	for name, change := range map[string]func(map[string]string){
		"no member":  func(map[string]string) {},
		"empty":      func(body map[string]string) { body["setup_code"] = "" },
		"wrong code": func(body map[string]string) { body["setup_code"] = "AAAA-AAAA-AAAA-AAAA" },
	} {
		body := map[string]string{"email": "first-owner@example.com", "password": "StrongPass1", "confirm_password": "StrongPass1", "consent": "true"}
		change(body)
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/users", bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json")
		response := mustAppResponse(t, app, request)
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", name, response.StatusCode)
		}
		if got := readAPIError(t, response.Body); got != "setup code invalid" {
			t.Fatalf("%s: got %q", name, got)
		}
	}
	if got := accountCount(t, database); got != 0 {
		t.Fatalf("refused sign-ups created %d account(s)", got)
	}
}

// Two people who both hold the code still create one account.
func TestTwoFirstSignUpsWithTheSetupCodeCreateOneAccount(t *testing.T) {
	app, database := newOnboardingTestAppWithRegistrationMode(t, services.RegistrationModeFirstOwner)
	code := testAppSetupCode(t)

	statuses := make([]int, 2)
	failures := make([]error, 2)
	var wait sync.WaitGroup
	for index, email := range []string{"one@example.com", "two@example.com"} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(setupCodeSignUpForm(email, code).Encode()))
			request.Header.Set("Accept", "application/json")
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				failures[index] = err
				return
			}
			statuses[index] = response.StatusCode
			_ = response.Body.Close()
		}()
	}
	wait.Wait()

	for _, err := range failures {
		if err != nil {
			t.Fatalf("sign-up request: %v", err)
		}
	}
	if statuses[0]+statuses[1] != http.StatusCreated+http.StatusForbidden || statuses[0] == statuses[1] {
		t.Fatalf("got statuses %v, want one 201 and one 403", statuses)
	}
	if got := accountCount(t, database); got != 1 {
		t.Fatalf("got %d accounts, want 1", got)
	}
}

// Open sign-up never asks for the code.
func TestOpenSignUpPageHasNoSetupCodeField(t *testing.T) {
	app, _ := newOnboardingTestAppWithRegistrationMode(t, services.RegistrationModeOpen)
	markup := mustReadBodyString(t, mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/register", nil)).Body)
	document := mustParseHTMLDocument(t, markup)
	if htmlElementByID(document, "register-form") == nil || htmlElementByID(document, "register-setup-code") != nil {
		t.Fatal("open sign-up must show the form without the setup code field")
	}
}
