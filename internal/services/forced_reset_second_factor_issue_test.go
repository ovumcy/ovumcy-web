package services

import (
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestIssueForcedResetTokenAfterSecondFactorRefusals(t *testing.T) {
	service := NewPasswordResetService(newEpochTestService(testSessionEpoch), NewAttemptLimiter())
	user := &models.User{ID: 7, PasswordHash: "$2a$10$testhashvaluefortokenclaims", AuthSessionVersion: 1}
	now := time.Now()

	if _, err := service.IssueForcedResetTokenAfterSecondFactor(epochTestSecret, nil, PasswordResetTokenPurposeForcedLocal, PasswordResetSecondFactorRecoveryCode, time.Hour, now); !errors.Is(err, ErrAuthUserRequired) {
		t.Fatalf("nil user must be refused, got %v", err)
	}
	if _, err := service.IssueForcedResetTokenAfterSecondFactor(epochTestSecret, user, PasswordResetTokenPurposeRecovery, PasswordResetSecondFactorRecoveryCode, time.Hour, now); !errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("a non-forced purpose must be refused, got %v", err)
	}
	if _, err := service.IssueForcedResetTokenAfterSecondFactor(epochTestSecret, user, PasswordResetTokenPurposeForcedLocal, "", time.Hour, now); !errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("an empty second factor must be refused, got %v", err)
	}
	token, err := service.IssueForcedResetTokenAfterSecondFactor(epochTestSecret, user, PasswordResetTokenPurposeForcedLocal, PasswordResetSecondFactorRecoveryCode, time.Hour, now)
	if err != nil || token == "" {
		t.Fatalf("a forced purpose with a second factor must mint, got %q, %v", token, err)
	}
}

func TestBuildPasswordResetTokenAfterSecondFactorFailsClosedWithoutEpoch(t *testing.T) {
	unconfigured := newEpochTestService("")
	if _, err := unconfigured.BuildPasswordResetTokenAfterSecondFactor(epochTestSecret, 7, "$2a$10$testhashvaluefortokenclaims", 1, PasswordResetTokenPurposeForcedLocal, PasswordResetSecondFactorRecoveryCode, time.Hour, time.Now()); !errors.Is(err, ErrAuthSessionEpochUnavailable) {
		t.Fatalf("minting without an epoch must fail closed, got %v", err)
	}
}
