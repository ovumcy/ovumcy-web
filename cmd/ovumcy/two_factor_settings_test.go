package main

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

func TestASVS_V6_5_5_AnUnusableTwoFactorSettingRefusesTheStart(t *testing.T) {
	for _, key := range []string{"TOTP_ACCEPT_NEXT_CODE", "REQUIRE_TOTP"} {
		for _, value := range []string{"ture", "enabled", "2"} {
			minimalRuntimeEnv(t)
			t.Setenv(key, value)
			if _, err := loadRuntimeConfig(time.UTC); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q: err = %v, want a refusal naming the key", key, value, err)
			}
			t.Setenv(key, "")
		}
	}

	minimalRuntimeEnv(t)
	off, err := loadRuntimeConfig(time.UTC)
	if err != nil || off.TOTPAcceptNextCode || off.RequireTOTP {
		t.Fatalf("unset: next=%t require=%t err=%v, want both off", off.TOTPAcceptNextCode, off.RequireTOTP, err)
	}
	t.Setenv("TOTP_ACCEPT_NEXT_CODE", "true")
	t.Setenv("REQUIRE_TOTP", "true")
	on, err := loadRuntimeConfig(time.UTC)
	if err != nil || !on.TOTPAcceptNextCode || !on.RequireTOTP {
		t.Fatalf("set: next=%t require=%t err=%v, want both on", on.TOTPAcceptNextCode, on.RequireTOTP, err)
	}
}

func TestASVS_V6_5_5_EachChangedTwoFactorSettingIsNamedAtBoot(t *testing.T) {
	if notices := twoFactorNotices(runtimeConfig{}); len(notices) != 0 {
		t.Fatalf("defaults must log nothing, got %q", notices)
	}
	widened := twoFactorNotices(runtimeConfig{TOTPAcceptNextCode: true})
	if len(widened) != 1 || !strings.HasPrefix(widened[0], "WARNING: TOTP_ACCEPT_NEXT_CODE=true") {
		t.Fatalf("widened window: %q", widened)
	}
	required := twoFactorNotices(runtimeConfig{RequireTOTP: true})
	if len(required) != 1 || !strings.Contains(required[0], "REQUIRE_TOTP=true") {
		t.Fatalf("requirement: %q", required)
	}

	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(previous)
	logStartup(runtimeConfig{Location: time.UTC, Port: "8080", TOTPAcceptNextCode: true, RequireTOTP: true})
	for _, notice := range []string{widened[0], required[0]} {
		if !strings.Contains(logged.String(), notice) {
			t.Errorf("the start does not print %q", notice)
		}
	}
}

const twoFactorTestPassword = "StrongPass1"

// twoFactorTestSession drives the shipped app, built through the constructor
// the binary uses, for one signed-in owner.
type twoFactorTestSession struct {
	t          *testing.T
	app        *fiber.App
	database   *gorm.DB
	user       models.User
	csrfToken  string
	csrfCookie string
	auth       string
}

func newTwoFactorTestSession(t *testing.T, acceptNext, require bool) *twoFactorTestSession {
	t.Helper()
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "ovumcy.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if sqlDB, err := database.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	i18nManager := newRateLimitTestI18nManager(t)
	dependencies := bootstrap.BuildDependencies(db.NewRepositories(database), []byte(rateLimitTestSecretKey), i18nManager, bootstrap.Options{
		AuthSessionEpoch: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		RegistrationMode: services.RegistrationModeOpen,
		LoginAttempts:    bootstrap.AttemptLimit{Max: 8, Window: 15 * time.Minute},
		RecoveryAttempts: bootstrap.AttemptLimit{Max: 8, Window: time.Hour},
		LogoutAttempts:   &bootstrap.AttemptLimit{},
	})
	config := runtimeConfig{
		SecretKey:          rateLimitTestHandlerSecretKey,
		Location:           time.UTC,
		DefaultLanguage:    "en",
		RememberMeTTLDays:  30,
		RateLimits:         uniformRateLimits(t, 100000, time.Hour),
		TOTPAcceptNextCode: acceptNext,
		RequireTOTP:        require,
	}
	handler, err := newHandlerFromConfig(config, i18nManager, dependencies)
	if err != nil {
		t.Fatalf("build the handler: %v", err)
	}
	session := &twoFactorTestSession{t: t, app: newFiberApp(config, handler), database: database}
	session.auth = loginOnProductionStack(t, session.app, database, "two-factor-settings@example.com")
	if err := database.Where("email = ?", "two-factor-settings@example.com").First(&session.user).Error; err != nil {
		t.Fatalf("load the owner: %v", err)
	}
	session.csrfToken, session.csrfCookie = issueCSRFFormCredentialsNamed(t, session.app, "ovumcy_csrf")
	return session
}

func (session *twoFactorTestSession) do(method, path string, form url.Values, cookies ...string) (*http.Response, string) {
	session.t.Helper()
	var body io.Reader
	if form != nil {
		form.Set("csrf_token", session.csrfToken)
		body = strings.NewReader(form.Encode())
	}
	request := httptest.NewRequest(method, path, body)
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	request.Header.Set("Cookie", strings.Join(append([]string{session.csrfCookie}, cookies...), "; "))
	response, err := session.app.Test(request, testConfigNoTimeout)
	if err != nil {
		session.t.Fatalf("%s %s: %v", method, path, err)
	}
	session.t.Cleanup(func() { _ = response.Body.Close() })
	return response, string(mustReadAll(session.t, response))
}

var (
	twoFactorSecretPattern  = regexp.MustCompile(`data-totp-manual-secret[^>]*>([A-Z2-7 ]+)<`)
	twoFactorBindingPattern = regexp.MustCompile(`name="day_form_account" value="([^"]+)"`)
)

func (session *twoFactorTestSession) setupPage() (secret, setupCookie, body string) {
	session.t.Helper()
	page, body := session.do(http.MethodGet, "/settings/2fa", nil, session.auth)
	match := twoFactorSecretPattern.FindStringSubmatch(body)
	cookie := testResponseCookie(page.Cookies(), "ovumcy_totp_setup")
	if match == nil || cookie == nil {
		session.t.Fatalf("setup page: %d, no secret or setup cookie", page.StatusCode)
	}
	return strings.ReplaceAll(match[1], " ", ""), cookie.Name + "=" + cookie.Value, body
}

func (session *twoFactorTestSession) stored() models.User {
	session.t.Helper()
	var user models.User
	if err := session.database.First(&user, session.user.ID).Error; err != nil {
		session.t.Fatalf("load the owner: %v", err)
	}
	return user
}

// codeAtStep is the code of the step offset steps from the current one. The
// caller has waited away from the step boundary.
func codeAtStep(t *testing.T, secret string, offset int) string {
	t.Helper()
	code, err := totp.GenerateCode(secret, time.Now().Add(time.Duration(offset)*30*time.Second))
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	return code
}

func waitAwayFromTheStepBoundary() {
	if into := time.Now().Unix() % 30; into > 20 {
		time.Sleep(time.Duration(30-into) * time.Second)
	}
}

// enroll submits the setup form with the code of the step offset steps from the
// current one and reports whether two-factor sign-in was turned on.
func (session *twoFactorTestSession) enroll(secret, setupCookie string, offset int, cookies ...string) (*http.Response, bool) {
	session.t.Helper()
	response, _ := session.do(http.MethodPut, "/api/v1/users/current/2fa",
		url.Values{"code": {codeAtStep(session.t, secret, offset)}, "password": {twoFactorTestPassword}},
		append([]string{session.auth, setupCookie}, cookies...)...)
	return response, session.stored().TOTPEnabled
}

func TestASVS_V6_5_5_TheShippedAppTakesTheNextStepOnlyWithTheSetting(t *testing.T) {
	for name, acceptNext := range map[string]bool{"default": false, "TOTP_ACCEPT_NEXT_CODE": true} {
		t.Run(name, func(t *testing.T) {
			session := newTwoFactorTestSession(t, acceptNext, false)
			secret, setupCookie, _ := session.setupPage()

			waitAwayFromTheStepBoundary()
			_, enabled := session.enroll(secret, setupCookie, 1)
			if enabled != acceptNext {
				t.Fatalf("enrollment with the next step's code: enabled = %t, want %t", enabled, acceptNext)
			}
			if !enabled {
				if _, enabled = session.enroll(secret, setupCookie, 0); !enabled {
					t.Fatal("control: the current step's code did not enroll")
				}
			}

			// Enrollment claimed a step; clear it so the challenge is judged by
			// the window alone.
			if err := session.database.Model(&models.User{}).Where("id = ?", session.user.ID).Update("totp_last_used_step", 0).Error; err != nil {
				t.Fatalf("clear the claimed step: %v", err)
			}
			password, _ := session.do(http.MethodPost, "/api/v1/sessions",
				url.Values{"email": {session.user.Email}, "password": {twoFactorTestPassword}})
			pending := testResponseCookie(password.Cookies(), "ovumcy_totp_pending")
			if pending == nil {
				t.Fatalf("password step: %d, no pending cookie", password.StatusCode)
			}
			challenge := func(offset int) bool {
				response, _ := session.do(http.MethodPost, "/api/v1/sessions/2fa-challenge",
					url.Values{"code": {codeAtStep(t, secret, offset)}}, pending.Name+"="+pending.Value)
				auth := testResponseCookie(response.Cookies(), "ovumcy_auth")
				return auth != nil && auth.Value != ""
			}

			waitAwayFromTheStepBoundary()
			if got := challenge(1); got != acceptNext {
				t.Fatalf("sign-in with the next step's code: session = %t, want %t", got, acceptNext)
			}
			if !acceptNext && !challenge(0) {
				t.Fatal("control: the current step's code did not sign in")
			}
		})
	}
}

func TestASVS_V6_3_3_TheShippedAppHoldsAnAccountOnlyWithTheSetting(t *testing.T) {
	for name, require := range map[string]bool{"default": false, "REQUIRE_TOTP": true} {
		t.Run(name, func(t *testing.T) {
			session := newTwoFactorTestSession(t, false, require)
			response, _ := session.do(http.MethodGet, "/dashboard", nil, session.auth)
			wantStatus, wantLocation := http.StatusOK, ""
			if require {
				wantStatus, wantLocation = http.StatusSeeOther, "/settings/2fa"
			}
			if location := response.Header.Get("Location"); response.StatusCode != wantStatus || location != wantLocation {
				t.Fatalf("GET /dashboard: %d to %q, want %d to %q", response.StatusCode, location, wantStatus, wantLocation)
			}
		})
	}
}

// Finishing setup re-issues the session, which writes the language cookie back
// from the account, so a language chosen on the setup page has to be stored.
func TestASVS_V6_3_3_ALanguageChosenOnTheSetupPageSurvivesSetup(t *testing.T) {
	session := newTwoFactorTestSession(t, false, true)
	if err := session.database.Model(&models.User{}).Where("id = ?", session.user.ID).Update("interface_language", "en").Error; err != nil {
		t.Fatalf("store a language: %v", err)
	}
	secret, setupCookie, body := session.setupPage()
	binding := twoFactorBindingPattern.FindStringSubmatch(body)
	if binding == nil {
		t.Fatal("the setup page's language switcher carries no account binding")
	}

	switched, _ := session.do(http.MethodPost, "/lang",
		url.Values{"lang": {"de"}, "next": {"/settings/2fa"}, "day_form_account": {binding[1]}}, session.auth)
	if cookie := testResponseCookie(switched.Cookies(), "ovumcy_lang"); cookie == nil || cookie.Value != "de" {
		t.Fatalf("switch: %d, language cookie not set", switched.StatusCode)
	}

	enrolled, enabled := session.enroll(secret, setupCookie, 0, "ovumcy_lang=de")
	if !enabled {
		t.Fatalf("enable: %d", enrolled.StatusCode)
	}
	if cookie := testResponseCookie(enrolled.Cookies(), "ovumcy_lang"); cookie == nil || cookie.Value != "de" {
		t.Fatalf("finishing setup reverted the language cookie: %v", cookie)
	}
	if got := session.stored().InterfaceLanguage; got != "de" {
		t.Fatalf("stored language = %q, want de", got)
	}
}
