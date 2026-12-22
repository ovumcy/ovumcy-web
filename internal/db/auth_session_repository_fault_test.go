package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// failAuthSessionReads fails the auth_sessions reads from the nth on, counted
// from the moment arm is called.
func failAuthSessionReads(t *testing.T, repo *UserRepository, injected error) (arm func(nth int)) {
	t.Helper()
	failFrom, seen := 0, 0
	if err := repo.database.Callback().Query().Before("gorm:query").Register("test:fail_auth_session_reads", func(tx *gorm.DB) {
		if failFrom == 0 || tx.Statement.Table != "auth_sessions" {
			return
		}
		if seen++; seen >= failFrom {
			_ = tx.AddError(injected)
		}
	}); err != nil {
		t.Fatalf("register callback: %v", err)
	}
	return func(nth int) { failFrom, seen = nth, 0 }
}

// ASVS V7.5.2 (WEB-647): a registry that cannot be read is an error at every
// entry point. None of them may answer "live", "ended" or "no devices" for it.
func TestAuthSessionRegistryReportsAFailedReadAsAnError(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/read-fault.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "read-fault@example.com")
	for _, hash := range []string{"hash-me", "hash-other"} {
		if err := repo.RegisterAuthSession(ctx, authSessionFixture(owner.ID, hash, now)); err != nil {
			t.Fatal(err)
		}
	}
	injected := errors.New("injected registry read failure")
	arm := failAuthSessionReads(t, repo, injected)

	cases := map[string]struct {
		failFrom int
		call     func() error
	}{
		"resolve": {failFrom: 1, call: func() error {
			_, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-me", now), now)
			return err
		}},
		"resolve, re-read after registering": {failFrom: 2, call: func() error {
			_, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-unseen", now), now)
			return err
		}},
		"list": {failFrom: 1, call: func() error {
			_, err := repo.ListActiveAuthSessions(ctx, owner.ID, 1, now)
			return err
		}},
		"end one device": {failFrom: 1, call: func() error {
			_, err := repo.RevokeAuthSession(ctx, owner.ID, 1, "hash-other", now)
			return err
		}},
		"end the others, requester check": {failFrom: 1, call: func() error {
			_, err := repo.RevokeOtherAuthSessions(requestFrom(owner.ID, "hash-me"), owner.ID, 1)
			return err
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			arm(c.failFrom)
			err := c.call()
			arm(0)
			if !errors.Is(err, injected) {
				t.Fatalf("error = %v, want the injected read failure", err)
			}
		})
	}

	if got := accountSessionVersion(t, repo, owner.ID); got != 1 {
		t.Fatalf("a failed requester check left the account at version %d, want 1", got)
	}
	if authSessionRevokedAt(t, repo, "hash-other") != nil {
		t.Fatal("a failed read ended the device")
	}
}

// Every registry query is scoped to an owner and a session: a missing operand
// is refused, never dropped from the scope. A hash registered under another
// owner reads as ended for this one.
func TestAuthSessionRegistryRefusesAMissingOperandAndAnotherOwnersHash(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/operands.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "operands@example.com")
	other := createUserForTimezoneTest(t, repo, "operands-other@example.com")
	if err := repo.RegisterAuthSession(ctx, authSessionFixture(other.ID, "hash-theirs", now)); err != nil {
		t.Fatal(err)
	}

	for name, call := range map[string]func() error{
		"register, no owner": func() error { return repo.RegisterAuthSession(ctx, authSessionFixture(0, "hash", now)) },
		"register, no hash":  func() error { return repo.RegisterAuthSession(ctx, authSessionFixture(owner.ID, " ", now)) },
		"resolve, no owner": func() error {
			_, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(0, "hash", now), now)
			return err
		},
		"list, no owner": func() error {
			_, err := repo.ListActiveAuthSessions(ctx, 0, 1, now)
			return err
		},
		"end prior, no owner": func() error {
			_, err := repo.RevokePriorAuthSession(ctx, 0, "hash-theirs", now)
			return err
		},
		"end prior, no hash": func() error {
			_, err := repo.RevokePriorAuthSession(ctx, other.ID, " ", now)
			return err
		},
	} {
		if err := call(); !errors.Is(err, ErrAuthSessionUnattributed) {
			t.Errorf("%s: error = %v, want ErrAuthSessionUnattributed", name, err)
		}
	}

	if gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-theirs", now), now); err != nil || !gone {
		t.Fatalf("another owner's hash resolved for this one: gone=%v err=%v, want refused", gone, err)
	}
	if gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(other.ID, "hash-theirs", now), now); err != nil || gone {
		t.Fatalf("control: the hash's own owner: gone=%v err=%v, want live", gone, err)
	}
}
