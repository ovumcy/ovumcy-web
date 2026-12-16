package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

const totpDisableTestKey = "test-secret-key-32-bytes-padding!"

func TestDisableTOTPRefusesWithoutAProofForTheSameAccount(t *testing.T) {
	for _, testCase := range []struct {
		label string
		proof TOTPDisableProof
	}{
		{label: "zero proof", proof: TOTPDisableProof{}},
		{label: "proof for another account", proof: TOTPDisableProof{verified: true, userID: 7}},
	} {
		repo := &stubTOTPUserRepo{}
		svc := NewTOTPService(repo, []byte(totpDisableTestKey), nil)
		if err := svc.DisableTOTP(context.Background(), 99, 1, testCase.proof); !errors.Is(err, ErrTOTPDisableUnproven) {
			t.Fatalf("%s: err = %v, want ErrTOTPDisableUnproven", testCase.label, err)
		}
		if repo.updateTOTPCalled {
			t.Fatalf("%s: DisableTOTP wrote without a proof", testCase.label)
		}
	}
}

func TestDisableTOTPWithARecoveryCodeProofSpendsTheCode(t *testing.T) {
	repo := &stubTOTPUserRepo{}
	svc := NewTOTPService(repo, []byte(totpDisableTestKey), nil)
	if err := svc.DisableTOTP(context.Background(), 99, 1, TOTPDisableProof{verified: true, userID: 99, recoveryCodeUsed: true}); err != nil {
		t.Fatalf("DisableTOTP: %v", err)
	}
	if !repo.recoveryCodeConsumed {
		t.Fatal("a recovery-code disable did not go through the write that spends the code")
	}

	repo = &stubTOTPUserRepo{}
	svc = NewTOTPService(repo, []byte(totpDisableTestKey), nil)
	if err := svc.DisableTOTP(context.Background(), 99, 1, TOTPDisableProof{verified: true, userID: 99}); err != nil {
		t.Fatalf("DisableTOTP: %v", err)
	}
	if !repo.updateTOTPCalled || repo.recoveryCodeConsumed {
		t.Fatal("an authenticator-code disable must clear TOTP and leave the recovery code")
	}
}

func TestVerifyDisableSecondFactorWithTheRecoveryCode(t *testing.T) {
	code, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	user := models.User{ID: 42, TOTPEnabled: true, RecoveryCodeHash: hash}
	attempt := ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}
	svc := NewTOTPService(&stubTOTPUserRepo{}, []byte(totpDisableTestKey), nil)

	if _, err := svc.VerifyDisableSecondFactor(context.Background(), []byte(totpDisableTestKey), ReauthAttempt{ClientKey: "client", UserID: 7, Now: attempt.Now}, user, code); !errors.Is(err, ErrTOTPDisableUnproven) {
		t.Fatalf("attempt for another account: err = %v, want ErrTOTPDisableUnproven", err)
	}

	proof, err := svc.VerifyDisableSecondFactor(context.Background(), []byte(totpDisableTestKey), attempt, user, code)
	if err != nil {
		t.Fatalf("correct recovery code: %v", err)
	}
	if !proof.RecoveryCodeUsed() || proof.userID != 42 || !proof.verified {
		t.Fatalf("proof = %+v, want a verified recovery-code proof for account 42", proof)
	}

	spent := user
	spent.RecoveryCodeHash = ""
	if _, err := svc.VerifyDisableSecondFactor(context.Background(), []byte(totpDisableTestKey), attempt, spent, code); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("spent recovery code: err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
}

func TestVerifyDisableSecondFactorBudget(t *testing.T) {
	_, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	user := models.User{ID: 42, TOTPEnabled: true, RecoveryCodeHash: hash}
	attempt := ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}
	svc := NewTOTPService(&stubTOTPUserRepo{}, []byte(totpDisableTestKey), nil)
	key := []byte(totpDisableTestKey)

	for range DefaultTOTPAttemptsLimit + 1 {
		if _, err := svc.VerifyDisableSecondFactor(context.Background(), key, attempt, user, "not a code"); !errors.Is(err, ErrTOTPDisableCodeMalformed) {
			t.Fatalf("malformed code: err = %v, want ErrTOTPDisableCodeMalformed", err)
		}
	}
	for attemptIndex := range DefaultTOTPAttemptsLimit {
		if _, err := svc.VerifyDisableSecondFactor(context.Background(), key, attempt, user, "OVUM-AAAA-BBBB-CCCC"); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
			t.Fatalf("wrong code %d: err = %v, want ErrTOTPDisableCodeInvalid (malformed codes must not draw the budget)", attemptIndex+1, err)
		}
	}
	if _, err := svc.VerifyDisableSecondFactor(context.Background(), key, attempt, user, "123456"); !errors.Is(err, ErrTOTPRateLimited) {
		t.Fatalf("after the budget: err = %v, want ErrTOTPRateLimited", err)
	}
}

// A secret sealed under a key this instance no longer holds matches no
// authenticator code, so the recovery code is the owner's only way off it;
// with that spent too, only the operator's full reset remains.
func TestVerifyDisableSecondFactorOnAnUnverifiableSecretTakesOnlyTheRecoveryCode(t *testing.T) {
	code, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	sealed, err := security.EncryptField("JBSWY3DPEHPK3PXP", []byte("another-instance-key-32-bytes-ok"), aadForTOTPSecret(42))
	if err != nil {
		t.Fatalf("EncryptField: %v", err)
	}
	user := models.User{ID: 42, TOTPEnabled: true, TOTPSecret: sealed, RecoveryCodeHash: hash}
	attempt := ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}
	key := []byte(totpDisableTestKey)
	svc := NewTOTPService(&stubTOTPUserRepo{}, key, nil)
	if !svc.Unverifiable(user) {
		t.Fatal("fixture: the sealed secret must be unverifiable under this instance's key")
	}

	if _, err := svc.VerifyDisableSecondFactor(context.Background(), key, attempt, user, "123456"); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("authenticator code on an unverifiable secret: err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
	proof, err := svc.VerifyDisableSecondFactor(context.Background(), key, attempt, user, code)
	if err != nil || !proof.RecoveryCodeUsed() {
		t.Fatalf("recovery code on an unverifiable secret: proof = %+v, err = %v, want a recovery-code proof", proof, err)
	}

	spent := user
	spent.RecoveryCodeHash = ""
	if _, err := svc.VerifyDisableSecondFactor(context.Background(), key, attempt, spent, code); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("spent recovery code on an unverifiable secret: err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
}
