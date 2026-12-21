package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// This file hardens the register-pickup and recovery-code page cookie helpers
// (register_pickup_cookie.go, recovery_code_page_cookie.go) and the recovery-code
// render helpers (handlers_auth_session_helpers.go) against surviving mutants
// from gremlins baseline run 28758365493.

const recoveryCookieMutationSecret = "0123456789abcdef0123456789abcdef"

// TestEncodePickupExpiryHexAcceptsUnixEpoch pins the lower boundary of
// encodePickupExpiryHex's `if nanos < 0` guard (register_pickup_cookie.go L116).
// The CONDITIONALS_BOUNDARY mutant widens it to `<= 0`, which would reject an
// expiry that lands exactly on the unix epoch (nanos == 0) even though 0 is a
// valid, representable timestamp. The epoch is the only value that separates the
// two predicates.
func TestEncodePickupExpiryHexAcceptsUnixEpoch(t *testing.T) {
	t.Parallel()

	encoded, err := encodePickupExpiryHex(time.Unix(0, 0).UTC())
	if err != nil {
		t.Fatalf("encodePickupExpiryHex(epoch) must succeed for nanos == 0, got error: %v", err)
	}
	if encoded != "0000000000000000" {
		t.Fatalf("encodePickupExpiryHex(epoch) = %q, want the zero-padded hex of 0", encoded)
	}
}

// TestDecodePickupExpiryAcceptsUnixEpoch pins the matching boundary on the
// decode side (register_pickup_cookie.go L134). `if nanos < 0` widened to
// `<= 0` would reject the encoded epoch ("0000000000000000") that
// encodePickupExpiryHex legitimately produces, breaking the encode/decode
// symmetry at the boundary value.
func TestDecodePickupExpiryAcceptsUnixEpoch(t *testing.T) {
	t.Parallel()

	decoded, err := decodePickupExpiry("0000000000000000")
	if err != nil {
		t.Fatalf("decodePickupExpiry(epoch hex) must succeed for nanos == 0, got error: %v", err)
	}
	if !decoded.Equal(time.Unix(0, 0).UTC()) {
		t.Fatalf("decodePickupExpiry(epoch hex) = %s, want the unix epoch", decoded)
	}
}

// TestRecoveryCodeIssuanceCookieCarriesFutureExpiry pins the recovery-code
// cookie lifetime (recovery_code_page_cookie.go L13, `20 * time.Minute`). The
// ARITHMETIC_BASE mutant rewrites `*` to `/`, collapsing the const to 0, so the
// cookie would be written with an Expires at (or before) now and the browser
// would drop it immediately — the user could never read their recovery code.
// Asserting the Set-Cookie expiry is comfortably in the future fails under the
// collapsed TTL.
func TestRecoveryCodeIssuanceCookieCarriesFutureExpiry(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		secretKey:    []byte(recoveryCookieMutationSecret),
		cookieSecure: true,
	}

	app := fiber.New()
	app.Get("/seal", func(c fiber.Ctx) error {
		if err := handler.setRecoveryCodeIssuanceCookie(c, 42, "OVUM-EXPIRY-CODE0", "/dashboard", recoveryCodeSurfaceDedicated); err != nil {
			t.Fatalf("seal recovery cookie: %v", err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	before := time.Now()
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/seal", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("seal request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	cookie := responseCookie(response.Cookies(), secureWireName(t, recoveryCodeCookieName))
	if cookie == nil {
		t.Fatal("expected a recovery-code Set-Cookie in the response")
	}
	if cookie.Expires.IsZero() {
		t.Fatal("recovery-code cookie must carry an explicit expiry, not a session cookie")
	}
	// A live 20-minute TTL lands well beyond a couple of minutes from now; a
	// collapsed (zero) TTL lands at ~before, i.e. already in the past by the
	// time the browser sees it.
	if !cookie.Expires.After(before.Add(2 * time.Minute)) {
		t.Fatalf("recovery-code cookie expiry %s is not meaningfully in the future (issued around %s); TTL collapsed", cookie.Expires, before)
	}
}

// TestRecoveryCodeDisplayStateRejectsForeignUserID pins the ownership-scoping
// guard in readRecoveryCodeDisplayState, which delegates to
// sealedPayloadBelongsToSession (sealed_cookie_transport.go). A
// CONDITIONALS_NEGATION mutant on the final `payload.UserID == sessionUserID`
// comparison inverts the match, so the guard never clears the cookie and one
// owner's recovery code renders for a different authenticated owner. Sealing for
// owner A and reading as owner B must yield the empty fallback. The zero-id
// operands of that predicate are pinned separately by
// TestRecoveryCodeCookieRefusesUnattributedOwner.
//
// This also pins handlers_auth_session_helpers.go (`if user != nil { userID =
// user.ID }`): the render helper stamps the issuing owner's id into the cookie
// via that branch. If it is skipped, the id stays 0 and the sealer refuses the
// payload outright — so no cookie is issued at all rather than an unattributed
// one. The render-driven variant below exercises that path end to end.
func TestRecoveryCodeDisplayStateRejectsForeignUserID(t *testing.T) {
	t.Parallel()

	const ownerA = uint(101)
	const ownerB = uint(202)

	handler := &Handler{
		secretKey:    []byte(recoveryCookieMutationSecret),
		cookieSecure: true,
	}

	app := fiber.New()
	app.Get("/seal", func(c fiber.Ctx) error {
		if err := handler.setRecoveryCodeIssuanceCookie(c, ownerA, "OVUM-SCOPE-CODE00", "/dashboard", recoveryCodeSurfaceDedicated); err != nil {
			t.Fatalf("seal recovery cookie for owner A: %v", err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Get("/open", func(c fiber.Ctx) error {
		// Owner B reads the cookie owner A was issued.
		state := handler.readRecoveryCodeDisplayState(c, ownerB, "/dashboard")
		if state.RecoveryCode != "" {
			t.Fatalf("owner B must not see owner A's recovery code; got %q", state.RecoveryCode)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	sealResponse, err := app.Test(httptest.NewRequest(http.MethodGet, "/seal", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("seal request: %v", err)
	}
	defer func() { _ = sealResponse.Body.Close() }()

	cookieValue := responseCookieValue(sealResponse.Cookies(), secureWireName(t, recoveryCodeCookieName))
	if cookieValue == "" {
		t.Fatal("expected sealed recovery cookie for owner A in response")
	}

	openRequest := httptest.NewRequest(http.MethodGet, "/open", nil)
	openRequest.Header.Set("Cookie", secureWireName(t, recoveryCodeCookieName)+"="+cookieValue)
	openResponse, err := app.Test(openRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("open request: %v", err)
	}
	defer func() { _ = openResponse.Body.Close() }()
	// Prove the /open handler ran to completion: its cross-owner rejection lives
	// in a t.Fatalf inside the handler, so without asserting the response status a
	// future early-return would let this test pass vacuously.
	if openResponse.StatusCode != http.StatusNoContent {
		t.Fatalf("expected /open to reach 204, got %d; the in-handler cross-owner assertion may have been skipped", openResponse.StatusCode)
	}
}

// TestRecoveryCodeDeliveryStampsIssuingUser drives the delivery hook a
// recovery-code rotation seals its reveal through (newRecoveryCodeDelivery)
// and asserts the two things it decides about the reveal:
//
//   - the continue path is computed from the ROTATED user it is handed: a
//     not-yet-onboarded owner continues to /onboarding rather than the
//     /dashboard default, as services.PostLoginRedirectPath answers for her;
//   - the issuing owner's id is stamped into the sealed reveal, so reading it
//     back as that owner recovers the code and reading it as another does not.
func TestRecoveryCodeDeliveryStampsIssuingUser(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		secretKey:    []byte(recoveryCookieMutationSecret),
		cookieSecure: true,
		location:     time.UTC,
		authService:  authServiceUnderTestEpoch(),
	}

	const issuingOwner = uint(303)
	const foreignOwner = uint(404)
	// A not-yet-onboarded owner: PostLoginRedirectPath -> /onboarding.
	pendingOwner := &models.User{
		ID:                  issuingOwner,
		Email:               "recovery-render-onboarding@example.com",
		PasswordHash:        "test-hash",
		LocalAuthEnabled:    true,
		Role:                models.RoleOwner,
		OnboardingCompleted: false,
		CreatedAt:           time.Now().UTC(),
	}

	app := fiber.New()
	app.Get("/render", func(c fiber.Ctx) error {
		deliver, delivery := handler.newRecoveryCodeDelivery(false, services.PostLoginRedirectPath, recoveryCodeSurfaceDedicated)
		delivery.registering(c.Context())
		if err := deliver(pendingOwner, "OVUM-RENDER-CODE0"); err != nil {
			t.Fatalf("deliver: %v", err)
		}
		handler.writeSealed(c, delivery.reveal)
		return c.SendStatus(fiber.StatusOK)
	})
	app.Get("/open", func(c fiber.Ctx) error {
		// Read as the issuing owner: recovers the code, and reflects the
		// onboarding continue target chosen when the reveal was sealed.
		state := handler.readRecoveryCodeDisplayState(c, issuingOwner, "/dashboard")
		if state.RecoveryCode != "OVUM-RENDER-CODE0" {
			t.Fatalf("issuing owner must recover the rendered code, got %q", state.RecoveryCode)
		}
		if state.ContinueTarget != recoveryCodeContinueTargetOnboarding {
			t.Fatalf("expected onboarding continue target from PostLoginRedirectPath(pending owner), got %q", state.ContinueTarget)
		}
		if state.ContinuePath != "/onboarding" {
			t.Fatalf("expected /onboarding continue path, got %q", state.ContinuePath)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Get("/open-foreign", func(c fiber.Ctx) error {
		// A different owner must NOT recover the code the delivery stamped with
		// the issuing owner's id.
		state := handler.readRecoveryCodeDisplayState(c, foreignOwner, "/dashboard")
		if state.RecoveryCode != "" {
			t.Fatalf("foreign owner must not recover the issuing owner's rendered code, got %q", state.RecoveryCode)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	renderResponse, err := app.Test(httptest.NewRequest(http.MethodGet, "/render", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("render request: %v", err)
	}
	defer func() { _ = renderResponse.Body.Close() }()

	cookieValue := responseCookieValue(renderResponse.Cookies(), secureWireName(t, recoveryCodeCookieName))
	if cookieValue == "" {
		t.Fatal("expected the delivery to seal the recovery-code cookie")
	}

	openRequest := httptest.NewRequest(http.MethodGet, "/open", nil)
	openRequest.Header.Set("Cookie", secureWireName(t, recoveryCodeCookieName)+"="+cookieValue)
	openResponse, err := app.Test(openRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("open request: %v", err)
	}
	defer func() { _ = openResponse.Body.Close() }()
	// Prove /open ran past its in-handler issuing-owner recovery + ContinueTarget
	// assertions (see route above); a vacuous early-return would otherwise pass.
	if openResponse.StatusCode != http.StatusNoContent {
		t.Fatalf("expected /open to reach 204, got %d; the issuing-owner assertions may have been skipped", openResponse.StatusCode)
	}

	foreignRequest := httptest.NewRequest(http.MethodGet, "/open-foreign", nil)
	foreignRequest.Header.Set("Cookie", secureWireName(t, recoveryCodeCookieName)+"="+cookieValue)
	foreignResponse, err := app.Test(foreignRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("open-foreign request: %v", err)
	}
	defer func() { _ = foreignResponse.Body.Close() }()
	// Prove /open-foreign ran past its in-handler foreign-owner rejection assertion.
	if foreignResponse.StatusCode != http.StatusNoContent {
		t.Fatalf("expected /open-foreign to reach 204, got %d; the foreign-owner rejection assertion may have been skipped", foreignResponse.StatusCode)
	}
}
