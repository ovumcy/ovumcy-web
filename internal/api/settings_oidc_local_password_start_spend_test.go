package api

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

// A spend that fails for a reason other than a moved session version answers
// the internal error, leaves the code standing and sends nobody to the provider
// with a step-up cookie in hand.
func TestLocalPasswordSetupStartRecoveryCodeSpendFaultLeavesTheCodeStanding(t *testing.T) {
	t.Parallel()
	hooks := &revokingWriteHooks{consumeFault: func() error { return errors.New("injected spend fault") }}
	fixture, recoveryCode := newTwoFactorStepupFixtureWithOptions(t, "stepup-spend-fault@example.com", onboardingTestAppOptions{revokingWrites: hooks})
	before := fixture.reload(t)

	response := fixture.postStartWithCode(t, recoveryCode)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", response.StatusCode)
	}
	if got := readAPIError(t, response.Body); got != "totp internal error" {
		t.Fatalf("error key = %q, want %q", got, "totp internal error")
	}
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, oidcStepupCookieName) && c.Value != "" {
			t.Fatal("a failed spend minted a step-up cookie")
		}
	}
	after := fixture.reload(t)
	if after.RecoveryCodeHash != before.RecoveryCodeHash || after.AuthSessionVersion != before.AuthSessionVersion {
		t.Fatal("a failed spend still changed the recovery code or the session version")
	}
}

// The provider's authorize URL is resolved before the spend: a start the
// provider cannot serve leaves the presented recovery code standing, so the
// owner can retry with it.
func TestLocalPasswordSetupStartWithAFailingProviderKeepsTheRecoveryCode(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-provider-down@example.com")
	fixture.oidcStub.reauthStartErr = services.ErrOIDCUnavailable
	before := fixture.reload(t)

	response := fixture.postStartWithCode(t, recoveryCode)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusBadRequest {
		t.Fatalf("status = %d, want a refusal", response.StatusCode)
	}
	for _, c := range response.Cookies() {
		if (c.Name == secureWireName(t, oidcStepupCookieName) || c.Name == secureWireName(t, authCookieName)) && c.Value != "" {
			t.Fatalf("a refused start set the %s cookie", c.Name)
		}
	}
	after := fixture.reload(t)
	if after.RecoveryCodeHash == "" || after.RecoveryCodeHash != before.RecoveryCodeHash {
		t.Fatal("a provider failure burned the recovery code")
	}
	if after.AuthSessionVersion != before.AuthSessionVersion {
		t.Fatal("a provider failure advanced the session version")
	}
}

// The session re-issued after the spend ends when the session it replaces
// ended: the spend is made before the owner's first factor on a session only
// the provider vouched for, so it must not grant a fresh full lifetime.
func TestLocalPasswordSetupStartReissuesTheSessionWithTheOriginalExpiry(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-keeps-expiry@example.com")
	original := authCookieExpiry(t, fixture.authCookie)

	response := fixture.postStartWithCode(t, recoveryCode)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("start: status = %d, want 200", response.StatusCode)
	}
	var reissued string
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, authCookieName) && c.Value != "" {
			reissued = c.Name + "=" + c.Value
		}
	}
	if reissued == "" {
		t.Fatal("the start did not re-issue the session")
	}
	got := authCookieExpiry(t, reissued)
	if diff := got.Sub(original); diff > 2*time.Second || diff < -2*time.Second {
		t.Fatalf("re-issued session expires %v, the original %v: want the same expiry, not a fresh lifetime", got, original)
	}
}

// The spend has committed when the re-issue fails, so the device is signed out
// (cookie cleared) and no step-up cookie goes out; the code stays spent.
func TestLocalPasswordSetupStartReissueFailureSignsTheDeviceOut(t *testing.T) {
	t.Parallel()
	var armed atomic.Bool
	hooks := &revokingWriteHooks{sessionIssuanceFault: func() error {
		if armed.Load() {
			return errors.New("injected session issuance fault")
		}
		return nil
	}}
	fixture, recoveryCode := newTwoFactorStepupFixtureWithOptions(t, "stepup-reissue-fault@example.com", onboardingTestAppOptions{revokingWrites: hooks, sessionIssuanceFault: hooks.sessionIssuanceFault})
	armed.Store(true)

	response := fixture.postStartWithCode(t, recoveryCode)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusBadRequest {
		t.Fatalf("status = %d, want a refusal", response.StatusCode)
	}
	assertAuthCookieCleared(t, fixture.app, response, fixture.cookieSecure)
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, oidcStepupCookieName) && c.Value != "" {
			t.Fatal("a failed re-issue minted a step-up cookie")
		}
	}
	if fixture.reload(t).RecoveryCodeHash != "" {
		t.Fatal("the committed spend was not kept")
	}
}

func authCookieExpiry(t *testing.T, cookiePair string) time.Time {
	t.Helper()
	_, value, ok := strings.Cut(cookiePair, "=")
	if !ok {
		t.Fatalf("malformed cookie pair %q", cookiePair)
	}
	codec, err := newSecureCookieCodec([]byte(testAppSecretKey))
	if err != nil {
		t.Fatalf("newSecureCookieCodec: %v", err)
	}
	token, err := codec.open(authCookieName, value)
	if err != nil {
		t.Fatalf("open the auth cookie: %v", err)
	}
	claims, err := services.ParseAuthSessionToken([]byte(testAppSecretKey), string(token), time.Now())
	if err != nil {
		t.Fatalf("parse the auth session token: %v", err)
	}
	if claims.ExpiresAt == nil {
		t.Fatal("the session token carries no expiry")
	}
	return claims.ExpiresAt.Time
}

// A session that ends while the provider hop runs spends nothing: the device is
// signed out, no step-up cookie goes out, and the recovery code still stands.
func TestLocalPasswordSetupStartSpendsNothingForASessionThatEndedDuringTheProviderHop(t *testing.T) {
	t.Parallel()
	// The handler's clock is advanced inside the provider hop instead of
	// sleeping past the session's lifetime: the middleware read the real clock
	// before the hop, so the session was live when the request began.
	started := time.Now()
	var advanced atomic.Int64
	fixture, recoveryCode := newTwoFactorStepupFixtureWithOptions(t, "stepup-ended-mid-hop@example.com", onboardingTestAppOptions{
		now: func() time.Time { return started.Add(time.Duration(advanced.Load())) },
	})
	before := fixture.reload(t)

	service := services.NewAuthService(nil)
	service.ConfigureSessionEpoch(testAuthSessionEpoch)
	const sessionLifetime = time.Minute
	token, _, err := service.BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), before.ID, before.Role, before.AuthSessionVersion, sessionLifetime, started)
	if err != nil {
		t.Fatalf("build auth session token: %v", err)
	}
	fixture.authCookie = secureWireName(t, authCookieName) + "=" + sealAuthCookieTokenForTest(t, token)
	fixture.oidcStub.reauthStartHook = func() {
		advanced.Store(int64(sessionLifetime + time.Second))
	}

	response := fixture.postStartWithCode(t, recoveryCode)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusBadRequest {
		t.Fatalf("status = %d, want a refusal", response.StatusCode)
	}
	if fixture.oidcStub.lastReauthState == "" {
		t.Fatal("the request never reached the provider hop: the middleware refused it, not the spend check")
	}
	assertAuthCookieCleared(t, fixture.app, response, fixture.cookieSecure)
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, oidcStepupCookieName) && c.Value != "" {
			t.Fatal("an ended session still minted a step-up cookie")
		}
	}
	after := fixture.reload(t)
	if after.RecoveryCodeHash == "" || after.RecoveryCodeHash != before.RecoveryCodeHash || after.AuthSessionVersion != before.AuthSessionVersion {
		t.Fatal("an ended session still spent the recovery code")
	}
}

// A remembered session keeps its own remaining life across the re-issue: the
// cap is the remember-me lifetime, not the default one, so a session with more
// than seven days left is not cut short.
func TestLocalPasswordSetupStartKeepsARememberedSessionsExpiry(t *testing.T) {
	t.Parallel()
	fixture, recoveryCode := newTwoFactorStepupFixture(t, "stepup-remembered-expiry@example.com")
	user := fixture.reload(t)

	service := services.NewAuthService(nil)
	service.ConfigureSessionEpoch(testAuthSessionEpoch)
	lifetime := 20 * 24 * time.Hour
	if lifetime <= defaultAuthTokenTTL || lifetime >= rememberAuthTokenTTL {
		t.Fatalf("test lifetime %v must sit between %v and %v", lifetime, defaultAuthTokenTTL, rememberAuthTokenTTL)
	}
	token, _, err := service.BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), user.ID, user.Role, user.AuthSessionVersion, lifetime, time.Now())
	if err != nil {
		t.Fatalf("build auth session token: %v", err)
	}
	fixture.authCookie = secureWireName(t, authCookieName) + "=" + sealAuthCookieTokenForTest(t, token)
	original := authCookieExpiry(t, fixture.authCookie)

	response := fixture.postStartWithCode(t, recoveryCode)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("start: status = %d, want 200", response.StatusCode)
	}
	var reissued string
	for _, c := range response.Cookies() {
		if c.Name == secureWireName(t, authCookieName) && c.Value != "" {
			reissued = c.Name + "=" + c.Value
		}
	}
	if reissued == "" {
		t.Fatal("the start did not re-issue the session")
	}
	got := authCookieExpiry(t, reissued)
	if diff := got.Sub(original); diff > 2*time.Second || diff < -2*time.Second {
		t.Fatalf("re-issued remembered session expires %v, the original %v: want the same expiry", got, original)
	}
}
