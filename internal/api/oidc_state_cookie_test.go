package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// ASVS V10.1.2: state, nonce and PKCE verifier are long, random and made anew
// for every sign-in. That an answer is bound to the browser that started is held
// by TestOIDCCallbackRefusesAStateCookiePlantedFromAnotherBrowser.
func TestASVS_V10_1_2_EverySignInStartsWithFreshSecrets(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for range 200 {
		state, err := newOIDCAuthState(time.Now().UTC())
		if err != nil {
			t.Fatalf("newOIDCAuthState() error: %v", err)
		}
		// 32 symbols of 62 carry 190 bits; RFC 7636 asks a verifier for 43 to 128.
		if len(state.State) != 32 || len(state.Nonce) != 32 || len(state.CodeVerifier) < 43 || len(state.CodeVerifier) > 128 {
			t.Fatalf("state %d, nonce %d and verifier %d characters long, want 32, 32 and 43 to 128",
				len(state.State), len(state.Nonce), len(state.CodeVerifier))
		}
		for _, secret := range []string{state.State, state.Nonce, state.CodeVerifier} {
			if seen[secret] {
				t.Fatal("a sign-in reused a secret of its own or of an earlier sign-in")
			}
			seen[secret] = true
		}
	}

	// The start route makes a new set for every sign-in too.
	stub := newStubOIDCWorkflowService(true)
	stub.authURL = "https://id.example.com/authorize"
	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{cookieSecure: true, oidcService: stub})
	for range 2 {
		stub.lastStartState, stub.lastStartVerifier = "", ""
		response := mustAppResponse(t, app, newOwnPageSSOStart(http.MethodGet))
		_ = response.Body.Close()
		for _, secret := range []string{stub.lastStartState, stub.lastStartVerifier} {
			if secret == "" || seen[secret] {
				t.Fatalf("the start sent no secret (%t) or one of an earlier sign-in", secret == "")
			}
			seen[secret] = true
		}
	}
}

func TestPeekOIDCStateCookieRejectsExpiredPayload(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		secretKey:    []byte("0123456789abcdef0123456789abcdef"),
		cookieSecure: true,
	}
	codec, err := newSecureCookieCodec(handler.secretKey)
	if err != nil {
		t.Fatalf("newSecureCookieCodec() error: %v", err)
	}

	payload, err := json.Marshal(oidcAuthState{
		State:        "state-value",
		Nonce:        "nonce-value",
		CodeVerifier: "verifier-value",
		ExpiresAt:    time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("marshal state payload: %v", err)
	}
	sealed, err := codec.seal(oidcStateCookieName, payload)
	if err != nil {
		t.Fatalf("seal state payload: %v", err)
	}

	app := fiber.New()
	app.Get(security.OIDCCallbackPath, func(c fiber.Ctx) error {
		state := handler.peekOIDCStateCookie(c)
		if state.State != "" || state.Nonce != "" || state.CodeVerifier != "" {
			t.Fatalf("expected expired OIDC state cookie to be rejected, got %+v", state)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	request := httptest.NewRequest("GET", security.OIDCCallbackPath, nil)
	request.Header.Set("Cookie", secureWireName(t, oidcStateCookieName)+"="+sealed)
	response, testErr := app.Test(request, testConfigNoTimeout)
	if testErr != nil {
		t.Fatalf("request failed: %v", testErr)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != fiber.StatusNoContent {
		t.Fatalf("expected status 204, got %d", response.StatusCode)
	}
}

func TestOIDCStateCookieRoundTripPreservesPayload(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		secretKey:    []byte("0123456789abcdef0123456789abcdef"),
		cookieSecure: true,
	}
	state, err := newOIDCAuthState(time.Now().UTC())
	if err != nil {
		t.Fatalf("new oidc auth state: %v", err)
	}

	app := fiber.New()
	app.Get("/seal", func(c fiber.Ctx) error {
		if err := handler.setOIDCStateCookie(c, state); err != nil {
			t.Fatalf("set oidc state cookie: %v", err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Get(security.OIDCCallbackPath, func(c fiber.Ctx) error {
		recovered := handler.peekOIDCStateCookie(c)
		if recovered.State != state.State || recovered.Nonce != state.Nonce || recovered.CodeVerifier != state.CodeVerifier {
			t.Fatalf("expected oidc state to round-trip, got %+v", recovered)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	sealResponse, err := app.Test(httptest.NewRequest("GET", "/seal", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("seal request: %v", err)
	}
	defer func() { _ = sealResponse.Body.Close() }()

	cookieValue := responseCookieValue(sealResponse.Cookies(), secureWireName(t, oidcStateCookieName))
	if cookieValue == "" {
		t.Fatal("expected sealed oidc state cookie in response")
	}

	binderValue := responseCookieValue(sealResponse.Cookies(), secureWireName(t, oidcBinderCookieName))
	if binderValue == "" {
		t.Fatal("expected the binder cookie in the sealing response")
	}

	openRequest := httptest.NewRequest("GET", security.OIDCCallbackPath, nil)
	openRequest.Header.Set("Cookie", secureWireName(t, oidcStateCookieName)+"="+cookieValue+"; "+secureWireName(t, oidcBinderCookieName)+"="+binderValue)
	openResponse, err := app.Test(openRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("open request: %v", err)
	}
	defer func() { _ = openResponse.Body.Close() }()
}

func TestOIDCStateCookieRejectsForeignKey(t *testing.T) {
	t.Parallel()

	sealingHandler := &Handler{
		secretKey:    []byte("0123456789abcdef0123456789abcdef"),
		cookieSecure: true,
	}
	openingHandler := &Handler{
		secretKey:    []byte("ffffffffffffffffffffffffffffffff"),
		cookieSecure: true,
	}
	state, err := newOIDCAuthState(time.Now().UTC())
	if err != nil {
		t.Fatalf("new oidc auth state: %v", err)
	}

	sealingApp := fiber.New()
	sealingApp.Get("/seal", func(c fiber.Ctx) error {
		if err := sealingHandler.setOIDCStateCookie(c, state); err != nil {
			t.Fatalf("seal: %v", err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	openingApp := fiber.New()
	openingApp.Get(security.OIDCCallbackPath, func(c fiber.Ctx) error {
		recovered := openingHandler.peekOIDCStateCookie(c)
		if recovered.State != "" || recovered.Nonce != "" || recovered.CodeVerifier != "" {
			t.Fatalf("expected rotated-key handler to reject sealed state cookie, got %+v", recovered)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	sealResponse, err := sealingApp.Test(httptest.NewRequest("GET", "/seal", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("seal request: %v", err)
	}
	defer func() { _ = sealResponse.Body.Close() }()

	cookieValue := responseCookieValue(sealResponse.Cookies(), secureWireName(t, oidcStateCookieName))
	if cookieValue == "" {
		t.Fatal("expected sealed oidc state cookie in response")
	}

	openRequest := httptest.NewRequest("GET", security.OIDCCallbackPath, nil)
	openRequest.Header.Set("Cookie", secureWireName(t, oidcStateCookieName)+"="+cookieValue)
	openResponse, err := openingApp.Test(openRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("open request: %v", err)
	}
	defer func() { _ = openResponse.Body.Close() }()
}

func TestOIDCStateCookieRejectsTamperedByte(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		secretKey:    []byte("0123456789abcdef0123456789abcdef"),
		cookieSecure: true,
	}
	state, err := newOIDCAuthState(time.Now().UTC())
	if err != nil {
		t.Fatalf("new oidc auth state: %v", err)
	}

	app := fiber.New()
	app.Get("/seal", func(c fiber.Ctx) error {
		if err := handler.setOIDCStateCookie(c, state); err != nil {
			t.Fatalf("seal: %v", err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Get(security.OIDCCallbackPath, func(c fiber.Ctx) error {
		recovered := handler.peekOIDCStateCookie(c)
		if recovered.State != "" || recovered.Nonce != "" || recovered.CodeVerifier != "" {
			t.Fatalf("expected tampered oidc state cookie to be rejected, got %+v", recovered)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	sealResponse, err := app.Test(httptest.NewRequest("GET", "/seal", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("seal request: %v", err)
	}
	defer func() { _ = sealResponse.Body.Close() }()

	cookieValue := responseCookieValue(sealResponse.Cookies(), secureWireName(t, oidcStateCookieName))
	if cookieValue == "" {
		t.Fatal("expected sealed oidc state cookie in response")
	}

	tampered := flipLastBaseEncodedByte(t, cookieValue)
	openRequest := httptest.NewRequest("GET", security.OIDCCallbackPath, nil)
	openRequest.Header.Set("Cookie", secureWireName(t, oidcStateCookieName)+"="+tampered)
	openResponse, err := app.Test(openRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("open tampered request: %v", err)
	}
	defer func() { _ = openResponse.Body.Close() }()
}
