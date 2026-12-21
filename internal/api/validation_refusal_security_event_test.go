package api

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// ASVS V16.3.3: both responders record a validation refusal, and neither
// records a refusal of another category.
func TestASVS_V16_3_3_EachResponderRecordsOnlyValidationRefusals(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	handler := &Handler{auditLogEnabled: true}
	responders := map[string]func(fiber.Ctx, APIErrorSpec) error{
		"global": handler.respondGlobalMappedError,
		"mapped": handler.respondMappedError,
	}
	for name, respond := range responders {
		for _, testCase := range []struct {
			spec     APIErrorSpec
			recorded bool
		}{
			{globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid input"), true},
			{globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "cycle start replace required"), false},
		} {
			output.Reset()
			app := fiber.New()
			app.Get("/refuse", func(c fiber.Ctx) error { return respond(c, testCase.spec) })
			request := httptest.NewRequest(http.MethodGet, "/refuse", nil)
			request.Header.Set("Accept", "application/json")
			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("%s: request failed: %v", name, err)
			}
			_ = response.Body.Close()
			if response.StatusCode != testCase.spec.Status {
				t.Fatalf("%s: expected status %d, got %d", name, testCase.spec.Status, response.StatusCode)
			}
			if got := strings.Contains(output.String(), `action="request.validation"`); got != testCase.recorded {
				t.Fatalf("%s: category %q recorded = %v, want %v: %q", name, testCase.spec.Category, got, testCase.recorded, output.String())
			}
		}
	}
}

// ASVS V16.3.3: a refused input is a security event, not only a status code.
// With the audit stream on, a mapped validation refusal leaves one line that
// carries the fixed error key and status, never the submitted value.
func TestASVS_V16_3_3_ValidationRefusalIsASecurityEvent(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true})
	user := createOnboardingTestUser(t, database, "validation-event@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodPut, "/api/v1/days/not-a-date-SECRETVALUE", strings.NewReader(url.Values{
		"is_period": {"true"},
	}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", authCookie)

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", response.StatusCode)
	}

	line := securityEventLine(t, output.String(), "request.validation", "refused")
	for _, want := range []string{`status="400"`, `reason="`, `user_id="`} {
		if !strings.Contains(line, want) {
			t.Fatalf("validation event missing %s: %q", want, line)
		}
	}
	if strings.Contains(line, "SECRETVALUE") || strings.Contains(line, "validation-event@example.com") {
		t.Fatalf("validation event carries submitted data: %q", line)
	}
}

// With the audit stream off the same refusal prints nothing.
func TestASVS_V16_3_3_ValidationRefusalEventHonoursTheAuditFlag(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "validation-event-off@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodPut, "/api/v1/days/not-a-date", strings.NewReader("is_period=true"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", authCookie)
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if strings.Contains(output.String(), `action="request.validation"`) {
		t.Fatalf("audit stream off but a validation event was written: %q", output.String())
	}
}
