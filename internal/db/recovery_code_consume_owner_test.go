package db

import (
	"context"
	"errors"
	"testing"
)

func TestConsumeRecoveryCodeAndRevokeSessionsRefusesAMissingOwner(t *testing.T) {
	t.Parallel()
	version, err := NewUserRepository(nil).ConsumeRecoveryCodeAndRevokeSessions(context.Background(), 0, 1)
	if !errors.Is(err, ErrUserOwnerRequired) || version != 0 {
		t.Fatalf("ConsumeRecoveryCodeAndRevokeSessions(0) = %d, %v; want 0, ErrUserOwnerRequired", version, err)
	}
}
