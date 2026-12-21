package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestUpdatePasswordKeepRecoveryCodeAndRevokeSessionsCASLeavesTheRecoveryCodeAlone
// pins the write the forced reset of a two-factor account uses: the password
// and the session version move under the reset's compare-and-set predicate, and
// recovery_code_hash AND recovery_code_revealed_at stay exactly as stored.
// NULLing the reveal mark would re-arm the one-time reveal, and the sealed
// reveal cookie is not bound to a code version, so a held cookie would show the
// owner's old code again.
func TestUpdatePasswordKeepRecoveryCodeAndRevokeSessionsCASLeavesTheRecoveryCodeAlone(t *testing.T) {
	ctx := context.Background()
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "keep_recovery.db")))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	repo := NewUserRepository(database)

	revealedAt := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)
	user := &models.User{
		Email:                  "keep-recovery@example.com",
		PasswordHash:           "old-hash",
		RecoveryCodeHash:       "stored-recovery-hash",
		RecoveryCodeRevealedAt: &revealedAt,
		MustChangePassword:     true,
		LocalAuthEnabled:       true,
		AuthSessionVersion:     1,
		Role:                   models.RoleOwner,
		CycleLength:            models.DefaultCycleLength,
		PeriodLength:           models.DefaultPeriodLength,
		AutoPeriodFill:         true,
		CreatedAt:              time.Now().UTC(),
	}
	if err := repo.Create(ctx, user); err != nil {
		t.Fatalf("create user: %v", err)
	}

	// A version below 1 can never match a stored row and is refused before the write.
	if err := repo.UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx, user.ID, "old-hash", 0, "new-hash", nil); !errors.Is(err, ErrResetTokenAlreadyConsumed) {
		t.Fatalf("a session version below 1 must be refused, got %v", err)
	}

	// A stale session version loses the compare-and-set and writes nothing.
	if err := repo.UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx, user.ID, "old-hash", 2, "new-hash", nil); !errors.Is(err, ErrResetTokenAlreadyConsumed) {
		t.Fatalf("a stale session version must lose the compare-and-set, got %v", err)
	}
	untouched, err := repo.FindByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("find after the refused write: %v", err)
	}
	if untouched.PasswordHash != "old-hash" || untouched.AuthSessionVersion != 1 {
		t.Fatalf("a refused write changed the row: hash %q, version %d", untouched.PasswordHash, untouched.AuthSessionVersion)
	}

	var seenVersion int
	if err := repo.UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx, user.ID, "old-hash", 1, "new-hash", func(sessionVersion int) error {
		seenVersion = sessionVersion
		return nil
	}); err != nil {
		t.Fatalf("keep-recovery-code reset: %v", err)
	}

	got, err := repo.FindByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("find after the write: %v", err)
	}
	if got.PasswordHash != "new-hash" {
		t.Fatalf("password_hash = %q, want new-hash", got.PasswordHash)
	}
	if got.AuthSessionVersion != 2 || seenVersion != 2 {
		t.Fatalf("auth_session_version = %d (hook saw %d), want 2 in the same write", got.AuthSessionVersion, seenVersion)
	}
	if got.MustChangePassword || !got.LocalAuthEnabled {
		t.Fatalf("must_change_password = %v, local_auth_enabled = %v, want false and true", got.MustChangePassword, got.LocalAuthEnabled)
	}
	if got.RecoveryCodeHash != "stored-recovery-hash" {
		t.Fatalf("recovery_code_hash = %q, want the stored code untouched", got.RecoveryCodeHash)
	}
	if got.RecoveryCodeRevealedAt == nil || !got.RecoveryCodeRevealedAt.Equal(revealedAt) {
		t.Fatalf("recovery_code_revealed_at = %v, want the stored mark %v untouched", got.RecoveryCodeRevealedAt, revealedAt)
	}

	// Single use, like the rotating variant.
	if err := repo.UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx, user.ID, "old-hash", 1, "another-hash", nil); !errors.Is(err, ErrResetTokenAlreadyConsumed) {
		t.Fatalf("a replayed redeem must be refused, got %v", err)
	}
}

// TestUpdatePasswordKeepRecoveryCodeAndRevokeSessionsCASRollsBackWhenItsHookFails
// pins that the session the reset seals rides the write's transaction: a hook
// error leaves the password and version where they were.
func TestUpdatePasswordKeepRecoveryCodeAndRevokeSessionsCASRollsBackWhenItsHookFails(t *testing.T) {
	ctx := context.Background()
	database, err := OpenDatabase(migratedSQLiteConfig(t, filepath.Join(t.TempDir(), "keep_recovery_rollback.db")))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	repo := NewUserRepository(database)
	user := &models.User{
		Email:              "keep-recovery-rollback@example.com",
		PasswordHash:       "old-hash",
		RecoveryCodeHash:   "stored-recovery-hash",
		LocalAuthEnabled:   true,
		AuthSessionVersion: 1,
		Role:               models.RoleOwner,
		CycleLength:        models.DefaultCycleLength,
		PeriodLength:       models.DefaultPeriodLength,
		AutoPeriodFill:     true,
		CreatedAt:          time.Now().UTC(),
	}
	if err := repo.Create(ctx, user); err != nil {
		t.Fatalf("create user: %v", err)
	}

	hookErr := errors.New("seal failed")
	if err := repo.UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx, user.ID, "old-hash", 1, "new-hash", func(int) error { return hookErr }); !errors.Is(err, hookErr) {
		t.Fatalf("the hook error must surface, got %v", err)
	}
	got, err := repo.FindByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("find after the rolled-back write: %v", err)
	}
	if got.PasswordHash != "old-hash" || got.AuthSessionVersion != 1 {
		t.Fatalf("a failed hook must roll the write back, got hash %q, version %d", got.PasswordHash, got.AuthSessionVersion)
	}
}
