package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestPickupRegisterValidExchangesPickupForAuthAndRecoveryCookies(t *testing.T) {
	app, _ := newOnboardingTestApp(t)
	email := "pickup-valid@example.com"

	registerResponse := mustAppResponse(t, app, registerRequest(email))
	assertStatusCode(t, registerResponse, http.StatusSeeOther)
	pickup := responseCookieValue(registerResponse.Cookies(), registerPickupCookieName)
	if pickup == "" {
		t.Fatalf("expected pickup cookie after register")
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)

	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)
	if location := pickupResponse.Header.Get("Location"); location != "/register" {
		t.Fatalf("expected pickup success redirect to /register, got %q", location)
	}

	if cookie := responseCookieValue(pickupResponse.Cookies(), authCookieName); cookie == "" {
		t.Fatal("expected auth cookie after pickup")
	}
	if cookie := responseCookieValue(pickupResponse.Cookies(), recoveryCodeCookieName); cookie == "" {
		t.Fatal("expected recovery cookie after pickup")
	}
	cleared := responseCookie(pickupResponse.Cookies(), registerPickupCookieName)
	if cleared == nil {
		t.Fatal("expected pickup cookie to be cleared after consumption")
	}
	if cleared.Value != "" {
		t.Fatalf("expected cleared pickup cookie value, got %q", cleared.Value)
	}
}

func TestPickupRegisterDuplicateEmailDecoyRedirectsToLogin(t *testing.T) {
	app, _ := newOnboardingTestApp(t)
	email := "pickup-decoy@example.com"

	// Seed: a real user with this email so the second register-attempt collides.
	if seed := mustAppResponse(t, app, registerRequest(email)); seed.StatusCode != http.StatusSeeOther {
		t.Fatalf("seed register failed: status %d", seed.StatusCode)
	}

	// Attacker probes with the same email; collision branch emits a decoy pickup.
	decoyResponse := mustAppResponse(t, app, registerRequest(email))
	assertStatusCode(t, decoyResponse, http.StatusSeeOther)
	decoyPickup := responseCookieValue(decoyResponse.Cookies(), registerPickupCookieName)
	if decoyPickup == "" {
		t.Fatal("expected decoy pickup cookie for duplicate email")
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+decoyPickup)
	// This request models the browser's own top-level navigation back to
	// /register/welcome, following the redirect POST /api/v1/users just sent
	// it — a stated same-origin Sec-Fetch-Site, which is the one case
	// setFlashCookieForRequestOrigin (flash.go, WEB-40 round 3) sends to the
	// page slot rather than the CSRF-exempt one. Without this header the
	// request is indistinguishable from one with no first-party proof at all,
	// and PickupRegister's redirectToPostRegisterSignin now writes the exempt
	// slot for that shape instead (TestRegisterPickupMissingWithMissingFetchMetadataDoesNotClobberAPendingPageFlash).
	sameOriginNavigation.applyTo(pickupRequest)

	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)
	if location := pickupResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected decoy pickup to redirect to /login, got %q", location)
	}

	if cookie := responseCookieValue(pickupResponse.Cookies(), authCookieName); cookie != "" {
		t.Fatalf("expected no auth cookie after decoy pickup; got %q", cookie)
	}
	if cookie := responseCookieValue(pickupResponse.Cookies(), recoveryCodeCookieName); cookie != "" {
		t.Fatalf("expected no recovery cookie after decoy pickup; got %q", cookie)
	}
	if flash := responseCookieValue(pickupResponse.Cookies(), flashCookieName); flash == "" {
		t.Fatal("expected neutral flash cookie after decoy pickup")
	}
}

// An account that enrolled TOTP inside the pickup window signs in with its
// second factor: the pickup, which proves neither factor, mints nothing.
func TestPickupRegisterRefusesAnAccountThatEnrolledASecondFactor(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	email := "pickup-totp@example.com"

	registerResponse := mustAppResponse(t, app, registerRequest(email))
	assertStatusCode(t, registerResponse, http.StatusSeeOther)
	pickup := responseCookieValue(registerResponse.Cookies(), registerPickupCookieName)
	if pickup == "" {
		t.Fatal("expected pickup cookie after register")
	}
	if err := database.Exec(`UPDATE users SET totp_enabled = ? WHERE email = ?`, true, email).Error; err != nil {
		t.Fatalf("enable totp: %v", err)
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)
	if location := pickupResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected /login for an account with a second factor, got %q", location)
	}
	if cookie := responseCookieValue(pickupResponse.Cookies(), authCookieName); cookie != "" {
		t.Fatal("the pickup minted a session for an account with a second factor")
	}
	if cookie := responseCookieValue(pickupResponse.Cookies(), recoveryCodeCookieName); cookie != "" {
		t.Fatal("the pickup revealed a recovery code for an account with a second factor")
	}
}

// A pickup is bound to the account's session version at issue: a password
// change, sign-out-everywhere, clear-data or TOTP enable inside the window
// bumps it, and the cookie captured before that mints nothing. The second
// factor flag stays off here, so only the version bind can refuse.
func TestPickupRegisterRefusesAGrantIssuedBeforeASessionVersionBump(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	email := "pickup-version@example.com"

	registerResponse := mustAppResponse(t, app, registerRequest(email))
	assertStatusCode(t, registerResponse, http.StatusSeeOther)
	pickup := responseCookieValue(registerResponse.Cookies(), registerPickupCookieName)
	if pickup == "" {
		t.Fatal("expected pickup cookie after register")
	}
	if err := database.Exec(`UPDATE users SET auth_session_version = auth_session_version + 1 WHERE email = ?`, email).Error; err != nil {
		t.Fatalf("bump auth_session_version: %v", err)
	}

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)
	if location := pickupResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected /login for a grant older than the account's session version, got %q", location)
	}
	if cookie := responseCookieValue(pickupResponse.Cookies(), authCookieName); cookie != "" {
		t.Fatal("the pickup minted a session for a grant older than the account's session version")
	}
	if cookie := responseCookieValue(pickupResponse.Cookies(), recoveryCodeCookieName); cookie != "" {
		t.Fatal("the pickup revealed a recovery code for a grant older than the account's session version")
	}
}

// The same bind, reached through the real flows that bump the session version
// between register and pickup instead of a raw column write: each flow runs
// against the registered account over HTTP, and the pickup captured before it
// mints nothing. The control flow (a settings write that leaves the version
// alone) shows the pickup still mints, so the refusals are the bump's.
func TestPickupRegisterRefusesAGrantIssuedBeforeARealSessionVersionBump(t *testing.T) {
	const password = "StrongPass1"
	formRequest := func(method, target string, form url.Values, cookies ...string) *http.Request {
		request := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", joinCookieHeader(cookies...))
		return request
	}
	cases := []struct {
		name       string
		bumps      bool
		wantStatus int
		flow       func(t *testing.T, app *fiber.App, user models.User, authCookie string) *http.Request
	}{
		{
			name: "totp enable", bumps: true, wantStatus: http.StatusOK,
			flow: func(t *testing.T, app *fiber.App, user models.User, authCookie string) *http.Request {
				setupCookie, secret := enrollmentSecretFixture(t, settingsSecurityTestContext{app: app, user: user})
				return formRequest(http.MethodPut, "/api/v1/users/current/2fa",
					url.Values{"password": {password}, "code": {currentTOTPCode(t, secret)}}, authCookie, setupCookie)
			},
		},
		{
			name: "sign out everywhere", bumps: true, wantStatus: http.StatusOK,
			flow: func(t *testing.T, app *fiber.App, user models.User, authCookie string) *http.Request {
				return formRequest(http.MethodDelete, "/api/v1/sessions/current", url.Values{}, authCookie)
			},
		},
		{
			name: "password change", bumps: true, wantStatus: http.StatusOK,
			flow: func(t *testing.T, app *fiber.App, user models.User, authCookie string) *http.Request {
				return formRequest(http.MethodPut, "/api/v1/users/current/password", url.Values{
					"current_password": {password}, "new_password": {"EvenStronger2"}, "confirm_password": {"EvenStronger2"},
				}, authCookie)
			},
		},
		{
			name: "clear data", bumps: true, wantStatus: http.StatusOK,
			flow: func(t *testing.T, app *fiber.App, user models.User, authCookie string) *http.Request {
				return formRequest(http.MethodPost, "/api/v1/users/current/data-wipe", url.Values{"password": {password}}, authCookie)
			},
		},
		{
			name: "profile edit leaves the version alone", bumps: false, wantStatus: http.StatusOK,
			flow: func(t *testing.T, app *fiber.App, user models.User, authCookie string) *http.Request {
				return formRequest(http.MethodPatch, "/api/v1/users/current/profile", url.Values{"display_name": {"Pickup"}}, authCookie)
			},
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, database := newOnboardingTestApp(t)
			email := fmt.Sprintf("pickup-real-flow-%d@example.com", i)

			registerResponse := mustAppResponse(t, app, registerRequest(email))
			assertStatusCode(t, registerResponse, http.StatusSeeOther)
			pickup := responseCookieValue(registerResponse.Cookies(), registerPickupCookieName)
			if pickup == "" {
				t.Fatal("expected pickup cookie after register")
			}
			var user models.User
			if err := database.Where("email = ?", email).First(&user).Error; err != nil {
				t.Fatalf("load registered user: %v", err)
			}
			// Settings writes answer 403 until onboarding is done; marking it done
			// leaves auth_session_version where register put it.
			if err := database.Model(&user).Update("onboarding_completed", true).Error; err != nil {
				t.Fatalf("complete onboarding: %v", err)
			}
			authCookie := loginAndExtractAuthCookie(t, app, email, password)
			versionBefore := user.AuthSessionVersion

			flowResponse := mustAppResponse(t, app, tc.flow(t, app, user, authCookie))
			if flowResponse.StatusCode != tc.wantStatus {
				body, _ := io.ReadAll(flowResponse.Body)
				t.Fatalf("flow status = %d, want %d (body %s)", flowResponse.StatusCode, tc.wantStatus, body)
			}
			if err := database.First(&user, user.ID).Error; err != nil {
				t.Fatalf("reload user: %v", err)
			}
			if bumped := user.AuthSessionVersion != versionBefore; bumped != tc.bumps {
				t.Fatalf("flow left auth_session_version %d -> %d, bump expected = %v", versionBefore, user.AuthSessionVersion, tc.bumps)
			}

			pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
			pickupRequest.Header.Set("Accept-Language", "en")
			pickupRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
			pickupResponse := mustAppResponse(t, app, pickupRequest)
			assertStatusCode(t, pickupResponse, http.StatusSeeOther)
			wantLocation, wantCookies := "/login", false
			if !tc.bumps {
				wantLocation, wantCookies = "/register", true
			}
			if location := pickupResponse.Header.Get("Location"); location != wantLocation {
				t.Fatalf("pickup redirected to %q, want %q", location, wantLocation)
			}
			if got := responseCookieValue(pickupResponse.Cookies(), authCookieName) != ""; got != wantCookies {
				t.Fatalf("pickup minted an auth cookie = %v, want %v", got, wantCookies)
			}
			if got := responseCookieValue(pickupResponse.Cookies(), recoveryCodeCookieName) != ""; got != wantCookies {
				t.Fatalf("pickup revealed a recovery cookie = %v, want %v", got, wantCookies)
			}
		})
	}
}

func TestPickupRegisterMissingCookieRedirectsToLogin(t *testing.T) {
	app, _ := newOnboardingTestApp(t)

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")

	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)
	if location := pickupResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected /login redirect when pickup cookie absent, got %q", location)
	}
}

func TestPickupRegisterReplayedCookieRedirectsToLogin(t *testing.T) {
	app, _ := newOnboardingTestApp(t)
	email := "pickup-replay@example.com"

	registerResponse := mustAppResponse(t, app, registerRequest(email))
	assertStatusCode(t, registerResponse, http.StatusSeeOther)
	pickup := responseCookieValue(registerResponse.Cookies(), registerPickupCookieName)
	if pickup == "" {
		t.Fatalf("expected pickup cookie after register")
	}

	firstUseRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	firstUseRequest.Header.Set("Accept-Language", "en")
	firstUseRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	firstUseResponse := mustAppResponse(t, app, firstUseRequest)
	if location := firstUseResponse.Header.Get("Location"); location != "/register" {
		t.Fatalf("expected first pickup use to succeed; got Location=%q status=%d", location, firstUseResponse.StatusCode)
	}

	// Replay: same pickup value submitted again must be rejected. The nonce
	// inside the sealed cookie maps to a server-side register_pickup_tokens
	// row that the first /register/welcome call atomically marked consumed,
	// so the second consume returns "not found / already used" and we fall
	// through to the same neutral /login redirect as a stale or decoy
	// pickup. This is the runtime contract that closes Finding #3
	// (register-pickup replay window).
	replayRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	replayRequest.Header.Set("Accept-Language", "en")
	replayRequest.Header.Set("Cookie", registerPickupCookieName+"="+pickup)
	replayResponse := mustAppResponse(t, app, replayRequest)
	if location := replayResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected replay to redirect to /login, got %q", location)
	}
	if cookie := responseCookieValue(replayResponse.Cookies(), authCookieName); cookie != "" {
		t.Fatalf("replay must not mint a second auth cookie; got %q", cookie)
	}
	if cookie := responseCookieValue(replayResponse.Cookies(), recoveryCodeCookieName); cookie != "" {
		t.Fatalf("replay must not mint a recovery-code cookie; got %q", cookie)
	}
}

func TestPickupRegisterTamperedCookieRedirectsToLogin(t *testing.T) {
	app, _ := newOnboardingTestApp(t)

	pickupRequest := httptest.NewRequest(http.MethodGet, "/register/welcome", nil)
	pickupRequest.Header.Set("Accept-Language", "en")
	pickupRequest.Header.Set("Cookie", registerPickupCookieName+"=v2.tampered-garbage")
	// Same reasoning as the decoy-email case above: a stated same-origin
	// Sec-Fetch-Site is what sends this refusal to the page slot rather than
	// the CSRF-exempt one (flash.go's setFlashCookieForRequestOrigin, WEB-40
	// round 3).
	sameOriginNavigation.applyTo(pickupRequest)

	pickupResponse := mustAppResponse(t, app, pickupRequest)
	assertStatusCode(t, pickupResponse, http.StatusSeeOther)
	if location := pickupResponse.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected tampered pickup to redirect to /login, got %q", location)
	}
	if flash := responseCookieValue(pickupResponse.Cookies(), flashCookieName); flash == "" {
		t.Fatal("expected neutral flash cookie after tampered pickup")
	}
}
