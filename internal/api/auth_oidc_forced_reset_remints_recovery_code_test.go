package api

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"testing"
)

// TestOIDCForcedResetChallengeLogsTheRecoveryCodeItSpends pins the audit line
// for the spend at the SSO forced-reset challenge, like the other two spend
// sites: answered with the recovery code it logs recovery_code_consumed;
// answered with the authenticator it does not (the control). Not parallel: it
// captures the process-wide log writer.
func TestOIDCForcedResetChallengeLogsTheRecoveryCodeItSpends(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)

	for _, withRecoveryCode := range []bool{true, false} {
		stub := newStubOIDCWorkflowService(true)
		app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{cookieSecure: true, oidcService: stub, auditLogEnabled: true})
		user := createOnboardingTestUser(t, database, "sso-forced-reset-audit@example.com", "StrongPass1", true)
		f := &forcedOIDCResetChallenge{app: app, database: database, stub: stub, user: user}
		f.rawSecret = setupTOTPForUser(t, database, user.ID, []byte(testHandlerSecretKey))
		f.recoveryCode = mustSetRecoveryCodeForUser(t, database, user.ID)
		f.flagForReset(t)
		pending := f.pendingFromCallback(t)
		code := f.currentCode(t)
		if withRecoveryCode {
			code = f.recoveryCode
		}

		var out bytes.Buffer
		log.SetOutput(&out)
		assertForcedResetChallengePassed(t, f.submit(t, pending, code))
		log.SetOutput(originalWriter)

		logged := strings.Contains(out.String(), `action="auth.2fa" outcome="recovery_code_consumed"`)
		if logged != withRecoveryCode {
			t.Fatalf("recovery code answer=%v: recovery_code_consumed logged=%v\n%s", withRecoveryCode, logged, out.String())
		}
	}
}

// TestOIDCForcedResetAnsweredWithTheRecoveryCodeIssuesANewOne pins the one
// forced reset of a two-factor account that does mint a recovery code: the SSO
// sign-in's second-factor challenge was answered with the recovery code, which
// that challenge spent. The second factor was proven on this path, so the reset
// re-issues a code instead of leaving the owner with none. Answered with the
// authenticator, the same reset keeps the stored code (the control).
func TestOIDCForcedResetAnsweredWithTheRecoveryCodeIssuesANewOne(t *testing.T) {
	t.Parallel()

	t.Run("recovery code at the challenge", func(t *testing.T) {
		t.Parallel()
		f := newForcedOIDCResetChallenge(t)
		resetCookie := assertForcedResetChallengePassed(t, f.submit(t, f.pendingFromCallback(t), f.recoveryCode))
		if f.storedUser(t).RecoveryCodeHash != "" {
			t.Fatal("expected the challenge to spend the recovery code")
		}

		response := redeemResetCookie(t, f.app, secureWireName(t, resetPasswordCookieName), resetCookie, "EvenStronger2")
		defer func() { _ = response.Body.Close() }()
		assertStatusCode(t, response, http.StatusOK)

		reveal := responseCookie(response.Cookies(), secureWireName(t, recoveryCodeCookieName))
		if reveal == nil || strings.TrimSpace(reveal.Value) == "" {
			t.Fatalf("expected a %s reveal cookie after a reset whose challenge spent the code", recoveryCodeCookieName)
		}
		if body := mustReadBodyString(t, response.Body); !strings.Contains(body, "/recovery-code") {
			t.Fatalf("expected the answer to point at the reveal, got %q", body)
		}
		after := f.storedUser(t)
		if after.RecoveryCodeHash == "" {
			t.Fatal("expected the reset to store a new recovery code")
		}
		if after.RecoveryCodeRevealedAt != nil {
			t.Fatal("expected the new code's one-time reveal to be armed")
		}
		if !after.TOTPEnabled || after.MustChangePassword {
			t.Fatalf("expected two-factor kept on and the flag cleared: totp=%v must_change=%v", after.TOTPEnabled, after.MustChangePassword)
		}
	})

	t.Run("authenticator code at the challenge", func(t *testing.T) {
		t.Parallel()
		f := newForcedOIDCResetChallenge(t)
		resetCookie := assertForcedResetChallengePassed(t, f.submit(t, f.pendingFromCallback(t), f.currentCode(t)))
		priorHash := f.storedUser(t).RecoveryCodeHash
		if priorHash == "" {
			t.Fatal("expected an authenticator answer to leave the recovery code in place")
		}

		response := redeemResetCookie(t, f.app, secureWireName(t, resetPasswordCookieName), resetCookie, "EvenStronger2")
		defer func() { _ = response.Body.Close() }()
		assertStatusCode(t, response, http.StatusOK)

		if reveal := responseCookie(response.Cookies(), secureWireName(t, recoveryCodeCookieName)); reveal != nil && strings.TrimSpace(reveal.Value) != "" {
			t.Fatalf("did not expect a %s reveal cookie when the owner's code is still stored", recoveryCodeCookieName)
		}
		if got := f.storedUser(t).RecoveryCodeHash; got != priorHash {
			t.Fatal("expected the reset to keep the stored recovery code")
		}
	})
}
