package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

type stubLoginAuthService struct {
	user  models.User
	err   error
	calls int
}

func (stub *stubLoginAuthService) AuthenticateCredentials(context.Context, string, string) (models.User, error) {
	stub.calls++
	if stub.err != nil {
		return models.User{}, stub.err
	}
	return stub.user, nil
}

type stubLoginResetTokenIssuer struct {
	token       string
	err         error
	called      bool
	lastUserID  uint
	lastTTL     time.Duration
	lastPurpose string
}

func (stub *stubLoginResetTokenIssuer) IssueResetTokenForUser(_ []byte, user *models.User, purpose string, ttl time.Duration, _ time.Time) (string, error) {
	stub.called = true
	if user != nil {
		stub.lastUserID = user.ID
	}
	stub.lastPurpose = purpose
	stub.lastTTL = ttl
	if stub.err != nil {
		return "", stub.err
	}
	return stub.token, nil
}

func TestLoginServiceAuthenticateWithoutForcedReset(t *testing.T) {
	service, reset := newLoginServiceForTest(models.User{ID: 7, MustChangePassword: false}, nil, "token")

	result, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "user@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow)
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if result.User.ID != 7 {
		t.Fatalf("expected user id 7, got %d", result.User.ID)
	}
	if result.RequiresPasswordReset {
		t.Fatalf("did not expect forced reset")
	}
	if result.ResetToken != "" {
		t.Fatalf("did not expect reset token for non-forced reset")
	}
	if reset.called {
		t.Fatalf("did not expect reset token issuance")
	}
}

func TestLoginServiceAuthenticateForcedResetIssuesToken(t *testing.T) {
	service, reset := newLoginServiceForTest(models.User{ID: 9, MustChangePassword: true, LocalAuthEnabled: true, PasswordHash: forcedResetTestHash}, nil, "issued-reset-token")

	result, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "user@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow)
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if !result.RequiresPasswordReset {
		t.Fatalf("expected forced reset")
	}
	if result.ResetToken != "issued-reset-token" {
		t.Fatalf("expected issued reset token, got %q", result.ResetToken)
	}
	if !reset.called || reset.lastUserID != 9 {
		t.Fatalf("expected reset token issuance for user 9")
	}
	if reset.lastTTL != loginServiceTestTTL {
		t.Fatalf("expected reset ttl %s, got %s", loginServiceTestTTL, reset.lastTTL)
	}
	// Authenticate only reaches the mint branch after AuthenticateCredentials
	// verifies a LOCAL password (the stub above stands in for it). It must
	// always mint PasswordResetTokenPurposeForcedLocal, never forced-from-OIDC:
	// mislabelling it would let the token bypass the instance-wide
	// local-sign-in gate on exactly the path that just proved a local
	// password (PRIV-4).
	if reset.lastPurpose != PasswordResetTokenPurposeForcedLocal {
		t.Fatalf("expected forced-from-local purpose, got %q", reset.lastPurpose)
	}
}

// stubTOTPFactorVerifier is a minimal, directly-controllable TOTPFactorVerifier
// for tests that need to drive LoginService.Authenticate's routing decision
// without a real encrypted secret. unverifiable names the user IDs Unverifiable
// must answer true for; every other TOTPEnabled account answers Verifiable.
type stubTOTPFactorVerifier struct {
	unverifiable map[uint]bool
}

func (stub *stubTOTPFactorVerifier) Verifiable(user models.User) bool {
	if !user.TOTPEnabled {
		return false
	}
	return !stub.unverifiable[user.ID]
}

func (stub *stubTOTPFactorVerifier) Unverifiable(user models.User) bool {
	return user.TOTPEnabled && stub.unverifiable[user.ID]
}

// TestLoginServiceRefusesUnverifiableTOTPWithoutMustChangePassword pins
// WEB-621: an account with TOTP enrolled but a secret that no longer decrypts
// (a SECRET_KEY rotation) and no operator flag is refused after a correct
// password. It gets no session, no TOTP challenge it could never pass, and no
// reset token: a reset on the password alone would issue a session on one
// factor. The way back is the recovery-code reset or `reset-password --full`.
func TestLoginServiceRefusesUnverifiableTOTPWithoutMustChangePassword(t *testing.T) {
	auth := &stubLoginAuthService{user: models.User{ID: 41, MustChangePassword: false, TOTPEnabled: true}}
	reset := &stubLoginResetTokenIssuer{token: "issued-reset-token"}
	service := NewLoginService(auth, reset, NewAttemptLimiter())
	service.SetTOTPVerifier(&stubTOTPFactorVerifier{unverifiable: map[uint]bool{41: true}})

	result, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "user@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow)
	if !errors.Is(err, ErrAuthSecondFactorUnavailable) {
		t.Fatalf("Authenticate() error = %v, want ErrAuthSecondFactorUnavailable", err)
	}
	if result.RequiresPasswordReset || result.RequiresTOTP || result.ResetToken != "" || result.User.ID != 0 {
		t.Fatalf("expected an empty result on refusal, got %+v", result)
	}
	if reset.called {
		t.Fatal("did not expect a reset token for an account whose second factor cannot be checked")
	}
}

// TestLoginServiceRequiresTOTPWhenVerifiableEvenWithATOTPVerifierWired is the
// companion case: with a real TOTPFactorVerifier wired, a normal
// enrolled-and-verifiable account must still be routed to the TOTP challenge,
// not swept into the reset branch. Without this, a verifier wired but never
// consulted correctly (e.g. inverted) could satisfy the unverifiable-routes-
// to-reset test above while silently breaking every ordinary TOTP login.
func TestLoginServiceRequiresTOTPWhenVerifiableEvenWithATOTPVerifierWired(t *testing.T) {
	auth := &stubLoginAuthService{user: models.User{ID: 42, MustChangePassword: false, TOTPEnabled: true}}
	reset := &stubLoginResetTokenIssuer{token: "unused"}
	service := NewLoginService(auth, reset, NewAttemptLimiter())
	service.SetTOTPVerifier(&stubTOTPFactorVerifier{unverifiable: map[uint]bool{}})

	result, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "user@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow)
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if !result.RequiresTOTP {
		t.Fatal("expected a verifiable TOTP account to still require the TOTP challenge")
	}
	if result.RequiresPasswordReset {
		t.Fatal("did not expect the forced-reset branch for a verifiable account")
	}
	if reset.called {
		t.Fatal("did not expect a reset token to be issued for a verifiable account")
	}
}

// TestLoginServiceForcedResetOutranksTOTPForAnAccountWithBothFlags pins a
// DECISION, not merely the behaviour that happens to exist today: for an
// account carrying BOTH MustChangePassword and TOTPEnabled, Authenticate
// routes to the forced password reset and raises NO TOTP challenge.
//
// The ordering is deliberate, and it is the intentional recovery path for an
// owner whose second factor is unusable. TOTP secrets are encrypted under a key
// derived from the application secret, so after a SECRET_KEY rotation the
// stored ciphertext no longer opens and the 2FA challenge can never be answered
// by any code the authenticator produces; the operator-forced reset
// (`ovumcy reset-password <email>`) is the way back in that
// docs/security/cryptography.md and docs/self-hosted.md instruct an operator to
// use. Making TOTP win would withdraw that escape hatch from precisely the
// accounts whose second factor is already broken, leaving permanent owner
// lockout with no in-product remedy.
//
// It is not a downgrade of session security: the reset still bumps
// AuthSessionVersion in the same atomic update that writes the new password
// hash (internal/db/user_repository.go), so every session predating it dies.
//
// Both halves of the assertion matter — RequiresPasswordReset alone would still
// pass if the service started returning both flags at once, which the callers
// resolve inconsistently. No other test in this package pins the ordering, so
// deleting this case makes reversing the decision free and silent: read a
// failure here as "the decision was reversed", never as a stale assertion. The
// public declaration of this accepted risk is recorded separately from this
// test.
func TestLoginServiceForcedResetOutranksTOTPForAnAccountWithBothFlags(t *testing.T) {
	service, reset := newLoginServiceForTest(
		models.User{ID: 21, MustChangePassword: true, LocalAuthEnabled: true, PasswordHash: forcedResetTestHash, TOTPEnabled: true},
		nil,
		"issued-reset-token",
	)

	result, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "user@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow)
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if !result.RequiresPasswordReset {
		t.Fatalf("expected forced reset to outrank the TOTP challenge for an account with both flags")
	}
	if result.RequiresTOTP {
		t.Fatalf("expected no TOTP challenge on the forced-reset recovery path")
	}
	if result.ResetToken != "issued-reset-token" {
		t.Fatalf("expected issued reset token, got %q", result.ResetToken)
	}
	if !reset.called || reset.lastUserID != 21 {
		t.Fatalf("expected reset token issuance for user 21")
	}
	if result.ResetCause != ResetCauseMustChangePassword {
		t.Fatalf("expected cause %q when both flags are set, got %q", ResetCauseMustChangePassword, result.ResetCause)
	}
}

func TestForcedResetCause(t *testing.T) {
	t.Parallel()

	if got := forcedResetCause(models.User{LocalAuthEnabled: true, PasswordHash: forcedResetTestHash}); got != "" {
		t.Fatalf("forcedResetCause(no flag) = %q, want empty", got)
	}
	if got := forcedResetCause(forcedResetAccount(true)); got != ResetCauseMustChangePassword {
		t.Fatalf("forcedResetCause(pending) = %q, want %q", got, ResetCauseMustChangePassword)
	}
	if got := forcedResetCause(forcedResetAccount(false)); got != "" {
		t.Fatalf("forcedResetCause(flag, no password) = %q, want empty", got)
	}
}

func TestSecondFactorUnavailable(t *testing.T) {
	t.Parallel()

	dead := &stubTOTPFactorVerifier{unverifiable: map[uint]bool{7: true}}
	for _, testCase := range []struct {
		name string
		user models.User
		totp TOTPFactorVerifier
		want bool
	}{
		{"unverifiable, no flag", models.User{ID: 7, TOTPEnabled: true}, dead, true},
		{"operator flag outranks", models.User{ID: 7, TOTPEnabled: true, MustChangePassword: true, LocalAuthEnabled: true, PasswordHash: forcedResetTestHash}, dead, false},
		{"flag with no password does not outrank", models.User{ID: 7, TOTPEnabled: true, MustChangePassword: true}, dead, true},
		{"not enrolled", models.User{ID: 7}, dead, false},
		{"verifiable", models.User{ID: 8, TOTPEnabled: true}, dead, false},
		{"no verifier wired", models.User{ID: 7, TOTPEnabled: true}, nil, false},
	} {
		if got := secondFactorUnavailable(testCase.user, testCase.totp); got != testCase.want {
			t.Fatalf("%s: secondFactorUnavailable = %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestLoginServiceAuthenticatePropagatesInvalidCredentials(t *testing.T) {
	authErr := ErrAuthInvalidCreds
	service, reset := newLoginServiceForTest(models.User{}, authErr, "unused")

	if _, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "user@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow); !errors.Is(err, authErr) {
		t.Fatalf("expected auth error %v, got %v", authErr, err)
	}
	if reset.called {
		t.Fatalf("did not expect reset token issuance on auth error")
	}
}

// TestLoginServiceAuthenticateRefusesEmailThatNormalizesToEmpty pins the
// empty-identity refusal (login_service.go): an address that
// NormalizeAuthEmail collapses to "" names no account and no attempt-budget
// bucket, so Authenticate must refuse it as an ordinary failed credential
// before ever calling the credential lookup — and must still book the failure
// against the client, so repeated empty-identity attempts eventually
// rate-limit that client the same as any other guess.
func TestLoginServiceAuthenticateRefusesEmailThatNormalizesToEmpty(t *testing.T) {
	auth := &stubLoginAuthService{user: models.User{ID: 5}}
	reset := &stubLoginResetTokenIssuer{}
	service := NewLoginService(auth, reset, NewAttemptLimiter())
	service.ConfigureAttemptLimits(2, time.Hour)

	if _, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "   ", "whatever", loginServiceTestTTL, loginServiceTestNow); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected ErrAuthInvalidCreds for an address that normalizes to empty, got %v", err)
	}
	if auth.calls != 0 {
		t.Fatalf("expected the credential lookup to be skipped, got %d calls", auth.calls)
	}
	if reset.called {
		t.Fatalf("did not expect reset token issuance")
	}

	if _, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "", "whatever", loginServiceTestTTL, loginServiceTestNow.Add(time.Minute)); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected ErrAuthInvalidCreds for an empty address, got %v", err)
	}
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "", "whatever", loginServiceTestTTL, loginServiceTestNow.Add(2*time.Minute)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("expected the two empty-identity failures to be booked against the client and rate-limit the third, got %v", err)
	}
}

// TestLoginServiceSpentAccountBudgetLetsOnlyTheCorrectPasswordThrough is the
// WEB-617 regression: failures pooled from many addresses spend the account
// budget, after which a wrong password from yet another address is still
// refused as rate-limited, while the owner's correct password signs in.
func TestLoginServiceSpentAccountBudgetLetsOnlyTheCorrectPasswordThrough(t *testing.T) {
	auth := &stubLoginAuthService{err: ErrAuthInvalidCreds}
	reset := &stubLoginResetTokenIssuer{}
	service := NewLoginService(auth, reset, NewAttemptLimiter())
	service.ConfigureAttemptLimits(2, time.Hour)

	if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.0.0.1", "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected invalid credentials on first attempt, got %v", err)
	}
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.0.0.2", "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(time.Minute)); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected invalid credentials on second attempt, got %v", err)
	}
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.0.0.3", "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(2*time.Minute)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("expected ErrAuthLoginRateLimited for a wrong password past the account budget, got %v", err)
	}

	auth.err = nil
	auth.user = models.User{ID: 41}
	result, err := service.Authenticate(context.Background(), []byte("secret"), "10.0.0.4", "owner@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("correct password past the account budget: unexpected error %v", err)
	}
	if result.User.ID != 41 {
		t.Fatalf("signed in as user %d, want 41", result.User.ID)
	}
}

// Past the account budget an IPv6 host cannot buy a fresh client bucket per
// guess by rotating addresses inside its /64: the /64 is gated as one client.
func TestLoginServiceSpentAccountBudgetGatesAnIPv6SlashSixtyFourAsOneClient(t *testing.T) {
	auth := &stubLoginAuthService{err: ErrAuthInvalidCreds}
	service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
	service.ConfigureAttemptLimits(2, time.Hour)
	at := func(minute int) time.Time { return loginServiceTestNow.Add(time.Duration(minute) * time.Minute) }

	for index, client := range []string{"2001:db8:1:1::a", "2001:db8:1:1::b"} {
		if _, err := service.Authenticate(context.Background(), []byte("secret"), client, "owner@example.com", "wrong", loginServiceTestTTL, at(index)); !errors.Is(err, ErrAuthInvalidCreds) {
			t.Fatalf("attempt %d: expected invalid credentials, got %v", index, err)
		}
	}
	callsBefore := auth.calls
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "2001:db8:1:1::c", "owner@example.com", "wrong", loginServiceTestTTL, at(2)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("a third address in the same /64: expected ErrAuthLoginRateLimited, got %v", err)
	}
	if auth.calls != callsBefore {
		t.Fatalf("expected the /64 to refuse before the credential check, got %d calls", auth.calls-callsBefore)
	}
	auth.err = nil
	auth.user = models.User{ID: 43}
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "2001:db8:1:2::a", "owner@example.com", "StrongPass1", loginServiceTestTTL, at(3)); err != nil {
		t.Fatalf("correct password from another /64: unexpected error %v", err)
	}
}

func TestIPv6Network64(t *testing.T) {
	cases := map[string]string{
		"2001:db8:1:1::a":      "2001:db8:1:1::/64",
		"2001:DB8:1:1:ffff::1": "2001:db8:1:1::/64",
		"fe80::1%eth0":         "fe80::/64",
		"203.0.113.7":          "",
		"::ffff:203.0.113.7":   "",
		"unknown":              "",
		"":                     "",
	}
	for input, want := range cases {
		if got := ipv6Network64(input); got != want {
			t.Errorf("ipv6Network64(%q) = %q, want %q", input, got, want)
		}
	}
}

// The client bucket still refuses before any compare, the correct password
// included: per-address throttling is not relaxed by WEB-617.
func TestLoginServiceSpentClientBudgetRefusesEvenTheCorrectPassword(t *testing.T) {
	auth := &stubLoginAuthService{err: ErrAuthInvalidCreds}
	service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
	service.ConfigureAttemptLimits(2, time.Hour)

	for index, email := range []string{"a@example.com", "b@example.com"} {
		if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.0.0.1", email, "wrong", loginServiceTestTTL, loginServiceTestNow.Add(time.Duration(index)*time.Minute)); !errors.Is(err, ErrAuthInvalidCreds) {
			t.Fatalf("attempt %d: expected invalid credentials, got %v", index, err)
		}
	}
	auth.err = nil
	auth.user = models.User{ID: 42}
	callsBefore := auth.calls
	if _, err := service.Authenticate(context.Background(), []byte("secret"), "10.0.0.1", "owner@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow.Add(3*time.Minute)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("expected ErrAuthLoginRateLimited from a spent client bucket, got %v", err)
	}
	if auth.calls != callsBefore {
		t.Fatalf("expected the refusal before the credential check, got %d calls", auth.calls-callsBefore)
	}
}

// signInThenFailFromTheSameClient spends one failure for clientKey against
// owner@example.com, signs in correctly, runs afterSuccess, and then sends two
// more failures from clientKey against two fresh addresses, so only the client
// bucket can refuse them. It returns the error of the last one. With a budget
// of two, that last failure is refused exactly when the client bucket still
// holds the failure from before the sign-in.
func signInThenFailFromTheSameClient(t *testing.T, service *LoginService, auth *stubLoginAuthService, clientKey string, afterSuccess func()) error {
	t.Helper()
	secret := []byte("secret")

	auth.err = ErrAuthInvalidCreds
	if _, err := service.Authenticate(context.Background(), secret, clientKey, "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected invalid credentials on the first attempt, got %v", err)
	}
	auth.err = nil
	if _, err := service.Authenticate(context.Background(), secret, clientKey, "owner@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow.Add(time.Minute)); err != nil {
		t.Fatalf("Authenticate() with the correct password: unexpected error: %v", err)
	}
	afterSuccess()

	auth.err = ErrAuthInvalidCreds
	if _, err := service.Authenticate(context.Background(), secret, clientKey, "first-probe@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(2*time.Minute)); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected invalid credentials on the first probe, got %v", err)
	}
	_, err := service.Authenticate(context.Background(), secret, clientKey, "second-probe@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(3*time.Minute))
	return err
}

// TestLoginServiceResetAttemptsClearsOnlyItsOwnClientCounter pins the counter
// reset that follows a sign-in. Every rate-limit test drives failures only and
// asserts the lock, so deleting the reset left them all green — and an owner
// who mistypes on Monday, signs in, and mistypes again on Tuesday would be
// locked out of their own instance by attempts that were already answered
// correctly.
//
// The reset is per client: the identity counter pools the failures of every
// client that tried this address, and one client's success must not wipe the
// budget another spent guessing at the same account; it ages out with its
// window instead.
func TestLoginServiceResetAttemptsClearsOnlyItsOwnClientCounter(t *testing.T) {
	auth := &stubLoginAuthService{user: models.User{ID: 31}}
	service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
	service.ConfigureAttemptLimits(2, time.Hour)
	const clientKey = "10.0.0.1"

	err := signInThenFailFromTheSameClient(t, service, auth, clientKey, func() { service.ResetAttempts(clientKey) })
	if !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected the client bucket to have been cleared by ResetAttempts, got %v", err)
	}

	// The identity bucket of the signed-in address was not cleared: it still
	// holds the failure from before the sign-in, so one more from another
	// client fills it and the next wrong password is refused, from any client.
	secret := []byte("secret")
	if _, err := service.Authenticate(context.Background(), secret, "10.0.0.2", "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(4*time.Minute)); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected invalid credentials from the second client, got %v", err)
	}
	if _, err := service.Authenticate(context.Background(), secret, "10.0.0.3", "owner@example.com", "wrong", loginServiceTestTTL, loginServiceTestNow.Add(5*time.Minute)); !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("expected the identity bucket to have survived the reset, got %v", err)
	}
}

// TestLoginServiceAuthenticateLeavesTheResetToTheCaller holds that a correct
// password alone forgives nothing: the sign-in can still fail after the
// credential check, and only the caller knows when it landed.
func TestLoginServiceAuthenticateLeavesTheResetToTheCaller(t *testing.T) {
	auth := &stubLoginAuthService{user: models.User{ID: 32}}
	service := NewLoginService(auth, &stubLoginResetTokenIssuer{}, NewAttemptLimiter())
	service.ConfigureAttemptLimits(2, time.Hour)

	err := signInThenFailFromTheSameClient(t, service, auth, "10.0.0.1", func() {})
	if !errors.Is(err, ErrAuthLoginRateLimited) {
		t.Fatalf("expected the failure from before the correct password to still count, got %v", err)
	}
}

func TestLoginServiceAuthenticateMapsResetTokenIssueError(t *testing.T) {
	auth := &stubLoginAuthService{user: models.User{ID: 12, MustChangePassword: true, LocalAuthEnabled: true, PasswordHash: forcedResetTestHash}}
	reset := &stubLoginResetTokenIssuer{err: errors.New("sign failed")}
	service := NewLoginService(auth, reset, NewAttemptLimiter())

	if _, err := service.Authenticate(context.Background(), []byte("secret"), "127.0.0.1", "user@example.com", "StrongPass1", loginServiceTestTTL, loginServiceTestNow); !errors.Is(err, ErrLoginResetTokenIssue) {
		t.Fatalf("expected ErrLoginResetTokenIssue, got %v", err)
	}
	if !reset.called || reset.lastUserID != 12 {
		t.Fatalf("expected reset token issuance for user 12")
	}
}

var (
	loginServiceTestNow = time.Date(2026, time.March, 2, 13, 0, 0, 0, time.UTC)
	loginServiceTestTTL = 30 * time.Minute
)

func newLoginServiceForTest(user models.User, authErr error, token string) (*LoginService, *stubLoginResetTokenIssuer) {
	auth := &stubLoginAuthService{user: user, err: authErr}
	reset := &stubLoginResetTokenIssuer{token: token}
	return NewLoginService(auth, reset, NewAttemptLimiter()), reset
}
