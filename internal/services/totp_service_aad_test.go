package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/pquerna/otp/totp"
)

func nowForTOTPTest() time.Time { return time.Now() }

// A users.totp_secret ciphertext as a pre-aad Ovumcy revision actually wrote
// it: sealed with nil aad, base64url-framed, recorded rather than re-derived.
// The same bytes are the legacy half of the back-compat fixture in
// internal/security/field_crypto_golden_test.go, which pins the HKDF labels
// and the nonce||ciphertext layout; they are repeated here because a test
// fixture in one package's _test.go is invisible to another package. If this
// value stops opening through the migration's door, key derivation or framing
// has changed and every 2FA-enabled account upgraded from that revision would
// lose their second factor — fix the regression, do not regenerate the constant.
const (
	legacyTOTPSecretKey  = "golden-backcompat-secret-key-0123456789"
	legacyTOTPRawSecret  = "JBSWY3DPEHPK3PXP"
	legacyTOTPCiphertext = "qqd8hcE4OAzAXieRHELQMKshSBcewFcPLCu4Lb0CCOv_BV1UQuUNHSJyTLE"
	legacyTOTPOwnerID    = 42
)

// TestTOTPService_ValidateCode_RejectsCiphertextFromAnotherUser is the
// runtime contract test for Finding #2 (encrypted TOTP secret was not
// bound to the user_id). Before aad binding, an attacker with database
// write privilege could substitute user A's totp_secret ciphertext into
// user B's row and pass 2FA for B using their own authenticator. After
// the fix, EncryptField binds the ciphertext to aad="ovumcy.field.totp_secret:<userID>"
// and DecryptField under a different aad fails to open.
func TestTOTPService_ValidateCode_RejectsCiphertextFromAnotherUser(t *testing.T) {
	repo := &stubTOTPUserRepo{}
	secretKey := []byte("test-secret-key-32-bytes-padding!")
	svc := NewTOTPService(repo, secretKey, nil)

	// Enroll user 1 and capture their persisted ciphertext.
	keyOne, err := svc.GenerateSetupKey("Ovumcy", "user1@example.com")
	if err != nil {
		t.Fatalf("GenerateSetupKey user 1: %v", err)
	}
	if err := svc.EnableTOTP(context.Background(), 1, 1, keyOne.Secret(), pastEnrollmentStep()); err != nil {
		t.Fatalf("EnableTOTP user 1: %v", err)
	}
	user1Ciphertext := repo.updatedSecret

	// A code derived from user 1's authenticator is what the attacker has.
	user1Code, err := totp.GenerateCode(keyOne.Secret(), nowForTOTPTest())
	if err != nil {
		t.Fatalf("GenerateCode user 1: %v", err)
	}

	// Validating user 1 with user 1's ciphertext + user 1's code succeeds.
	if valid, err := svc.ValidateCode(context.Background(), 1, user1Ciphertext, user1Code); err != nil || !valid {
		t.Fatalf("baseline: ValidateCode(1, user1Ciphertext, user1Code) = (%v, %v), want (true, nil)", valid, err)
	}

	// Now simulate the cross-row swap: user 2's row was rewritten by an
	// attacker to carry user 1's ciphertext. With aad binding, DecryptField
	// fails to open the ciphertext under aad="ovumcy.field.totp_secret:2",
	// so ValidateCode for user 2 must surface a decrypt error and refuse
	// the login. The attacker's TOTP code, which would have been valid for
	// user 1, must not be acceptable for user 2.
	user1FreshCode, err := totp.GenerateCode(keyOne.Secret(), nowForTOTPTest())
	if err != nil {
		t.Fatalf("GenerateCode user 1 fresh: %v", err)
	}
	valid, err := svc.ValidateCode(context.Background(), 2, user1Ciphertext, user1FreshCode)
	if err == nil {
		t.Fatal("ValidateCode(2, user1Ciphertext, ...) must return a decrypt error after the aad swap is rejected")
	}
	if valid {
		t.Error("ValidateCode accepted a cross-user ciphertext swap; aad binding is not enforced")
	}
}

// TestTOTPService_ValidateCode_RefusesALegacyUnboundCiphertext pins that the
// sign-in check no longer opens the pre-aad format, even for the right owner
// and a right code: a value that opens for any row is exactly what the binding
// exists to refuse. The boot-time rebinder converts such a row first; one it
// could not convert stays refused, and nothing is claimed or written.
func TestTOTPService_ValidateCode_RefusesALegacyUnboundCiphertext(t *testing.T) {
	repo := &stubTOTPUserRepo{}
	svc := NewTOTPService(repo, []byte(legacyTOTPSecretKey), nil)

	code, err := totp.GenerateCode(legacyTOTPRawSecret, nowForTOTPTest())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	valid, err := svc.ValidateCode(context.Background(), legacyTOTPOwnerID, legacyTOTPCiphertext, code)
	if !errors.Is(err, ErrTOTPSecretDecrypt) || valid {
		t.Fatalf("ValidateCode on a legacy ciphertext = (%v, %v), want (false, ErrTOTPSecretDecrypt)", valid, err)
	}
	if repo.updateTOTPCalled || repo.lastClaimStep != 0 {
		t.Fatal("a refused legacy ciphertext must claim no step and write nothing")
	}
	if svc.Verifiable(models.User{ID: legacyTOTPOwnerID, TOTPEnabled: true, TOTPSecret: legacyTOTPCiphertext}) {
		t.Fatal("a legacy ciphertext must read as an unverifiable second factor")
	}
}
