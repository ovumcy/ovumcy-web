package api

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/valyala/fasthttp"
)

var auditAccountRefPattern = regexp.MustCompile(`account_ref="([^"]*)"`)

func postAuthForm(t *testing.T, app *fiber.App, path string, form url.Values) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept-Language", "en")
	response := mustAppResponse(t, app, request)
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
}

// auditLineRefs returns the account_ref of each `auth.` security line in text,
// "" for a line carrying none.
func auditLineRefs(text string, action string) []string {
	refs := []string{}
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "security event:") || !strings.Contains(line, `action="`+action+`"`) {
			continue
		}
		match := auditAccountRefPattern.FindStringSubmatch(line)
		if match == nil {
			refs = append(refs, "")
			continue
		}
		refs = append(refs, match[1])
	}
	return refs
}

// A handler that cannot derive the key (no SECRET_KEY) leaves the request
// without a reference rather than with a constant one that would group every
// account together; a configured one, as the control, does attach it.
func TestNoteAuditAccountAttachesNothingWithoutAKey(t *testing.T) {
	app := fiber.New()
	c := app.AcquireCtx(&fasthttp.RequestCtx{})
	defer app.ReleaseCtx(c)

	(&Handler{auditLogEnabled: true, secretKey: []byte("0123456789abcdef0123456789abcdef")}).noteAuditAccount(c, "owner@example.com")
	if _, ok := auditAccountRefField(c, "auth.login"); !ok {
		t.Fatal("control: a configured key attached no reference, so the absence below proves nothing")
	}

	keyless := app.AcquireCtx(&fasthttp.RequestCtx{})
	defer app.ReleaseCtx(keyless)
	(&Handler{auditLogEnabled: true}).noteAuditAccount(keyless, "owner@example.com")
	if field, ok := auditAccountRefField(keyless, "auth.login"); ok {
		t.Fatalf("a handler without a key attached %+v", field)
	}
}

func TestPreSessionAuthEventsCarryAKeyedAccountPseudonym(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{auditLogEnabled: true})
	var out bytes.Buffer
	log.SetOutput(&out)

	login := func(email string) {
		postAuthForm(t, app, "/api/v1/sessions", url.Values{"email": {email}, "password": {"WrongPass1"}})
	}
	login("Stuffed.Account@example.com") // spelling variants of one mailbox group together
	login("stuffed.account@example.com")
	login("someone.else@example.com")
	// Registration without consent is refused after the address parsed.
	postAuthForm(t, app, "/api/v1/users", url.Values{"email": {"register.refused@example.com"}, "password": {"StrongPass1"}, "confirm_password": {"StrongPass1"}})
	// A recovery attempt with a well-formed code for an unknown account.
	postAuthForm(t, app, "/api/v1/password-resets", url.Values{"email": {"stuffed.account@example.com"}, "recovery_code": {"OVUM-AAAA-BBBB-CCCC"}, "password": {"WrongPass1"}})

	text := out.String()
	for _, address := range []string{"stuffed.account", "someone.else", "register.refused", "example.com"} {
		if strings.Contains(strings.ToLower(text), address) {
			t.Fatalf("a log line carries the address fragment %q: %s", address, text)
		}
	}

	logins := auditLineRefs(text, "auth.login")
	if len(logins) != 3 {
		t.Fatalf("auth.login lines = %v, want 3", logins)
	}
	for _, ref := range logins {
		if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(ref) {
			t.Fatalf("account_ref %q is not 16 hex characters", ref)
		}
	}
	if logins[0] != logins[1] {
		t.Fatalf("two denials for one mailbox must share the reference: %v", logins)
	}
	if logins[2] == logins[0] {
		t.Fatalf("a different mailbox shares the reference: %v", logins)
	}
	want, err := security.AuditAccountRef([]byte(testAppSecretKey), "stuffed.account@example.com")
	if err != nil || logins[0] != want {
		t.Fatalf("account_ref = %q, want the keyed value %q (err %v)", logins[0], want, err)
	}

	recoveries := auditLineRefs(text, "auth.recovery_start")
	if len(recoveries) != 1 || recoveries[0] != want {
		t.Fatalf("recovery refs = %v, want the same account's %q", recoveries, want)
	}
	registers := auditLineRefs(text, "auth.register")
	if len(registers) != 1 || registers[0] == "" {
		t.Fatalf("register refs = %v, want one reference", registers)
	}
}

func TestAccountPseudonymStaysOffTheAlwaysOnLinesAndTheDisabledStream(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
	var out bytes.Buffer
	log.SetOutput(&out)
	postAuthForm(t, app, "/api/v1/sessions", url.Values{"email": {"stuffed.account@example.com"}, "password": {"WrongPass1"}})

	if strings.Contains(out.String(), "account_ref") || strings.Contains(out.String(), "security event:") {
		t.Fatalf("the disabled audit stream emitted %q", out.String())
	}
}
