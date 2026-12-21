package services

import (
	"errors"
	"testing"
	"time"
)

// TestPasswordResetSecondFactorClaimIsBoundToForcedPurposes pins the minting
// and parsing rules of the f2 claim: a known factor rides only on a forced
// purpose, an unknown one is refused, and a parsed token hands the factor back.
func TestPasswordResetSecondFactorClaimIsBoundToForcedPurposes(t *testing.T) {
	t.Parallel()
	secret := []byte("test-secret-second-factor-claim")
	now := time.Date(2026, time.December, 21, 10, 0, 0, 0, time.UTC)
	build := func(purpose string, factor string) (string, error) {
		return BuildPasswordResetTokenAfterSecondFactor(secret, 42, "stored-hash", 1, testSessionEpoch, purpose, factor, 10*time.Minute, now)
	}

	for _, purpose := range []string{PasswordResetTokenPurposeForcedLocal, PasswordResetTokenPurposeForcedOIDC} {
		for _, factor := range []string{"", PasswordResetSecondFactorAuthenticator, PasswordResetSecondFactorRecoveryCode} {
			token, err := build(purpose, factor)
			if err != nil {
				t.Fatalf("%s/%q: build: %v", purpose, factor, err)
			}
			claims, err := ParsePasswordResetToken(secret, token, now)
			if err != nil || claims.SecondFactor != factor {
				t.Fatalf("%s/%q: parsed %+v, %v", purpose, factor, claims, err)
			}
		}
	}
	if _, err := build(PasswordResetTokenPurposeRecovery, PasswordResetSecondFactorAuthenticator); !errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("a factor on a recovery token must be refused, got %v", err)
	}
	if _, err := build(PasswordResetTokenPurposeForcedLocal, "sms"); !errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("an unknown factor must be refused, got %v", err)
	}

	token, err := BuildPasswordResetToken(secret, 42, "stored-hash", 1, testSessionEpoch, PasswordResetTokenPurposeRecovery, 10*time.Minute, now)
	if err != nil {
		t.Fatalf("build recovery token: %v", err)
	}
	claims, err := ParsePasswordResetToken(secret, token, now)
	if err != nil {
		t.Fatalf("parse recovery token: %v", err)
	}
	claims.SecondFactor = PasswordResetSecondFactorRecoveryCode
	signed, err := signPasswordResetClaims(secret, claims)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err := ParsePasswordResetToken(secret, signed, now); !errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("a signed recovery token naming a factor must be refused at parse, got %v", err)
	}
}
