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

	"github.com/ovumcy/ovumcy-web/internal/models"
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
	for _, want := range []string{`status="400"`, `user_id="`} {
		if !strings.Contains(line, want) {
			t.Fatalf("validation event missing %s: %q", want, line)
		}
	}
	if strings.Contains(line, "SECRETVALUE") || strings.Contains(line, "validation-event@example.com") {
		t.Fatalf("validation event carries submitted data: %q", line)
	}
}

// ASVS V16.2.5: the refusal of a health field does not join the field's name to
// the signed-in account; a refusal with no session keeps its fixed error key.
func TestASVS_V16_2_5_SignedInValidationEventNamesNoField(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	handler := &Handler{auditLogEnabled: true}
	spec := globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid pregnancy test value")
	for _, signedIn := range []bool{true, false} {
		output.Reset()
		respondOnce(t, spec.Status, func(c fiber.Ctx) error {
			if signedIn {
				c.Locals(contextUserKey, &models.User{ID: 7, Role: models.RoleOwner})
			}
			return handler.respondMappedError(c, spec)
		})
		line := securityEventLine(t, output.String(), "request.validation", "refused")
		if strings.Contains(line, `user_id="7"`) != signedIn {
			t.Fatalf("signed in = %v, but the event is %q", signedIn, line)
		}
		if strings.Contains(line, "pregnancy") == signedIn {
			t.Fatalf("signed in = %v, wrong reason handling: %q", signedIn, line)
		}
	}
}

// ASVS V16.3.3: the entry points that answer a refusal without going through a
// mapped-error responder record it too, once, and only for validation.
func TestASVS_V16_3_3_EveryRefusalEntryPointRecordsValidation(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	handler := &Handler{auditLogEnabled: true, secretKey: []byte("0123456789abcdef0123456789abcdef")}
	validation := globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid input")
	for name, entry := range map[string]struct {
		status  int
		records int
		respond func(fiber.Ctx) error
	}{
		"transport 400":     {400, 1, func(c fiber.Ctx) error { return handler.RespondTransportError(c, 400) }},
		"transport 405":     {405, 1, func(c fiber.Ctx) error { return handler.RespondTransportError(c, 405) }},
		"transport 415":     {415, 1, func(c fiber.Ctx) error { return handler.RespondTransportError(c, 415) }},
		"transport 418":     {418, 1, func(c fiber.Ctx) error { return handler.RespondTransportError(c, 418) }},
		"transport 500":     {500, 0, func(c fiber.Ctx) error { return handler.RespondTransportError(c, 500) }},
		"settings redirect": {303, 1, func(c fiber.Ctx) error { return handler.redirectSettingsRefusal(c, validation) }},
		"settings redirect, exempt slot": {303, 1, func(c fiber.Ctx) error {
			return handler.redirectSettingsRefusalCSRFExempt(c, validation)
		}},
		"settings redirect, origin slot": {303, 1, func(c fiber.Ctx) error {
			return handler.redirectSettingsRefusalForRequestOrigin(c, validation)
		}},
		"symptom form, no script": {303, 1, func(c fiber.Ctx) error {
			c.Request().Header.Set("Accept", "text/html")
			return handler.respondSymptomMutationError(c, nil, validation, settingsSymptomSectionState{})
		}},
		"step-up callback, cross-site": {200, 1, func(c fiber.Ctx) error {
			c.Request().Header.Set(headerSecFetchSite, secFetchSiteCrossSite)
			return handler.refuseOIDCStepupCallback(c, "auth.stepup", validation)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			output.Reset()
			respondOnce(t, entry.status, entry.respond)
			if got := strings.Count(output.String(), `action="request.validation"`); got != entry.records {
				t.Fatalf("validation events = %d, want %d: %q", got, entry.records, output.String())
			}
		})
	}
}

// ASVS V16.3.3: the symptom form refused over HTMX renders its own section and
// records the refusal once, naming no field for a signed-in owner.
func TestASVS_V16_3_3_HTMXSymptomRefusalRecordsOneEvent(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true})
	user := createOnboardingTestUser(t, database, "validation-symptom-htmx@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodPost, "/api/v1/symptoms", strings.NewReader(url.Values{
		"name": {""},
	}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Cookie", authCookie)
	bindDayWriteForTest(t, request, user.ID)

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", response.StatusCode)
	}

	if got := strings.Count(output.String(), `action="request.validation"`); got != 1 {
		t.Fatalf("validation events = %d, want 1: %q", got, output.String())
	}
	line := securityEventLine(t, output.String(), "request.validation", "refused")
	if !strings.Contains(line, `user_id="`) || strings.Contains(line, `reason="`) {
		t.Fatalf("signed-in validation event must carry user_id and no reason: %q", line)
	}
}

func respondOnce(t *testing.T, status int, respond func(fiber.Ctx) error) {
	t.Helper()

	app := fiber.New()
	app.Get("/refuse", respond)
	request := httptest.NewRequest(http.MethodGet, "/refuse", nil)
	request.Header.Set("Accept", "application/json")
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != status {
		t.Fatalf("expected status %d, got %d", status, response.StatusCode)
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
