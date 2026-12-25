package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/net/html"
	"gorm.io/gorm"
)

// The 2FA disable route re-authenticates the session user against that user's
// OWN stored password hash. It never resolves an account from the session's
// email, and it draws the account's one password re-auth budget — the same
// settings.reauth bucket the erasure and password-change checks draw.

const (
	disableTOTPPath           = "/api/v1/users/current/2fa"
	disableTOTPInvalidKey     = "invalid password"
	disableTOTPRateLimitedKey = "totp too many attempts"
)

// disableTOTPFixtureSecret is the authenticator secret enableTOTPForSettingsTest
// enrolls; sendDisableTOTP confirms with its current code.
const disableTOTPFixtureSecret = "JBSWY3DPEHPK3PXP"

// sendDisableTOTP sends the password with a current authenticator code for the
// fixture secret, so the password is the only factor a case varies.
func sendDisableTOTP(t *testing.T, ctx settingsSecurityTestContext, password string) *http.Response {
	t.Helper()
	return sendDisableTOTPWithCode(t, ctx, password, currentTOTPCode(t, disableTOTPFixtureSecret))
}

func sendDisableTOTPWithCode(t *testing.T, ctx settingsSecurityTestContext, password string, code string) *http.Response {
	t.Helper()
	return settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, disableTOTPPath, url.Values{
		"password": {password},
		"code":     {code},
	}, map[string]string{"Accept-Language": "en", "Accept": "application/json"})
}

func assertDisableTOTPRefused(t *testing.T, resp *http.Response, wantStatus int, wantKey string, label string) {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s: status = %d, want %d", label, resp.StatusCode, wantStatus)
	}
	if got := readAPIError(t, resp.Body); got != wantKey {
		t.Fatalf("%s: error key = %q, want %q", label, got, wantKey)
	}
}

func assertDisableTOTPSucceeded(t *testing.T, ctx settingsSecurityTestContext, resp *http.Response, label string) {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: status = %d, want 200", label, resp.StatusCode)
	}
	if totpEnabledInDatabase(t, ctx) {
		t.Fatalf("%s: 2FA is still enabled after a 200", label)
	}
}

// TestDisableTOTP2FAVerifiesTheSessionOwnersOwnHashOnASharedMailbox builds the
// database the email lookup cannot serve: idx_users_email_normalized is gone
// and a second owner holds the same normalized address. The session owner's
// password must disable the session owner's 2FA and nobody else's, and the
// other account's password must not.
func TestDisableTOTP2FAVerifiesTheSessionOwnersOwnHashOnASharedMailbox(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-shared-mailbox@example.com")
	if err := ctx.database.Exec("DROP INDEX IF EXISTS idx_users_email_normalized").Error; err != nil {
		t.Fatalf("drop the normalized-email index: %v", err)
	}
	otherHash, err := bcrypt.GenerateFromPassword([]byte("OtherOwner2"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("hash the other owner's password: %v", err)
	}
	other := models.User{
		Email:               "TOTP-Shared-Mailbox@Example.com",
		PasswordHash:        string(otherHash),
		LocalAuthEnabled:    true,
		Role:                models.RoleOwner,
		OnboardingCompleted: true,
		AuthSessionVersion:  1,
		CycleLength:         28,
		PeriodLength:        5,
		AutoPeriodFill:      true,
		CreatedAt:           time.Now().UTC(),
	}
	if err := ctx.database.Create(&other).Error; err != nil {
		t.Fatalf("create the second owner on the shared mailbox: %v", err)
	}
	totpService := getTOTPServiceForTest(ctx.database)
	if err := totpService.EnableTOTP(context.Background(), other.ID, other.AuthSessionVersion, "JBSWY3DPEHPK3PXP", verifiedEnrollmentStepForTest(t, "JBSWY3DPEHPK3PXP")); err != nil {
		t.Fatalf("EnableTOTP for the second owner: %v", err)
	}
	enableTOTPForSettingsTest(t, &ctx)

	// Anchor: the fixture is the one an email lookup refuses, so a handler that
	// still re-authenticated by email could not reach the 200 below.
	repositories := db.NewRepositories(ctx.database)
	if matches, err := repositories.Users.FindAllByNormalizedEmail(context.Background(), ctx.user.Email); err != nil || len(matches) != 2 {
		t.Fatalf("fixture must hold two accounts on %s, got %d (err=%v)", ctx.user.Email, len(matches), err)
	}
	if _, err := services.NewAuthService(repositories.Users).AuthenticateCredentials(context.Background(), ctx.user.Email, "StrongPass1"); err == nil {
		t.Fatal("anchor: an email lookup on the shared mailbox must refuse, or this case proves nothing")
	}

	resp := sendDisableTOTP(t, ctx, "OtherOwner2")
	assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, disableTOTPInvalidKey, "the other owner's password")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("the other owner's password disabled the session owner's 2FA")
	}

	resp = sendDisableTOTP(t, ctx, "StrongPass1")
	assertDisableTOTPSucceeded(t, ctx, resp, "the session owner's password")

	var reloadedOther models.User
	if err := ctx.database.First(&reloadedOther, other.ID).Error; err != nil {
		t.Fatalf("reload the second owner: %v", err)
	}
	if !reloadedOther.TOTPEnabled {
		t.Fatal("disabling the session owner's 2FA also disabled the other owner's")
	}
}

// TestDisableTOTP2FAWithoutALocalPasswordIsRefusedAndDrawsTheBudget pins the
// empty-hash account (signed in through SSO only): every attempt is the same
// 401 as a wrong password, and each one is booked against the re-auth budget, since
// each spent an equalized bcrypt compare.
func TestDisableTOTP2FAWithoutALocalPasswordIsRefusedAndDrawsTheBudget(t *testing.T) {
	ctx := newOIDCOnlySettingsSecurityTestContext(t, "totp-disable-no-hash@example.com")
	enableTOTPForSettingsTest(t, &ctx)

	for attempt := range services.DefaultSettingsReauthAttemptsLimit {
		resp := sendDisableTOTP(t, ctx, "AnyPassword1")
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, disableTOTPInvalidKey, "no local password, attempt "+strconv.Itoa(attempt+1))
	}

	resp := sendDisableTOTP(t, ctx, "AnyPassword1")
	assertDisableTOTPRefused(t, resp, http.StatusTooManyRequests, disableTOTPRateLimitedKey, "no local password after the budget")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("an account without a local password disabled 2FA")
	}
}

// TestDisableTOTP2FASpentBudgetRefusesTheSettingsReauth spends the 2FA
// disable's budget with wrong passwords, proves it refuses the correct one, and
// then proves the erasure re-auth is refused too: both draw the account's one
// password re-auth budget, so a session gets no more guesses at the password
// than the sign-in form allows.
func TestDisableTOTP2FASpentBudgetRefusesTheSettingsReauth(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-budget-shared@example.com")
	enableTOTPForSettingsTest(t, &ctx)

	for attempt := range services.DefaultSettingsReauthAttemptsLimit {
		resp := sendDisableTOTP(t, ctx, "WrongPassword1")
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, disableTOTPInvalidKey, "wrong password, attempt "+strconv.Itoa(attempt+1))
	}

	resp := sendDisableTOTP(t, ctx, "StrongPass1")
	assertDisableTOTPRefused(t, resp, http.StatusTooManyRequests, disableTOTPRateLimitedKey, "correct password after the budget")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("a rate-limited disable turned 2FA off")
	}

	validate := settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/data-wipe/validate", url.Values{
		"password": {"StrongPass1"},
	}, map[string]string{"Accept": "application/json"})
	if validate.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("clear-data validate after the 2FA budget: status = %d, want 429 — the disable drew a budget of its own", validate.StatusCode)
	}
}

// TestSettingsReauthSpentBudgetRefusesTheTOTPDisable is the other half: a
// settings action spends the re-auth budget, refuses the correct password once
// it is spent, and the 2FA disable refuses the correct password too, with its
// own rate-limit answer, leaving 2FA on.
func TestSettingsReauthSpentBudgetRefusesTheTOTPDisable(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "settings-reauth-budget-shared@example.com")
	enableTOTPForSettingsTest(t, &ctx)

	validate := func(password string) *http.Response {
		return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/data-wipe/validate", url.Values{
			"password": {password},
		}, map[string]string{"Accept": "application/json"})
	}
	for attempt := range services.DefaultSettingsReauthAttemptsLimit {
		if resp := validate("WrongPassword1"); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("clear-data validate, wrong password %d: status = %d, want 401", attempt+1, resp.StatusCode)
		}
	}
	if resp := validate("StrongPass1"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("clear-data validate, correct password after the budget: status = %d, want 429", resp.StatusCode)
	}

	resp := sendDisableTOTP(t, ctx, "StrongPass1")
	assertDisableTOTPRefused(t, resp, http.StatusTooManyRequests, disableTOTPRateLimitedKey, "2FA disable after the settings re-auth budget was spent")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("a 2FA disable on a spent re-auth budget turned 2FA off")
	}
}

// TestDisableTOTP2FASuccessResetsTheReauthBudget spends all but one attempt,
// disables with the correct password, re-enables, and spends all but one
// attempt again: without the reset the second round trips the limiter early.
func TestDisableTOTP2FASuccessResetsTheReauthBudget(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-budget-reset@example.com")
	enableTOTPForSettingsTest(t, &ctx)

	for round := range 2 {
		for attempt := range services.DefaultSettingsReauthAttemptsLimit - 1 {
			resp := sendDisableTOTP(t, ctx, "WrongPassword1")
			assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, disableTOTPInvalidKey,
				"round "+strconv.Itoa(round+1)+", wrong password "+strconv.Itoa(attempt+1))
		}
		resp := sendDisableTOTP(t, ctx, "StrongPass1")
		assertDisableTOTPSucceeded(t, ctx, resp, "round "+strconv.Itoa(round+1)+", correct password")

		// The disable bumped auth_session_version: reload before re-enabling
		// so EnableTOTP and the next cookie carry the current version.
		ctx.refreshAuthCookie(t)
		enableTOTPForSettingsTest(t, &ctx)
	}
}

// TestDisableTOTP2FARefusedWriteDoesNotResetTheReauthBudget pins the order of
// the reset against the write: a correct password whose DisableTOTP is refused
// (a revocation bumped auth_session_version after the request loaded the user)
// must leave the settings.reauth count where it was. A callback on the disable's
// own UPDATE bumps the version inside its transaction, so the compare-and-set
// fails exactly once, after the password check has passed, and the rollback
// takes the bump with it.
func TestDisableTOTP2FARefusedWriteDoesNotResetTheReauthBudget(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-refused-write@example.com")
	enableTOTPForSettingsTest(t, &ctx)

	for attempt := range services.DefaultSettingsReauthAttemptsLimit - 1 {
		resp := sendDisableTOTP(t, ctx, "WrongPassword1")
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, disableTOTPInvalidKey, "wrong password, attempt "+strconv.Itoa(attempt+1))
	}

	const revokeBeforeDisable = "test:totp-disable-revoke-before-cas"
	var revoked atomic.Bool
	if err := ctx.database.Callback().Update().Before("gorm:update").Register(revokeBeforeDisable, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]any)
		if !ok {
			return
		}
		if _, disablesTOTP := updates["totp_enabled"]; !disablesTOTP || !revoked.CompareAndSwap(false, true) {
			return
		}
		if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET auth_session_version = auth_session_version + 1 WHERE id = ?", ctx.user.ID).Error; err != nil {
			t.Errorf("simulate the mid-request revocation: %v", err)
		}
	}); err != nil {
		t.Fatalf("register the revocation callback: %v", err)
	}
	t.Cleanup(func() { _ = ctx.database.Callback().Update().Remove(revokeBeforeDisable) })

	resp := sendDisableTOTP(t, ctx, "StrongPass1")
	if !revoked.Load() {
		t.Fatal("anchor: the correct-password request never reached DisableTOTP's write")
	}
	assertDisableTOTPRefused(t, resp, http.StatusInternalServerError, "failed to create session", "the compare-and-set refusal arm")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("a disable whose compare-and-set failed still turned 2FA off")
	}

	// Sign the same owner back in at the version it kept, from the same client
	// address.
	ctx.refreshAuthCookie(t)

	// One failure short of the limit was spent before the refused write. If that
	// write reset the count, this correct password would be accepted below.
	resp = sendDisableTOTP(t, ctx, "WrongPassword1")
	assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, disableTOTPInvalidKey, "the failure that reaches the limit")
	resp = sendDisableTOTP(t, ctx, "StrongPass1")
	assertDisableTOTPRefused(t, resp, http.StatusTooManyRequests, disableTOTPRateLimitedKey, "correct password after the refused write kept the count")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("a rate-limited disable turned 2FA off")
	}
}

// TestDisableTOTP2FAAcceptsAPasswordWithSurroundingWhitespace pins the trimmed
// legacy fallback the route shares with sign-in and every other settings
// re-auth: the fixture account's hash is of the trimmed value.
func TestDisableTOTP2FAAcceptsAPasswordWithSurroundingWhitespace(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-trimmed@example.com")
	enableTOTPForSettingsTest(t, &ctx)

	resp := sendDisableTOTP(t, ctx, "  StrongPass1\t")
	assertDisableTOTPSucceeded(t, ctx, resp, "password with surrounding whitespace")
}

// The disable also needs a second factor (OVW-047): the password alone, a
// wrong code or a malformed one leaves 2FA on; a current authenticator code
// turns it off. ASVS V6.4.4.
func TestDisableTOTP2FARequiresASecondFactorBesideThePassword(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-second-factor@example.com")
	// Without a stored code every recovery code is refused before the compare.
	mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)

	cases := []struct {
		label string
		code  string
	}{
		{label: "no code", code: ""},
		{label: "wrong authenticator code", code: invalidTOTPCodeForSkewWindow(t, disableTOTPFixtureSecret)},
		{label: "malformed code", code: "12ab"},
		{label: "wrong recovery code", code: "OVUM-AAAA-BBBB-CCCC"},
	}
	for _, testCase := range cases {
		resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", testCase.code)
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", testCase.label)
		if !totpEnabledInDatabase(t, ctx) {
			t.Fatalf("%s: the password alone turned 2FA off", testCase.label)
		}
	}

	resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", currentTOTPCode(t, disableTOTPFixtureSecret))
	assertDisableTOTPSucceeded(t, ctx, resp, "password and a current authenticator code")
}

// An authenticator code already claimed (here by a sign-in challenge in the
// same step) is refused as a replay and leaves 2FA on.
func TestDisableTOTP2FARefusesAReplayedAuthenticatorCode(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-replay@example.com")
	enableTOTPForSettingsTest(t, &ctx)

	var stored models.User
	if err := ctx.database.First(&stored, ctx.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	code := currentTOTPCode(t, disableTOTPFixtureSecret)
	valid, err := getTOTPServiceForTest(ctx.database).ValidateCode(context.Background(), ctx.user.ID, stored.TOTPSecret, code)
	if err != nil || !valid {
		t.Fatalf("anchor: the code must verify once before it can be replayed (valid=%v err=%v)", valid, err)
	}

	resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", code)
	assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "replayed authenticator code")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("a replayed authenticator code turned 2FA off")
	}
}

// A recovery code confirms the disable and is spent by it: the stored hash is
// cleared in the disable write, and the same code cannot confirm a later
// disable.
func TestDisableTOTP2FAWithTheRecoveryCodeSpendsIt(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-recovery@example.com")
	recoveryCode := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)

	resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", strings.ToLower(recoveryCode))
	assertDisableTOTPSucceeded(t, ctx, resp, "password and the recovery code")
	var reloaded models.User
	if err := ctx.database.First(&reloaded, ctx.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if reloaded.RecoveryCodeHash != "" {
		t.Fatal("the recovery code that confirmed the disable is still stored")
	}

	ctx.refreshAuthCookie(t)
	enableTOTPForSettingsTest(t, &ctx)
	resp = sendDisableTOTPWithCode(t, ctx, "StrongPass1", recoveryCode)
	assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "the spent recovery code")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("a spent recovery code turned 2FA off")
	}
}

// An authenticator-code disable leaves the recovery code alone.
func TestDisableTOTP2FAWithAnAuthenticatorCodeKeepsTheRecoveryCode(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-keeps-recovery@example.com")
	mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)

	resp := sendDisableTOTP(t, ctx, "StrongPass1")
	assertDisableTOTPSucceeded(t, ctx, resp, "password and a current authenticator code")
	var reloaded models.User
	if err := ctx.database.First(&reloaded, ctx.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if reloaded.RecoveryCodeHash == "" {
		t.Fatal("an authenticator-code disable spent the recovery code")
	}
}

// Wrong codes draw the sign-in "totp" budget; once it is spent even a correct
// code is refused with 429 and 2FA stays on. Malformed codes are refused
// before the budget and do not draw it.
func TestDisableTOTP2FACodeBudgetExhaustedRefusesTheCorrectCode(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-code-budget@example.com")
	recoveryCode := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)

	for attempt := range services.DefaultTOTPAttemptsLimit + 1 {
		resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", "not-a-code")
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "malformed code, attempt "+strconv.Itoa(attempt+1))
	}

	wrongCode := invalidTOTPCodeForSkewWindow(t, disableTOTPFixtureSecret)
	for attempt := range services.DefaultTOTPAttemptsLimit {
		resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", wrongCode)
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "wrong code, attempt "+strconv.Itoa(attempt+1))
	}

	for _, correct := range []struct{ label, code string }{
		{label: "correct authenticator code after the budget", code: currentTOTPCode(t, disableTOTPFixtureSecret)},
		{label: "correct recovery code after the budget", code: recoveryCode},
	} {
		resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", correct.code)
		assertDisableTOTPRefused(t, resp, http.StatusTooManyRequests, disableTOTPRateLimitedKey, correct.label)
		if !totpEnabledInDatabase(t, ctx) {
			t.Fatalf("%s: turned 2FA off", correct.label)
		}
	}
}

// The HTMX answer to a recovery-code disable says the code is spent and points
// at a new one; an authenticator-code disable carries no such pointer.
func TestDisableTOTP2FAPanelPointsAtANewRecoveryCodeOnlyWhenOneWasSpent(t *testing.T) {
	for _, testCase := range []struct {
		label       string
		useRecovery bool
		wantPointer bool
		emailPrefix string
	}{
		{label: "recovery code", useRecovery: true, wantPointer: true, emailPrefix: "totp-panel-recovery"},
		{label: "authenticator code", useRecovery: false, wantPointer: false, emailPrefix: "totp-panel-authenticator"},
	} {
		t.Run(testCase.label, func(t *testing.T) {
			ctx := newTOTPSettingsContext(t, testCase.emailPrefix+"@example.com")
			recoveryCode := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
			enableTOTPForSettingsTest(t, &ctx)
			code := currentTOTPCode(t, disableTOTPFixtureSecret)
			if testCase.useRecovery {
				code = recoveryCode
			}
			resp := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, disableTOTPPath, url.Values{
				"password": {"StrongPass1"},
				"code":     {code},
			}, map[string]string{"Accept-Language": "en", "HX-Request": "true"})
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			body := mustReadBodyString(t, resp.Body)
			if !strings.Contains(body, "data-settings-2fa-disabled") {
				t.Fatal("anchor: the disabled panel did not render")
			}
			if got := strings.Contains(body, "data-settings-2fa-recovery-code-spent"); got != testCase.wantPointer {
				t.Fatalf("recovery-code pointer present = %v, want %v", got, testCase.wantPointer)
			}
		})
	}
}

const regenerateRecoveryCodePath = "/api/v1/users/current/recovery-code"

func sendRegenerateRecoveryCode(t *testing.T, ctx settingsSecurityTestContext, form url.Values) *http.Response {
	t.Helper()
	return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, regenerateRecoveryCodePath, form,
		map[string]string{"Accept-Language": "en", "Accept": "application/json"})
}

func storedRecoveryCodeHash(t *testing.T, ctx settingsSecurityTestContext) string {
	t.Helper()
	var reloaded models.User
	if err := ctx.database.First(&reloaded, ctx.user.ID).Error; err != nil {
		t.Fatalf("reload user: %v", err)
	}
	return reloaded.RecoveryCodeHash
}

// With 2FA on, the password alone must not mint a recovery code: the code turns
// 2FA off, so a password-only regeneration would strip the factor in two steps.
func TestRegenerateRecoveryCodeWithTwoFactorOnTakesTheSecondFactor(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "recovery-regen-2fa@example.com")
	recoveryCode := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)
	before := storedRecoveryCodeHash(t, ctx)

	for _, testCase := range []struct {
		label string
		code  string
	}{
		{label: "no code", code: ""},
		{label: "wrong authenticator code", code: "000000"},
		{label: "wrong recovery code", code: "OVUM-AAAA-BBBB-CCCC"},
	} {
		resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {testCase.code}})
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", testCase.label)
		if storedRecoveryCodeHash(t, ctx) != before {
			t.Fatalf("%s: the recovery code was rotated without the second factor", testCase.label)
		}
	}

	resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {recoveryCode}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("current recovery code: status = %d, want 200", resp.StatusCode)
	}
	if storedRecoveryCodeHash(t, ctx) == before {
		t.Fatal("current recovery code: the code was not rotated")
	}

	ctx.refreshAuthCookie(t)
	rotated := storedRecoveryCodeHash(t, ctx)
	resp = sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {currentTOTPCode(t, disableTOTPFixtureSecret)}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticator code: status = %d, want 200", resp.StatusCode)
	}
	if storedRecoveryCodeHash(t, ctx) == rotated {
		t.Fatal("authenticator code: the code was not rotated")
	}
}

// A regeneration whose compare-and-set write is refused (a revocation landed
// mid-request) proved nothing lasting: neither the settings.reauth count nor
// the totp count it booked is forgiven. Both budgets reset only after commit.
func TestRegenerateRecoveryCodeRefusedWriteKeepsBothBudgets(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "recovery-regen-refused-write@example.com")
	mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)
	before := storedRecoveryCodeHash(t, ctx)
	wrongCode := invalidTOTPCodeForSkewWindow(t, disableTOTPFixtureSecret)

	for attempt := range services.DefaultSettingsReauthAttemptsLimit - 1 {
		resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"WrongPassword1"}, "code": {wrongCode}})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong password, attempt %d: status = %d, want 401", attempt+1, resp.StatusCode)
		}
	}
	for attempt := range services.DefaultTOTPAttemptsLimit - 1 {
		resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {wrongCode}})
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "wrong code, attempt "+strconv.Itoa(attempt+1))
	}

	const revokeBeforeRotation = "test:recovery-regen-revoke-before-cas"
	var revoked atomic.Bool
	if err := ctx.database.Callback().Update().Before("gorm:update").Register(revokeBeforeRotation, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]any)
		if !ok {
			return
		}
		if _, rotates := updates["recovery_code_hash"]; !rotates || !revoked.CompareAndSwap(false, true) {
			return
		}
		if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET auth_session_version = auth_session_version + 1 WHERE id = ?", ctx.user.ID).Error; err != nil {
			t.Errorf("simulate the mid-request revocation: %v", err)
		}
	}); err != nil {
		t.Fatalf("register the revocation callback: %v", err)
	}
	t.Cleanup(func() { _ = ctx.database.Callback().Update().Remove(revokeBeforeRotation) })

	resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {currentTOTPCode(t, disableTOTPFixtureSecret)}})
	if !revoked.Load() {
		t.Fatal("anchor: the correct request never reached the rotation write")
	}
	if resp.StatusCode == http.StatusOK || storedRecoveryCodeHash(t, ctx) != before {
		t.Fatalf("a rotation whose compare-and-set failed answered %d or changed the code", resp.StatusCode)
	}
	ctx.refreshAuthCookie(t)

	// One short of each limit was booked before the refused write. Had it reset
	// either count, the correct request after the limiting failure would pass.
	resp = sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {wrongCode}})
	assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "the code failure that reaches the totp limit")
	resp = sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {currentTOTPCode(t, disableTOTPFixtureSecret)}})
	assertDisableTOTPRefused(t, resp, http.StatusTooManyRequests, disableTOTPRateLimitedKey, "correct code after the refused write kept the totp count")
	resp = sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"WrongPassword1"}, "code": {wrongCode}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the password failure that reaches the reauth limit: status = %d, want 401", resp.StatusCode)
	}
	resp = sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {currentTOTPCode(t, disableTOTPFixtureSecret)}})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("correct password after the refused write: status = %d, want 429 (reauth count kept)", resp.StatusCode)
	}
	if storedRecoveryCodeHash(t, ctx) != before {
		t.Fatal("a rate-limited regeneration rotated the recovery code")
	}
}

// The positive anchor for the rule above: without 2FA the regeneration keeps
// taking the password alone.
func TestRegenerateRecoveryCodeWithTwoFactorOffTakesThePasswordAlone(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "recovery-regen-no-2fa@example.com")
	mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	before := storedRecoveryCodeHash(t, ctx)

	resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if storedRecoveryCodeHash(t, ctx) == before {
		t.Fatal("the code was not rotated")
	}
}

// A setup cookie minted while 2FA was off must not replace the enrolled secret
// once 2FA is on: that would swap the factor with the password alone.
func TestTOTPEnrollmentRefusesToReplaceAnEnabledFactor(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-reenroll-over-enabled@example.com")
	key, err := getTOTPServiceForTest(ctx.database).GenerateSetupKey("Ovumcy", ctx.user.Email)
	if err != nil {
		t.Fatalf("GenerateSetupKey: %v", err)
	}
	setupCookie := sealTOTPSetupCookieForTest(t, []byte("test-secret-key"), ctx.user.ID, key.Secret())
	enableTOTPForSettingsTest(t, &ctx)
	before := totpStateForUser(t, ctx, ctx.user.ID).TOTPSecret

	code, err := totp.GenerateCode(key.Secret(), time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	resp := totpEnrollmentRequest(t, ctx, code, setupCookie)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", resp.StatusCode)
	}
	if totpStateForUser(t, ctx, ctx.user.ID).TOTPSecret != before {
		t.Fatal("the enrolled secret was replaced")
	}
}

// With no TOTP enrolled there is no second factor to prove: the disable stays
// the no-op it was, and the recovery code sent with it is not spent.
func TestDisableTOTP2FAWithoutTwoFactorDoesNotSpendTheRecoveryCode(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-not-enrolled@example.com")
	recoveryCode := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	before := storedRecoveryCodeHash(t, ctx)

	resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", recoveryCode)
	assertDisableTOTPSucceeded(t, ctx, resp, "disable with no 2FA enrolled")
	if storedRecoveryCodeHash(t, ctx) != before {
		t.Fatal("the recovery code was spent on an account with no 2FA")
	}
}

// The regeneration form asks for the second factor exactly when 2FA is on.
func TestRecoveryCodeFormAsksForTheSecondFactorOnlyWithTwoFactorOn(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "recovery-form-second-factor@example.com")
	fieldCount := func() int {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/settings", nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", ctx.authCookie)
		response, err := ctx.app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET /settings: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		root := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
		forms := htmlFindElements(root, formWithAttr("hx-post", regenerateRecoveryCodePath))
		if len(forms) != 1 {
			t.Fatalf("recovery-code forms = %d, want 1", len(forms))
		}
		return len(htmlFindElements(forms[0], func(node *html.Node) bool {
			return node.Type == html.ElementNode && htmlHasAttr(node, "data-settings-recovery-code-second-factor") && htmlAttr(node, "name") == "code"
		}))
	}
	if got := fieldCount(); got != 0 {
		t.Fatalf("2FA off: second-factor fields = %d, want 0", got)
	}
	enableTOTPForSettingsTest(t, &ctx)
	if got := fieldCount(); got != 1 {
		t.Fatalf("2FA on: second-factor fields = %d, want 1", got)
	}
}

// Regeneration draws the same code budget: once wrong codes spend it, the
// correct code is refused too and the recovery code is not rotated.
func TestRegenerateRecoveryCodeCodeBudgetExhaustedRefusesTheCorrectCode(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "recovery-regen-code-budget@example.com")
	mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)
	before := storedRecoveryCodeHash(t, ctx)

	wrongCode := invalidTOTPCodeForSkewWindow(t, disableTOTPFixtureSecret)
	for attempt := range services.DefaultTOTPAttemptsLimit {
		resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {wrongCode}})
		assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "wrong code, attempt "+strconv.Itoa(attempt+1))
	}
	resp := sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {currentTOTPCode(t, disableTOTPFixtureSecret)}})
	assertDisableTOTPRefused(t, resp, http.StatusTooManyRequests, disableTOTPRateLimitedKey, "correct code after the budget")
	if storedRecoveryCodeHash(t, ctx) != before {
		t.Fatal("the recovery code was rotated after the code budget was spent")
	}
}

// A storage fault while claiming the authenticator code's step is a server
// error on both routes that check the code, and nothing is written.
func TestSecondFactorClaimFaultAnswersAServerErrorAndWritesNothing(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "second-factor-claim-fault@example.com")
	mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)
	before := storedRecoveryCodeHash(t, ctx)

	const refuseClaim = "test:second-factor-refuse-step-claim"
	var refused atomic.Int32
	if err := ctx.database.Callback().Update().Before("gorm:update").Register(refuseClaim, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]any)
		if !ok {
			return
		}
		if _, claimsStep := updates["totp_last_used_step"]; !claimsStep || len(updates) != 1 {
			return
		}
		refused.Add(1)
		_ = tx.AddError(gorm.ErrInvalidDB)
	}); err != nil {
		t.Fatalf("register the claim-refusing callback: %v", err)
	}
	t.Cleanup(func() { _ = ctx.database.Callback().Update().Remove(refuseClaim) })

	resp := sendDisableTOTP(t, ctx, "StrongPass1")
	assertDisableTOTPRefused(t, resp, http.StatusInternalServerError, "totp internal error", "disable with a failing step claim")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("a disable whose code could not be claimed turned 2FA off")
	}

	resp = sendRegenerateRecoveryCode(t, ctx, url.Values{"password": {"StrongPass1"}, "code": {currentTOTPCode(t, disableTOTPFixtureSecret)}})
	assertDisableTOTPRefused(t, resp, http.StatusInternalServerError, "totp internal error", "regeneration with a failing step claim")
	if storedRecoveryCodeHash(t, ctx) != before {
		t.Fatal("a regeneration whose code could not be claimed rotated the recovery code")
	}
	if refused.Load() != 2 {
		t.Fatalf("anchor: the step claim was refused %d times, want 2", refused.Load())
	}
}

// A JSON body whose code is not a string is refused as an invalid code, after
// the password, and rotates nothing.
func TestRegenerateRecoveryCodeRefusesACodeOfTheWrongJSONType(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "recovery-regen-code-type@example.com")
	mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	enableTOTPForSettingsTest(t, &ctx)
	before := storedRecoveryCodeHash(t, ctx)

	request := httptest.NewRequest(http.MethodPost, regenerateRecoveryCodePath, strings.NewReader(`{"password":"StrongPass1","code":123456}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-CSRF-Token", ctx.csrfToken)
	request.Header.Set("Cookie", settingsCookieHeader(ctx.authCookie, ctx.csrfCookie))
	bindDayWriteForTest(t, request, ctx.user.ID)
	resp, err := ctx.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("regeneration request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	assertDisableTOTPRefused(t, resp, http.StatusUnauthorized, "totp invalid code", "a numeric code")
	if storedRecoveryCodeHash(t, ctx) != before {
		t.Fatal("the recovery code was rotated on a code of the wrong type")
	}
}

// A disable the store refuses answers an error and leaves 2FA on.
func TestDisableTOTP2FASurfacesAStoreFailure(t *testing.T) {
	ctx := newTOTPSettingsContext(t, "totp-disable-store-failure@example.com")
	enableTOTPForSettingsTest(t, &ctx)
	if err := ctx.database.Exec(`CREATE TRIGGER refuse_totp_disable BEFORE UPDATE OF totp_enabled ON users BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatalf("create the refusing trigger: %v", err)
	}

	assertDisableTOTPRefused(t, sendDisableTOTP(t, ctx, "StrongPass1"), totpInternalErrorSpec().Status, totpInternalErrorSpec().Key, "a refused store write")
	if !totpEnabledInDatabase(t, ctx) {
		t.Fatal("2FA is off after a disable that failed")
	}
}
