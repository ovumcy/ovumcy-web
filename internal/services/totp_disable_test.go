package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/pquerna/otp/totp"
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

func TestSpendRecoveryCodeForForcedResetSpendsOnlyARecoveryCodeProof(t *testing.T) {
	ctx := context.Background()
	for _, testCase := range []struct {
		label string
		proof TOTPDisableProof
		err   error
	}{
		{label: "zero proof", proof: TOTPDisableProof{}, err: ErrTOTPDisableUnproven},
		{label: "proof for another account", proof: TOTPDisableProof{verified: true, userID: 7}, err: ErrTOTPDisableUnproven},
	} {
		repo := &stubTOTPUserRepo{}
		svc := NewTOTPService(repo, []byte(totpDisableTestKey), nil)
		if _, err := svc.SpendRecoveryCodeForForcedReset(ctx, 99, 3, testCase.proof); !errors.Is(err, testCase.err) {
			t.Fatalf("%s: err = %v, want %v", testCase.label, err, testCase.err)
		}
		if repo.recoveryCodeConsumed {
			t.Fatalf("%s: spent a code without a proof", testCase.label)
		}
	}

	repo := &stubTOTPUserRepo{}
	svc := NewTOTPService(repo, []byte(totpDisableTestKey), nil)
	version, err := svc.SpendRecoveryCodeForForcedReset(ctx, 99, 3, TOTPDisableProof{verified: true, userID: 99})
	if err != nil || version != 3 || repo.recoveryCodeConsumed {
		t.Fatalf("authenticator proof: version=%d err=%v consumed=%t, want 3, nil, false", version, err, repo.recoveryCodeConsumed)
	}

	version, err = svc.SpendRecoveryCodeForForcedReset(ctx, 99, 3, TOTPDisableProof{verified: true, userID: 99, recoveryCodeUsed: true})
	if err != nil || version != 4 || !repo.recoveryCodeConsumed {
		t.Fatalf("recovery proof: version=%d err=%v consumed=%t, want 4, nil, true", version, err, repo.recoveryCodeConsumed)
	}

	repo = &stubTOTPUserRepo{updateErr: ErrAuthSessionVersionChanged}
	svc = NewTOTPService(repo, []byte(totpDisableTestKey), nil)
	if _, err := svc.SpendRecoveryCodeForForcedReset(ctx, 99, 3, TOTPDisableProof{verified: true, userID: 99, recoveryCodeUsed: true}); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("moved version: err = %v, want ErrAuthSessionVersionChanged", err)
	}
	repo = &stubTOTPUserRepo{updateErr: errors.New("disk")}
	svc = NewTOTPService(repo, []byte(totpDisableTestKey), nil)
	if _, err := svc.SpendRecoveryCodeForForcedReset(ctx, 99, 3, TOTPDisableProof{verified: true, userID: 99, recoveryCodeUsed: true}); !errors.Is(err, ErrTOTPUpdateFailed) {
		t.Fatalf("storage fault: err = %v, want ErrTOTPUpdateFailed", err)
	}
}

func TestVerifySecondFactorWithTheRecoveryCode(t *testing.T) {
	code, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	user := models.User{ID: 42, TOTPEnabled: true, RecoveryCodeHash: hash}
	attempt := ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}
	svc := NewTOTPService(&stubTOTPUserRepo{}, []byte(totpDisableTestKey), nil)

	if _, err := svc.VerifySecondFactor(context.Background(), []byte(totpDisableTestKey), ReauthAttempt{ClientKey: "client", UserID: 7, Now: attempt.Now}, user, code); !errors.Is(err, ErrTOTPDisableUnproven) {
		t.Fatalf("attempt for another account: err = %v, want ErrTOTPDisableUnproven", err)
	}

	proof, err := svc.VerifySecondFactor(context.Background(), []byte(totpDisableTestKey), attempt, user, code)
	if err != nil {
		t.Fatalf("correct recovery code: %v", err)
	}
	if !proof.RecoveryCodeUsed() || proof.userID != 42 || !proof.verified {
		t.Fatalf("proof = %+v, want a verified recovery-code proof for account 42", proof)
	}

	spent := user
	spent.RecoveryCodeHash = ""
	if _, err := svc.VerifySecondFactor(context.Background(), []byte(totpDisableTestKey), attempt, spent, code); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("spent recovery code: err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
}

func TestVerifySecondFactorBudget(t *testing.T) {
	_, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	user := models.User{ID: 42, TOTPEnabled: true, RecoveryCodeHash: hash}
	attempt := ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}
	svc := NewTOTPService(&stubTOTPUserRepo{}, []byte(totpDisableTestKey), nil)
	key := []byte(totpDisableTestKey)

	for range DefaultTOTPAttemptsLimit + 1 {
		if _, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, "not a code"); !errors.Is(err, ErrTOTPDisableCodeMalformed) {
			t.Fatalf("malformed code: err = %v, want ErrTOTPDisableCodeMalformed", err)
		}
	}
	for attemptIndex := range DefaultTOTPAttemptsLimit {
		if _, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, "OVUM-AAAA-BBBB-CCCC"); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
			t.Fatalf("wrong code %d: err = %v, want ErrTOTPDisableCodeInvalid (malformed codes must not draw the budget)", attemptIndex+1, err)
		}
	}
	if _, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, "123456"); !errors.Is(err, ErrTOTPRateLimited) {
		t.Fatalf("after the budget: err = %v, want ErrTOTPRateLimited", err)
	}
}

// A secret sealed under a key this instance no longer holds matches no
// authenticator code, so the recovery code is the owner's only way off it;
// with that spent too, only the operator's full reset remains.
func TestVerifySecondFactorOnAnUnverifiableSecretTakesOnlyTheRecoveryCode(t *testing.T) {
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

	if _, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, "123456"); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("authenticator code on an unverifiable secret: err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
	proof, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, code)
	if err != nil || !proof.RecoveryCodeUsed() {
		t.Fatalf("recovery code on an unverifiable secret: proof = %+v, err = %v, want a recovery-code proof", proof, err)
	}

	spent := user
	spent.RecoveryCodeHash = ""
	if _, err := svc.VerifySecondFactor(context.Background(), key, attempt, spent, code); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("spent recovery code on an unverifiable secret: err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
}

// One owner's wrong codes must not lock another account on the same address
// out of its own second-factor checks, nor out of the sign-in challenge.
func TestVerifySecondFactorKeysTheClientBucketPerAccount(t *testing.T) {
	_, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	key := []byte(totpDisableTestKey)
	svc := NewTOTPService(&stubTOTPUserRepo{}, key, nil)
	now := time.Now()
	first := models.User{ID: 42, TOTPEnabled: true, RecoveryCodeHash: hash}
	second := models.User{ID: 43, TOTPEnabled: true, RecoveryCodeHash: hash}

	for range DefaultTOTPAttemptsLimit {
		_, _ = svc.VerifySecondFactor(context.Background(), key, ReauthAttempt{ClientKey: "household", UserID: 42, Now: now}, first, "OVUM-AAAA-BBBB-CCCC")
	}
	if _, err := svc.VerifySecondFactor(context.Background(), key, ReauthAttempt{ClientKey: "household", UserID: 42, Now: now}, first, "OVUM-AAAA-BBBB-CCCC"); !errors.Is(err, ErrTOTPRateLimited) {
		t.Fatalf("fixture: the first account's budget is not spent: err = %v", err)
	}
	if _, err := svc.VerifySecondFactor(context.Background(), key, ReauthAttempt{ClientKey: "household", UserID: 43, Now: now}, second, "OVUM-AAAA-BBBB-CCCC"); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("another account on the address: err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
	if _, err := svc.ReserveAttempt(key, "household", 43, now); err != nil {
		t.Fatalf("sign-in challenge for another account on the address: %v", err)
	}
}

func TestVerifySecondFactorOnAnAccountWithoutTwoFactorChecksAndSpendsNothing(t *testing.T) {
	code, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	key := []byte(totpDisableTestKey)
	svc := NewTOTPService(&stubTOTPUserRepo{}, key, nil)
	attempt := ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}
	user := models.User{ID: 42, RecoveryCodeHash: hash}
	for range DefaultTOTPAttemptsLimit + 1 {
		proof, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, code)
		if err != nil || !proof.verified || proof.RecoveryCodeUsed() {
			t.Fatalf("proof = %+v, err = %v, want a proof that spends no recovery code", proof, err)
		}
	}
	user.TOTPEnabled = true
	if _, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, "OVUM-AAAA-BBBB-CCCC"); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("enrolled account after the free checks: err = %v, want ErrTOTPDisableCodeInvalid (they must not draw the budget)", err)
	}
}

// An account with no stored recovery code spends the compare a stored one
// would, against the recovery placeholder and the submitted code.
func TestVerifySecondFactorWithNoStoredRecoveryCodeSpendsTheCompare(t *testing.T) {
	type comparison struct{ hash, operand string }
	var recorded []comparison
	original := authTimingEqualizerCompare
	authTimingEqualizerCompare = func(hash, operand []byte) error {
		recorded = append(recorded, comparison{string(hash), string(operand)})
		return original(hash, operand)
	}
	t.Cleanup(func() { authTimingEqualizerCompare = original })

	key := []byte(totpDisableTestKey)
	svc := NewTOTPService(&stubTOTPUserRepo{}, key, nil)
	user := models.User{ID: 42, TOTPEnabled: true}
	if _, err := svc.VerifySecondFactor(context.Background(), key, ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}, user, "ovum-aaaa-bbbb-cccc"); !errors.Is(err, ErrTOTPDisableCodeInvalid) {
		t.Fatalf("err = %v, want ErrTOTPDisableCodeInvalid", err)
	}
	want := comparison{recoveryCodeTimingEqualizationHash, "OVUM-AAAA-BBBB-CCCC"}
	if len(recorded) != 1 || recorded[0] != want {
		t.Fatalf("comparisons = %+v, want exactly %+v", recorded, want)
	}
}

func TestVerifySecondFactorRefusesASixCharacterCodeWithALetterAsMalformed(t *testing.T) {
	key := []byte(totpDisableTestKey)
	svc := NewTOTPService(&stubTOTPUserRepo{}, key, nil)
	user := models.User{ID: 42, TOTPEnabled: true}
	if _, err := svc.VerifySecondFactor(context.Background(), key, ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}, user, "12345a"); !errors.Is(err, ErrTOTPDisableCodeMalformed) {
		t.Fatalf("err = %v, want ErrTOTPDisableCodeMalformed", err)
	}
}

// A fault claiming the step is returned as is, and the attempt is given back:
// the caller's code was never judged.
func TestVerifySecondFactorReturnsAClaimFaultAndRefundsTheAttempt(t *testing.T) {
	key := []byte(totpDisableTestKey)
	sealed, err := security.EncryptField("JBSWY3DPEHPK3PXP", key, aadForTOTPSecret(42))
	if err != nil {
		t.Fatalf("EncryptField: %v", err)
	}
	fault := errors.New("storage unavailable")
	svc := NewTOTPService(&stubTOTPUserRepo{claimErr: fault}, key, nil)
	user := models.User{ID: 42, TOTPEnabled: true, TOTPSecret: sealed}
	attempt := ReauthAttempt{ClientKey: "client", UserID: 42, Now: time.Now()}
	code, err := totp.GenerateCode("JBSWY3DPEHPK3PXP", attempt.Now)
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	for range DefaultTOTPAttemptsLimit + 1 {
		if _, err := svc.VerifySecondFactor(context.Background(), key, attempt, user, code); !errors.Is(err, ErrTOTPUpdateFailed) {
			t.Fatalf("err = %v, want the claim fault as ErrTOTPUpdateFailed", err)
		}
	}
}
