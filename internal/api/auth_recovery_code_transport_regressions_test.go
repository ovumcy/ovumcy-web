package api

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/net/html"
)

// TestTransportLayerDoesNotImportBcrypt sweeps every non-test file in the
// package for a golang.org/x/crypto/bcrypt import. Credential and
// recovery-code verification decisions belong to the services layer; the
// register-pickup handler carried the one bcrypt comparison living in
// transport until it moved behind AuthService.VerifyStoredRecoveryCode. No
// allowlist: a future import fails here by file name.
func TestTransportLayerDoesNotImportBcrypt(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fileSet := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imported := range parsed.Imports {
			if strings.Trim(imported.Path.Value, `"`) == "golang.org/x/crypto/bcrypt" {
				t.Errorf("%s imports golang.org/x/crypto/bcrypt: credential verification belongs in internal/services", name)
			}
		}
	}
}

func TestRegisterJSONSuccessDoesNotExposeRecoveryCode(t *testing.T) {
	app, _ := newOnboardingTestApp(t)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(url.Values{
		"email":            {"json-register@example.com"},
		"password":         {"StrongPass1"},
		"confirm_password": {"StrongPass1"},
		"consent":          {"true"},
	}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")

	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusCreated)

	payload := readRecoveryCodeFlowJSON(t, response)
	if got, ok := payload["ok"].(bool); !ok || !got {
		t.Fatalf("expected ok=true payload, got %#v", payload)
	}
	if got := stringValue(payload["next_step"]); got != "register_welcome" {
		t.Fatalf("expected next_step register_welcome, got %#v", payload["next_step"])
	}
	if got := stringValue(payload["next_path"]); got != "/register/welcome" {
		t.Fatalf("expected next_path /register/welcome, got %#v", payload["next_path"])
	}
	if _, exposed := payload["recovery_code"]; exposed {
		t.Fatalf("did not expect recovery_code in JSON register response: %#v", payload)
	}

	pickup := responseCookieValue(response.Cookies(), registerPickupCookieName)
	if pickup == "" {
		t.Fatal("expected pickup cookie on register JSON response")
	}
	if cookie := responseCookieValue(response.Cookies(), authCookieName); cookie != "" {
		t.Fatalf("expected no auth cookie on register JSON response; got %q", cookie)
	}
	if cookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName); cookie != "" {
		t.Fatalf("expected no recovery cookie on register JSON response; got %q", cookie)
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)
	assertRecoveryCodeTransportCookies(t, pickupResponse)
}

func TestResetPasswordJSONSuccessDoesNotExposeRecoveryCode(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "json-reset@example.com", "StrongPass1", true)

	recoveryCode := mustSetRecoveryCodeForUser(t, database, user.ID)
	startResetRequest := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets", strings.NewReader(url.Values{
		"email":         {user.Email},
		"recovery_code": {recoveryCode},
		"password":      {"StrongPass1"},
	}.Encode()))
	startResetRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	startResetResponse := mustAppResponse(t, app, startResetRequest)
	assertStatusCode(t, startResetResponse, http.StatusSeeOther)

	resetCookie := responseCookieValue(startResetResponse.Cookies(), resetPasswordCookieName)
	if resetCookie == "" {
		t.Fatal("expected reset-password cookie after forgot-password flow")
	}

	completeResetRequest := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets/redeem", strings.NewReader(url.Values{
		"password":         {"EvenStronger2"},
		"confirm_password": {"EvenStronger2"},
	}.Encode()))
	completeResetRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	completeResetRequest.Header.Set("Accept", "application/json")
	completeResetRequest.Header.Set("Cookie", resetPasswordCookieName+"="+resetCookie)

	completeResetResponse := mustAppResponse(t, app, completeResetRequest)
	assertStatusCode(t, completeResetResponse, http.StatusOK)

	payload := readRecoveryCodeFlowJSON(t, completeResetResponse)
	assertRecoveryCodeIssuedViaSurface(t, payload, "/recovery-code")
	assertRecoveryCodeTransportCookies(t, completeResetResponse)
}

func TestRegenerateRecoveryCodeRedirectsToDedicatedRecoveryPage(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "settings-regenerate@example.com")

	response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/recovery-code", url.Values{
		"password": {"StrongPass1"},
	}, nil)
	assertStatusCode(t, response, http.StatusSeeOther)
	if location := response.Header.Get("Location"); location != "/recovery-code" {
		t.Fatalf("expected redirect to /recovery-code, got %q", location)
	}

	recoveryCookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName)
	if recoveryCookie == "" {
		t.Fatal("expected recovery-code page cookie after regeneration")
	}
	newAuthCookie := responseCookieValue(response.Cookies(), authCookieName)
	if newAuthCookie == "" {
		t.Fatal("expected fresh auth cookie after recovery code regeneration (session version was bumped)")
	}

	recoveryPageRequest := httptest.NewRequest(http.MethodGet, "/recovery-code", nil)
	recoveryPageRequest.Header.Set("Accept-Language", "en")
	recoveryPageRequest.Header.Set("Cookie", authCookieName+"="+newAuthCookie+"; "+recoveryCodeCookieName+"="+recoveryCookie)

	recoveryPageResponse := mustAppResponse(t, ctx.app, recoveryPageRequest)
	assertStatusCode(t, recoveryPageResponse, http.StatusOK)
	recoveryPage := mustReadBodyString(t, recoveryPageResponse.Body)
	assertPageSignOut(t, "/recovery-code", recoveryPage, "data-footer-sign-out")

	assertRecoveryCodeSurface(t, recoveryPage, recoveryCodeSurfaceExpectations{
		expectedAction: "/settings",
		expectedTarget: recoveryCodeContinueTargetSettings,
		expectedCode:   expectedRecoveryCodeFromSealedCookie(t, recoveryCookie),
	})
}

func TestRegenerateRecoveryCodeJSONDoesNotExposeRecoveryCode(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "settings-regenerate-json@example.com")

	response := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/recovery-code", url.Values{
		"password": {"StrongPass1"},
	}, map[string]string{
		"Accept": "application/json",
	})
	assertStatusCode(t, response, http.StatusOK)

	payload := readRecoveryCodeFlowJSON(t, response)
	assertRecoveryCodeIssuedViaSurface(t, payload, "/recovery-code")

	recoveryCookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName)
	if recoveryCookie == "" {
		t.Fatal("expected recovery-code page cookie after json regeneration")
	}
}

func TestRegisterInlineRecoveryStepConsumesCookieAfterFirstView(t *testing.T) {
	app, _ := newOnboardingTestApp(t)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(url.Values{
		"email":            {"one-time-recovery@example.com"},
		"password":         {"StrongPass1"},
		"confirm_password": {"StrongPass1"},
		"consent":          {"true"},
	}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept-Language", "en")

	registerResponse := mustAppResponse(t, app, request)
	assertStatusCode(t, registerResponse, http.StatusSeeOther)
	if location := registerResponse.Header.Get("Location"); location != "/register/welcome" {
		t.Fatalf("expected register success redirect /register/welcome, got %q", location)
	}
	pickup := responseCookieValue(registerResponse.Cookies(), registerPickupCookieName)
	if pickup == "" {
		t.Fatal("expected pickup cookie after registration")
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	response := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, response, http.StatusSeeOther)
	if location := response.Header.Get("Location"); location != "/register" {
		t.Fatalf("expected pickup success redirect /register, got %q", location)
	}

	authCookie := responseCookieValue(response.Cookies(), authCookieName)
	recoveryCookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName)
	if authCookie == "" || recoveryCookie == "" {
		t.Fatal("expected auth and recovery cookies after pickup")
	}

	firstViewRequest := httptest.NewRequest(http.MethodGet, "/register", nil)
	firstViewRequest.Header.Set("Accept-Language", "en")
	firstViewRequest.Header.Set("Cookie", authCookieName+"="+authCookie+"; "+recoveryCodeCookieName+"="+recoveryCookie)

	firstViewResponse := mustAppResponse(t, app, firstViewRequest)
	assertStatusCode(t, firstViewResponse, http.StatusOK)
	body := mustReadBodyString(t, firstViewResponse.Body)
	assertPageSignOut(t, "/register recovery step", body, "data-footer-sign-out")
	assertBodyContainsAll(t, body,
		bodyStringMatch{fragment: `data-auth-inline-recovery`, message: "expected inline recovery block on first view"},
		bodyStringMatch{fragment: `id="recovery-code"`, message: "expected recovery code on first view"},
	)

	clearedCookie := responseCookie(firstViewResponse.Cookies(), recoveryCodeCookieName)
	if clearedCookie == nil {
		t.Fatal("expected recovery-code cookie to be cleared after first view")
	}
	if clearedCookie.Value != "" || !clearedCookie.Expires.Before(time.Now()) {
		t.Fatalf("expected recovery-code cookie to be cleared, got %#v", clearedCookie)
	}

	secondViewRequest := httptest.NewRequest(http.MethodGet, "/register", nil)
	secondViewRequest.Header.Set("Accept-Language", "en")
	secondViewRequest.Header.Set("Cookie", authCookieName+"="+authCookie)

	secondViewResponse := mustAppResponse(t, app, secondViewRequest)
	assertStatusCode(t, secondViewResponse, http.StatusSeeOther)
	if location := secondViewResponse.Header.Get("Location"); location != "/onboarding" {
		t.Fatalf("expected second recovery-code request to redirect to /onboarding, got %q", location)
	}
}

func TestRecoveryCodePageRedirectsInlineRegistrationSurfaceBackToRegister(t *testing.T) {
	app, _ := newOnboardingTestApp(t)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(url.Values{
		"email":            {"inline-surface@example.com"},
		"password":         {"StrongPass1"},
		"confirm_password": {"StrongPass1"},
		"consent":          {"true"},
	}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept-Language", "en")

	registerResponse := mustAppResponse(t, app, request)
	assertStatusCode(t, registerResponse, http.StatusSeeOther)
	pickup := responseCookieValue(registerResponse.Cookies(), registerPickupCookieName)
	if pickup == "" {
		t.Fatal("expected pickup cookie after registration")
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	response := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, response, http.StatusSeeOther)

	authCookie := responseCookieValue(response.Cookies(), authCookieName)
	recoveryCookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName)
	if authCookie == "" || recoveryCookie == "" {
		t.Fatal("expected auth and recovery cookies after pickup")
	}

	recoveryPageRequest := httptest.NewRequest(http.MethodGet, "/recovery-code", nil)
	recoveryPageRequest.Header.Set("Accept-Language", "en")
	recoveryPageRequest.Header.Set("Cookie", authCookieName+"="+authCookie+"; "+recoveryCodeCookieName+"="+recoveryCookie)

	recoveryPageResponse := mustAppResponse(t, app, recoveryPageRequest)
	assertStatusCode(t, recoveryPageResponse, http.StatusSeeOther)
	if location := recoveryPageResponse.Header.Get("Location"); location != "/register" {
		t.Fatalf("expected inline registration recovery cookie to redirect back to /register, got %q", location)
	}
}

func readRecoveryCodeFlowJSON(t *testing.T, response *http.Response) map[string]any {
	t.Helper()

	payload := map[string]any{}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("decode recovery-code json response: %v", err)
	}
	return payload
}

func assertRecoveryCodeIssuedViaSurface(t *testing.T, payload map[string]any, expectedPath string) {
	t.Helper()

	if got, ok := payload["ok"].(bool); !ok || !got {
		t.Fatalf("expected ok=true payload, got %#v", payload)
	}
	if got := strings.TrimSpace(stringValue(payload["next_step"])); got != "recovery_code" {
		t.Fatalf("expected next_step recovery_code, got %#v", payload["next_step"])
	}
	if got := strings.TrimSpace(stringValue(payload["next_path"])); got != expectedPath {
		t.Fatalf("expected next_path %s, got %#v", expectedPath, payload["next_path"])
	}
	if _, exposed := payload["recovery_code"]; exposed {
		t.Fatalf("did not expect recovery_code in json payload: %#v", payload)
	}
}

func assertRecoveryCodeTransportCookies(t *testing.T, response *http.Response) {
	t.Helper()

	authCookie := responseCookieValue(response.Cookies(), authCookieName)
	if authCookie == "" {
		t.Fatal("expected auth cookie in recovery-code issuance response")
	}
	recoveryCookie := responseCookieValue(response.Cookies(), recoveryCodeCookieName)
	if recoveryCookie == "" {
		t.Fatal("expected recovery-code page cookie in issuance response")
	}
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

type recoveryCodeSurfaceExpectations struct {
	expectedAction string
	expectedTarget string
	expectedCode   string
	inline         bool
}

func assertRecoveryCodeSurface(t *testing.T, markup string, expectations recoveryCodeSurfaceExpectations) {
	t.Helper()

	document := mustParseHTMLDocument(t, markup)
	panel := requireRecoveryCodeSurfacePanel(t, document, expectations.inline)
	assertRenderedRecoveryCodeValue(t, panel, expectations.expectedCode)
	assertRecoveryCodeDisplayLayout(t, panel)
	assertRecoveryCodeConfirmFormSurface(t, panel, expectations.expectedAction, expectations.expectedTarget)
}

// The reveal's layout is display only: no eyebrow, the note after the copy
// and download buttons, and a mask toggle that exists only with script, so
// without script the code always reads.
func assertRecoveryCodeDisplayLayout(t *testing.T, panel *html.Node) {
	t.Helper()

	order := htmlFindElements(panel, func(node *html.Node) bool {
		return node.Type == html.ElementNode && (htmlHasClass(node, "auth-eyebrow") ||
			htmlAttr(node, "data-recovery-action") != "" || htmlHasAttr(node, "data-recovery-code-note"))
	})
	var sequence []string
	for _, node := range order {
		switch {
		case htmlHasClass(node, "auth-eyebrow"):
			sequence = append(sequence, "eyebrow")
		case htmlHasAttr(node, "data-recovery-code-note"):
			sequence = append(sequence, "note")
		default:
			sequence = append(sequence, htmlAttr(node, "data-recovery-action"))
		}
	}
	if got := strings.Join(sequence, ","); got != "copy,download,note" {
		t.Fatalf("expected copy, download, then the note and no eyebrow; got %q", got)
	}

	toggle := htmlFindElement(panel, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-recovery-code-mask-toggle")
	})
	if toggle == nil {
		t.Fatal("expected the recovery code mask toggle")
	}
	if !htmlHasAttr(toggle, "data-scripted-only") {
		t.Fatal("the mask toggle must be script-only so the code reads without script")
	}
	if got := htmlAttr(toggle, "aria-controls"); got != "recovery-code" {
		t.Fatalf("expected the mask toggle to control #recovery-code, got %q", got)
	}
	if htmlHasAttr(htmlElementByID(panel, "recovery-code"), "data-recovery-code-masked") {
		t.Fatal("the server must render the code unmasked")
	}
}

// expectedRecoveryCodeFromSealedCookie opens the sealed recovery-code page
// cookie under the shared test app's secret and returns the code it carries.
// A surface assertion compares the rendered value against what the server
// actually sealed, rather than merely checking non-emptiness — a rendered
// code that differs from the sealed one, or that is malformed, must fail.
func expectedRecoveryCodeFromSealedCookie(t *testing.T, sealed string) string {
	t.Helper()

	codec, err := newSecureCookieCodec([]byte(testAppSecretKey))
	if err != nil {
		t.Fatalf("init secure cookie codec: %v", err)
	}
	decoded, err := codec.open(recoveryCodeCookieName, sealed)
	if err != nil {
		t.Fatalf("open recovery-code cookie: %v", err)
	}
	payload := recoveryCodePagePayload{}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		t.Fatalf("decode recovery-code cookie payload: %v", err)
	}
	code := strings.TrimSpace(payload.RecoveryCode)
	if code == "" {
		t.Fatal("expected a recovery code in the sealed cookie payload")
	}
	return code
}

func requireRecoveryCodeSurfacePanel(t *testing.T, document *html.Node, inline bool) *html.Node {
	t.Helper()

	panel := htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-recovery-code-tools")
	})
	if panel == nil {
		t.Fatal("expected recovery-code surface")
	}
	if inline && !htmlHasAttr(panel, "data-auth-inline-recovery") {
		t.Fatal("expected inline recovery-code surface")
	}
	if !inline && htmlHasAttr(panel, "data-auth-inline-recovery") {
		t.Fatal("did not expect inline recovery-code surface")
	}
	return panel
}

func assertRenderedRecoveryCodeValue(t *testing.T, panel *html.Node, expectedCode string) {
	t.Helper()

	recoveryCode := htmlElementByID(panel, "recovery-code")
	if recoveryCode == nil {
		t.Fatal("expected rendered recovery code")
	}
	rendered := normalizeHTMLText(htmlNodeText(recoveryCode))
	if err := services.ValidateRecoveryCodeFormat(rendered); err != nil {
		t.Fatalf("expected rendered recovery code to match the %s-XXXX-XXXX-XXXX format, got %q", "OVUM", rendered)
	}
	if expectedCode == "" {
		t.Fatal("assertRenderedRecoveryCodeValue requires an expected code to compare against")
	}
	if rendered != expectedCode {
		t.Fatalf("expected rendered recovery code %q, got %q", expectedCode, rendered)
	}
}

func assertRecoveryCodeConfirmFormSurface(t *testing.T, panel *html.Node, expectedAction string, expectedTarget string) {
	t.Helper()

	confirmForm := htmlFindElement(panel, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "form" && htmlHasAttr(node, "data-recovery-code-confirm")
	})
	if confirmForm == nil {
		t.Fatal("expected recovery confirmation form")
	}
	if got := htmlAttr(confirmForm, "action"); got != expectedAction {
		t.Fatalf("expected recovery confirmation action %q, got %q", expectedAction, got)
	}
	if got := htmlAttr(confirmForm, "data-recovery-continue-target"); got != expectedTarget {
		t.Fatalf("expected recovery confirmation target %q, got %q", expectedTarget, got)
	}
	assertRecoveryCodeConfirmControl(t, confirmForm, "data-recovery-code-checkbox", "expected recovery confirmation checkbox")
	assertRecoveryCodeConfirmControl(t, confirmForm, "data-recovery-code-submit", "expected recovery confirmation submit button")
}

func assertRecoveryCodeConfirmControl(t *testing.T, confirmForm *html.Node, attr string, missingMessage string) {
	t.Helper()

	control := htmlFindElement(confirmForm, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, attr)
	})
	if control == nil {
		t.Fatal(missingMessage)
	}
}
