package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var idleTestLimits = models.AuthSessionIdleLimits{Ordinary: 30 * time.Minute, Remembered: 7 * 24 * time.Hour}

// ASVS V7.3.1 (WEB-648): a session unused past the limit of its kind is refused
// and ended, on both engines; one inside its limit has its activity recorded.
func TestASVS_V7_3_1_AnIdleSessionIsRefusedAndEnded(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		repo := NewUserRepository(store.open(t))
		ctx := context.Background()
		start := time.Now().UTC().Truncate(time.Second)
		owner := createUserForTimezoneTest(t, repo, "idle-owner@example.com")

		for _, tc := range []struct {
			hash       string
			remembered bool
			unused     time.Duration
			limits     models.AuthSessionIdleLimits
			wantIdle   bool
		}{
			{hash: "ordinary-inside", unused: 30*time.Minute - time.Second, limits: idleTestLimits},
			{hash: "ordinary-at-limit", unused: 30 * time.Minute, limits: idleTestLimits, wantIdle: true},
			{hash: "remembered-past-ordinary", remembered: true, unused: 6 * 24 * time.Hour, limits: idleTestLimits},
			{hash: "remembered-at-limit", remembered: true, unused: 7 * 24 * time.Hour, limits: idleTestLimits, wantIdle: true},
			{hash: "ordinary-off", unused: 6 * 24 * time.Hour, limits: models.AuthSessionIdleLimits{Remembered: time.Hour}},
			{hash: "remembered-off", remembered: true, unused: 20 * 24 * time.Hour, limits: models.AuthSessionIdleLimits{Ordinary: time.Hour}},
		} {
			session := authSessionFixture(owner.ID, tc.hash, start)
			session.Remembered = tc.remembered
			session.ExpiresAt = start.Add(30 * 24 * time.Hour)
			if err := repo.RegisterAuthSession(ctx, session); err != nil {
				t.Fatalf("%s: register: %v", tc.hash, err)
			}
			now := start.Add(tc.unused)
			gone, err := repo.ResolveAuthSessionRecord(ctx, tc.limits, session, now)
			if gone || errors.Is(err, models.ErrAuthSessionIdle) != tc.wantIdle || errors.Is(err, models.ErrAuthSessionIdleNotEnded) || (err != nil && !tc.wantIdle) {
				t.Errorf("%s: gone=%v err=%v, want idle=%v", tc.hash, gone, err, tc.wantIdle)
			}

			row, found, err := repo.findAuthSession(ctx, owner.ID, tc.hash)
			if err != nil || !found {
				t.Fatalf("%s: read back: found=%v err=%v", tc.hash, found, err)
			}
			if (row.RevokedAt != nil) != tc.wantIdle {
				t.Errorf("%s: revoked_at=%v, want set=%v", tc.hash, row.RevokedAt, tc.wantIdle)
			}
			wantSeen := now
			if tc.wantIdle {
				wantSeen = start
			}
			if !row.LastSeenAt.Equal(wantSeen) {
				t.Errorf("%s: last_seen_at=%v, want %v", tc.hash, row.LastSeenAt, wantSeen)
			}
			if tc.wantIdle {
				// Turning the limit off afterwards does not bring it back.
				if gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, session, now); err != nil || !gone {
					t.Errorf("%s: with the limit off again gone=%v err=%v, want it still ended", tc.hash, gone, err)
				}
			}
		}
	})
}

// ASVS V7.3.1: use keeps a session alive past the limit counted from sign-in.
func TestASVS_V7_3_1_AUsedSessionOutlivesTheIdleLimit(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/idle-used.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "idle-used@example.com")
	session := authSessionFixture(owner.ID, "hash-used", now)
	if err := repo.RegisterAuthSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		now = now.Add(20 * time.Minute)
		if gone, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, session, now); err != nil || gone {
			t.Fatalf("a session used every 20 minutes: gone=%v err=%v", gone, err)
		}
	}
}

// A sign-out is let through past the limit and leaves the row as it was, so a
// sign-out that then fails to write revives nothing.
func TestASVS_V7_3_1_ASignOutPastTheLimitNeitherEndsNorRevivesTheSession(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/idle-signout.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "idle-signout@example.com")
	session := authSessionFixture(owner.ID, "hash-signout", now)
	if err := repo.RegisterAuthSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	limits := idleTestLimits
	limits.ForSignOut = true
	late := now.Add(40 * time.Minute)
	if gone, err := repo.ResolveAuthSessionRecord(ctx, limits, session, late); err != nil || gone {
		t.Fatalf("sign-out past the limit: gone=%v err=%v, want it let through", gone, err)
	}
	row, found, err := repo.findAuthSession(ctx, owner.ID, "hash-signout")
	if err != nil || !found || row.RevokedAt != nil || !row.LastSeenAt.Equal(now) {
		t.Fatalf("row after it: found=%v err=%v revoked_at=%v last_seen_at=%v, want it untouched", found, err, row.RevokedAt, row.LastSeenAt)
	}
	if _, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, session, late); !errors.Is(err, models.ErrAuthSessionIdle) {
		t.Fatalf("the next ordinary request: err=%v, want ErrAuthSessionIdle", err)
	}
	if gone, err := repo.ResolveAuthSessionRecord(ctx, limits, session, late); err != nil || !gone {
		t.Fatalf("sign-out of an ended session: gone=%v err=%v, want it refused", gone, err)
	}
}

// An ended session is refused at every age; only one ended under
// EndedAuthSessionCookieGrace ago is also reported as just ended, on both engines.
func TestAnEndedSessionIsReportedJustEndedOnlyWithinTheGrace(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		repo := NewUserRepository(store.open(t))
		ctx := context.Background()
		ended := time.Now().UTC().Truncate(time.Second)
		owner := createUserForTimezoneTest(t, repo, "just-ended@example.com")
		session := authSessionFixture(owner.ID, "hash-just-ended", ended)
		if err := repo.RegisterAuthSession(ctx, session); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.RevokePriorAuthSession(ctx, owner.ID, session.SIDHash, ended); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			age  time.Duration
			want bool
		}{
			{age: 0, want: true},
			{age: models.EndedAuthSessionCookieGrace - time.Second, want: true},
			{age: models.EndedAuthSessionCookieGrace, want: false},
			{age: -models.EndedAuthSessionCookieGrace, want: false},
		} {
			justEnded := !tc.want
			gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{JustEnded: &justEnded}, session, ended.Add(tc.age))
			if err != nil || !gone {
				t.Fatalf("age %v: gone=%v err=%v, want it refused", tc.age, gone, err)
			}
			if justEnded != tc.want {
				t.Errorf("age %v: just ended=%v, want %v", tc.age, justEnded, tc.want)
			}
		}
	})
}

// ASVS V7.3.1: a server clock set back leaves recorded use in the future. A small
// step is corrected on the next request, so the limit counts from there; a step
// as long as the limit ends the session.
func TestASVS_V7_3_1_AClockSetBackDoesNotStretchTheIdleLimit(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/idle-clock.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "idle-clock@example.com")
	register := func(hash string, ahead time.Duration) models.AuthSession {
		session := authSessionFixture(owner.ID, hash, now.Add(ahead))
		if err := repo.RegisterAuthSession(ctx, session); err != nil {
			t.Fatal(err)
		}
		return session
	}

	small := register("hash-small-step", 20*time.Minute)
	if gone, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, small, now); err != nil || gone {
		t.Fatalf("a 20-minute step: gone=%v err=%v, want the session kept", gone, err)
	}
	if _, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, small, now.Add(30*time.Minute)); !errors.Is(err, models.ErrAuthSessionIdle) {
		t.Fatalf("30 minutes unused after the step: err=%v, want ErrAuthSessionIdle", err)
	}

	large := register("hash-large-step", 72*time.Hour)
	if _, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, large, now); !errors.Is(err, models.ErrAuthSessionIdle) {
		t.Fatalf("a three-day step: err=%v, want ErrAuthSessionIdle", err)
	}
	if gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, large, now); err != nil || !gone {
		t.Fatalf("after the refusal: gone=%v err=%v, want it ended", gone, err)
	}
}

// ASVS V7.4.1: a server clock that runs days ahead sweeps rows whose tokens are
// still valid once it is set right. An ended session must stay ended after that,
// and one left unused past its idle limit must be refused as idle, not taken for
// a new one. The device list hides both meanwhile, and both rows go in the end.
func TestASVS_V7_4_1_AClockRunAheadAndBackDoesNotReviveAnEndedSession(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/sweep-clock.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "sweep-clock@example.com")
	ended := authSessionFixture(owner.ID, "hash-ended", now)
	unused := authSessionFixture(owner.ID, "hash-unused", now)
	for _, session := range []models.AuthSession{ended, unused} {
		if err := repo.RegisterAuthSession(ctx, session); err != nil {
			t.Fatal(err)
		}
	}
	if done, err := repo.RevokePriorAuthSession(ctx, owner.ID, ended.SIDHash, now); err != nil || !done {
		t.Fatalf("end the session: done=%v err=%v", done, err)
	}

	ahead := now.Add(10 * 24 * time.Hour)
	if err := repo.sweepExpiredAuthSessions(ctx, ahead); err != nil {
		t.Fatal(err)
	}
	if listed, err := repo.ListActiveAuthSessions(ctx, owner.ID, 1, ahead); err != nil || len(listed) != 0 {
		t.Fatalf("an expired session is listed: %d rows, err=%v", len(listed), err)
	}
	if gone, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, ended, now); err != nil || !gone {
		t.Fatalf("with the clock set right: gone=%v err=%v, want the ended session refused", gone, err)
	}
	if _, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, unused, now.Add(time.Hour)); !errors.Is(err, models.ErrAuthSessionIdle) {
		t.Fatalf("with the clock set right: err=%v, want the unused session refused as idle", err)
	}

	if err := repo.sweepExpiredAuthSessions(ctx, now.Add(32*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, session := range []models.AuthSession{ended, unused} {
		if _, found, err := repo.findAuthSession(ctx, owner.ID, session.SIDHash); err != nil || found {
			t.Fatalf("%s was never swept: found=%v err=%v", session.SIDHash, found, err)
		}
	}
}

// ASVS V7.3.1: a database that takes no write cannot switch the limit off. The
// session is refused by its last recorded activity, on every request.
func TestASVS_V7_3_1_AnIdleSessionIsRefusedWhenNothingCanBeWritten(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/idle-fault.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "idle-fault@example.com")
	session := authSessionFixture(owner.ID, "hash-fault", now)
	if err := repo.RegisterAuthSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if err := repo.database.Exec(`CREATE TRIGGER fail_sessions BEFORE UPDATE ON auth_sessions BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if gone, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, session, now.Add(20*time.Minute)); err != nil || gone {
		t.Fatalf("inside the limit: gone=%v err=%v", gone, err)
	}
	for range 2 {
		if _, err := repo.ResolveAuthSessionRecord(ctx, idleTestLimits, session, now.Add(40*time.Minute)); !errors.Is(err, models.ErrAuthSessionIdle) || !errors.Is(err, models.ErrAuthSessionIdleNotEnded) {
			t.Fatalf("past the limit err=%v, want ErrAuthSessionIdleNotEnded, an ErrAuthSessionIdle", err)
		}
	}
	if at := authSessionRevokedAt(t, repo, "hash-fault"); at != nil {
		t.Fatalf("revoked_at=%v: the fault was never injected", at)
	}
}
