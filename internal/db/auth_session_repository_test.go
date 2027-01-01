package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func authSessionFixture(userID uint, hash string, now time.Time) models.AuthSession {
	return models.AuthSession{
		SIDHash: hash, UserID: userID, SessionVersion: 1,
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(24 * time.Hour),
	}
}

// ASVS V7.5.2 (WEB-647): migration 055 builds the registry on both engines, and
// the registry lists, scopes and revokes per owner.
func TestMigration055AuthSessionsRegistryListsScopesAndRevokesPerOwner(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		database := store.open(t)
		repo := NewUserRepository(database)
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Second)

		for _, column := range []string{"sid_hash", "user_id", "session_version", "created_at", "last_seen_at", "expires_at", "remembered", "revoked_at"} {
			if !database.Migrator().HasColumn("auth_sessions", column) {
				t.Fatalf("auth_sessions.%s is missing after migrations", column)
			}
		}

		owner := createUserForTimezoneTest(t, repo, "sessions-owner@example.com")
		other := createUserForTimezoneTest(t, repo, "sessions-other@example.com")
		for _, session := range []models.AuthSession{
			authSessionFixture(owner.ID, "hash-a", now),
			authSessionFixture(owner.ID, "hash-b", now.Add(-time.Minute)),
			authSessionFixture(other.ID, "hash-c", now),
		} {
			if err := repo.RegisterAuthSession(ctx, session); err != nil {
				t.Fatalf("register %s: %v", session.SIDHash, err)
			}
		}

		rows, err := repo.ListActiveAuthSessions(ctx, owner.ID, 1, now)
		if err != nil || len(rows) != 2 || rows[0].SIDHash != "hash-a" {
			t.Fatalf("owner list = %+v, err %v; want hash-a then hash-b and nothing of another owner", rows, err)
		}

		// A hash that belongs to another owner revokes nothing for this one.
		revoked, err := repo.RevokeAuthSession(ctx, owner.ID, 1, "hash-c", now)
		if err != nil || revoked {
			t.Fatalf("revoking another owner's hash = %v, %v; want false", revoked, err)
		}
		if revoked, err = repo.RevokeAuthSession(ctx, owner.ID, 1, "hash-b", now); err != nil || !revoked {
			t.Fatalf("revoking own session = %v, %v; want true", revoked, err)
		}

		// A revoked session stays refused when its cookie is seen again.
		gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-b", now), now)
		if err != nil || !gone {
			t.Fatalf("revoked session resolved as live: gone=%v err=%v", gone, err)
		}
		if gone, err = repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-a", now), now); err != nil || gone {
			t.Fatalf("live session resolved as revoked: gone=%v err=%v", gone, err)
		}
		// A session the registry has never seen is registered, not refused.
		if gone, err = repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-new", now), now); err != nil || gone {
			t.Fatalf("pre-upgrade cookie refused: gone=%v err=%v", gone, err)
		}

		// Signing the others out moves the version, which every cookie carries,
		// so it holds for one the registry has no row for.
		version, err := repo.RevokeOtherAuthSessions(ctx, owner.ID, 1)
		if err != nil || version != 2 || accountSessionVersion(t, repo, owner.ID) != 2 {
			t.Fatalf("revoke others left version %d (err %v), want 2", version, err)
		}
		if accountSessionVersion(t, repo, other.ID) != 1 {
			t.Fatal("another owner's session version moved")
		}
		if rows, _ = repo.ListActiveAuthSessions(ctx, other.ID, 1, now); len(rows) != 1 {
			t.Fatalf("another owner's session was touched: %+v", rows)
		}

		if _, err := repo.RevokeAuthSession(ctx, 0, 1, "hash-a", now); !errors.Is(err, ErrAuthSessionUnattributed) {
			t.Fatalf("a zero owner id answered %v", err)
		}
		if _, err := repo.RevokeAuthSession(ctx, owner.ID, 2, " ", now); !errors.Is(err, ErrAuthSessionUnattributed) {
			t.Fatalf("an empty session hash answered %v", err)
		}
		if _, err := repo.RevokeOtherAuthSessions(ctx, 0, 1); !errors.Is(err, ErrAuthSessionUnattributed) {
			t.Fatalf("revoke-others for a zero owner id answered %v", err)
		}
	})
}

func accountSessionVersion(t *testing.T, repo *UserRepository, userID uint) int {
	t.Helper()
	var user models.User
	if err := repo.database.Select("id", "auth_session_version").Where("id = ?", userID).Take(&user).Error; err != nil {
		t.Fatalf("read session version: %v", err)
	}
	return user.AuthSessionVersion
}

// ASVS V7.5.2 (WEB-647): ending a device is refused, and writes nothing, for a
// requester signed out since its re-authentication, whether by a version move
// or by having its own registry row ended.
func TestEndingADeviceRefusesARequesterSignedOutMeanwhile(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		repo := NewUserRepository(store.open(t))
		now := time.Now().UTC().Truncate(time.Second)
		owner := createUserForTimezoneTest(t, repo, "requester@example.com")
		for _, hash := range []string{"hash-me", "hash-target"} {
			if err := repo.RegisterAuthSession(context.Background(), authSessionFixture(owner.ID, hash, now)); err != nil {
				t.Fatal(err)
			}
		}
		me := requestFrom(owner.ID, "hash-me")

		if ended, err := repo.RevokeAuthSession(me, owner.ID, 2, "hash-target", now); !errors.Is(err, models.ErrAuthSessionVersionChanged) || ended {
			t.Fatalf("a requester at another version = %v, %v; want the version refusal", ended, err)
		}
		if _, err := repo.RevokePriorAuthSession(context.Background(), owner.ID, "hash-me", now); err != nil {
			t.Fatal(err)
		}
		if ended, err := repo.RevokeAuthSession(me, owner.ID, 1, "hash-target", now); !errors.Is(err, models.ErrAuthSessionVersionChanged) || ended {
			t.Fatalf("an ended requester = %v, %v; want the version refusal", ended, err)
		}
		if authSessionRevokedAt(t, repo, "hash-target") != nil {
			t.Fatal("a refused sign-out ended the device")
		}

		// Positive control: the target is endable by a live requester.
		if ended, err := repo.RevokeAuthSession(context.Background(), owner.ID, 1, "hash-target", now); err != nil || !ended {
			t.Fatalf("a live requester = %v, %v; want the device ended", ended, err)
		}
	})
}

// ASVS V7.5.2 (WEB-647): every compare-and-set on the session version, and the
// owner write check, refuse a request whose own device was ended after it was
// authenticated. The control runs the same writer from the live device.
func TestSessionVersionCheckedWritesRefuseAnEndedDevice(t *testing.T) {
	type target struct {
		repo       *UserRepository
		owner      uint
		identityID uint
	}
	writers := map[string]func(ctx context.Context, on target) error{
		"password": func(ctx context.Context, on target) error {
			return on.repo.UpdatePasswordAndRevokeSessions(ctx, on.owner, 1, "new-hash", false)
		},
		"recovery code": func(ctx context.Context, on target) error {
			return on.repo.UpdateRecoveryCodeHashAndRevokeSessions(ctx, on.owner, 1, "new-recovery", nil)
		},
		"password and recovery code": func(ctx context.Context, on target) error {
			return on.repo.UpdatePasswordRecoveryCodeAndRevokeSessions(ctx, on.owner, 1, "new-hash", "new-recovery", false, nil)
		},
		"totp": func(ctx context.Context, on target) error {
			return on.repo.UpdateTOTPFieldsAndRevokeSessions(ctx, on.owner, 1, "sealed", true, 1)
		},
		"identity link": func(ctx context.Context, on target) error {
			return NewOIDCIdentityRepository(on.repo.database).CreateAndRevokeSessions(ctx, &models.OIDCIdentity{
				UserID: on.owner, Issuer: "https://idp.example.com", Subject: "new-subject", CreatedAt: time.Now().UTC(),
			}, 1)
		},
		"identity unlink": func(ctx context.Context, on target) error {
			removed, err := NewOIDCIdentityRepository(on.repo.database).DeleteForUserAndRevokeSessions(ctx, on.owner, on.identityID, 1, true)
			if err == nil && !removed {
				return errors.New("no identity was removed")
			}
			return err
		},
		"clear data": func(ctx context.Context, on target) error {
			return on.repo.ClearAllDataAndResetSettings(ctx, on.owner, 1)
		},
		"delete account": func(ctx context.Context, on target) error {
			return on.repo.DeleteAccountFromAuthSessionVersion(ctx, on.owner, 1)
		},
		"sign out the others": func(ctx context.Context, on target) error {
			_, err := on.repo.RevokeOtherAuthSessions(ctx, on.owner, 1)
			return err
		},
		"sign out everywhere": func(ctx context.Context, on target) error {
			return on.repo.BumpAuthSessionVersion(ctx, on.owner)
		},
		"identity already linked": func(ctx context.Context, on target) error {
			return NewOIDCIdentityRepository(on.repo.database).RequireOwnerSession(ctx, on.owner, 1)
		},
		"owner write check": func(ctx context.Context, on target) error {
			return NewDailyLogRepository(on.repo.database).RequireOwnerSessionVersionForUpdate(ctx, on.owner, 1)
		},
	}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/ended.db"))
			now := time.Now().UTC().Truncate(time.Second)
			owner := createUserForTimezoneTest(t, repo, "ended@example.com")
			identity := models.OIDCIdentity{UserID: owner.ID, Issuer: "https://idp.example.com", Subject: "linked", CreatedAt: now}
			if err := repo.database.Create(&identity).Error; err != nil {
				t.Fatal(err)
			}
			for _, hash := range []string{"hash-ended", "hash-live"} {
				if err := repo.RegisterAuthSession(context.Background(), authSessionFixture(owner.ID, hash, now)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := repo.RevokePriorAuthSession(context.Background(), owner.ID, "hash-ended", now); err != nil {
				t.Fatal(err)
			}
			on := target{repo: repo, owner: owner.ID, identityID: identity.ID}
			for label, ctx := range map[string]context.Context{
				"ended device":          requestFrom(owner.ID, "hash-ended"),
				"unregistered device":   requestFrom(owner.ID, "hash-unknown"),
				"another owner's":       requestFrom(owner.ID+1, "hash-live"),
				"session with no owner": requestFrom(0, "hash-live"),
				"session with no hash":  requestFrom(owner.ID, ""),
			} {
				if err := write(ctx, on); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
					t.Fatalf("%s: got %v, want the signed-out refusal", label, err)
				}
				if got := accountSessionVersion(t, repo, owner.ID); got != 1 {
					t.Fatalf("%s: the refused write left the account at version %d", label, got)
				}
			}
			if err := write(requestFrom(owner.ID, "hash-live"), on); err != nil {
				t.Fatalf("live device: %v", err)
			}
		})
	}
}

// requestFrom is the context of a request authenticated at version 1 with the
// session whose registry hash is given.
func requestFrom(userID uint, hash string) context.Context {
	return models.WithRequestAuthSession(context.Background(), models.RequestAuthSession{UserID: userID, SIDHash: hash, SessionVersion: 1})
}

// ASVS V7.5.2 (WEB-647): signing out every other device tombstones no row, so a
// device it ended is told apart by the version alone. Its logout, authenticated
// before that and committed after it, must not sign out the device that stayed.
func TestLogoutOfADeviceSignedOutWithTheOthersEndsNobodyElse(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		repo := NewUserRepository(store.open(t))
		now := time.Now().UTC().Truncate(time.Second)
		owner := createUserForTimezoneTest(t, repo, "bulk-ended@example.com")
		for _, hash := range []string{"hash-stays", "hash-ended"} {
			if err := repo.RegisterAuthSession(context.Background(), authSessionFixture(owner.ID, hash, now)); err != nil {
				t.Fatal(err)
			}
		}
		version, err := repo.RevokeOtherAuthSessions(requestFrom(owner.ID, "hash-stays"), owner.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.BumpAuthSessionVersion(requestFrom(owner.ID, "hash-ended"), owner.ID); !errors.Is(err, models.ErrAuthSessionVersionChanged) {
			t.Fatalf("logout of an ended device = %v, want the signed-out refusal", err)
		}
		if got := accountSessionVersion(t, repo, owner.ID); got != version {
			t.Fatalf("the ended device's logout moved the account from version %d to %d", version, got)
		}
	})
}

// Moving last_seen_at is bookkeeping: a database that refuses the write still
// answers whether the session is live.
func TestResolveAuthSessionRecordAnswersWhenLastSeenAtCannotMove(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/seen-fault.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "seen-fault@example.com")
	seed := authSessionFixture(owner.ID, "hash-seen", now)
	if err := repo.RegisterAuthSession(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if err := repo.database.Exec(`CREATE TRIGGER fail_seen BEFORE UPDATE OF last_seen_at ON auth_sessions BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, seed, now.Add(2*time.Minute)); err != nil || gone {
		t.Fatalf("live session with an unwritable last_seen_at: gone=%v err=%v", gone, err)
	}
	var row models.AuthSession
	if err := repo.database.Where("sid_hash = ?", "hash-seen").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if !row.LastSeenAt.Equal(now) {
		t.Fatalf("last_seen_at moved to %v: the fault was never injected", row.LastSeenAt)
	}
}

// ASVS V7.1.2: last_seen_at moves at most once per interval.
func TestResolveAuthSessionRecordMovesLastSeenAtMostOncePerInterval(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/seen.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "seen@example.com")
	if err := repo.RegisterAuthSession(ctx, authSessionFixture(owner.ID, "hash-seen", now)); err != nil {
		t.Fatal(err)
	}
	lastSeen := func() time.Time {
		var row models.AuthSession
		if err := repo.database.Where("sid_hash = ?", "hash-seen").First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.LastSeenAt
	}
	if _, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-seen", now), now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !lastSeen().Equal(now) {
		t.Fatalf("last_seen_at moved inside the interval: %v", lastSeen())
	}
	later := now.Add(2 * time.Minute)
	if _, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-seen", now), later); err != nil {
		t.Fatal(err)
	}
	if !lastSeen().Equal(later) {
		t.Fatalf("last_seen_at = %v after the interval, want %v", lastSeen(), later)
	}
}

func authSessionRevokedAt(t *testing.T, repo *UserRepository, hash string) *time.Time {
	t.Helper()
	var row models.AuthSession
	if err := repo.database.Where("sid_hash = ?", hash).First(&row).Error; err != nil {
		t.Fatalf("read %s: %v", hash, err)
	}
	return row.RevokedAt
}

// ASVS V7.5.2 (WEB-647): a device sign-out moves the restore fence, so a
// restored backup cannot revive the session it ended. Negative control: a fence
// that refuses leaves the session live and surfaces the refusal.
func TestRevokingASessionMovesTheRestoreFenceAndIsRefusedWithoutIt(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/fence.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "fence-sessions@example.com")
	if err := repo.RegisterAuthSession(ctx, authSessionFixture(owner.ID, "hash-one", now)); err != nil {
		t.Fatal(err)
	}

	fence := &refusingCalendarFeedFence{}
	repo.calendarFeedFence = fence
	if ended, err := repo.RevokeAuthSession(ctx, owner.ID, 1, "hash-one", now); err != nil || !ended {
		t.Fatalf("revoke one = %v, %v", ended, err)
	}
	if fence.sessions != 1 {
		t.Fatalf("revoking one session advanced the fence %d times, want 1", fence.sessions)
	}
	// An id that ends nothing records no revocation.
	for _, hash := range []string{"hash-one", "hash-unknown"} {
		if ended, err := repo.RevokeAuthSession(ctx, owner.ID, 1, hash, now); err != nil || ended {
			t.Fatalf("revoke %s = %v, %v; want nothing ended", hash, ended, err)
		}
	}
	if fence.sessions != 1 {
		t.Fatalf("ending nothing advanced the fence (%d advances, want 1)", fence.sessions)
	}
	if version, err := repo.RevokeOtherAuthSessions(ctx, owner.ID, 1); err != nil || version != 2 {
		t.Fatalf("revoke others = version %d, %v; want 2", version, err)
	}
	if fence.sessions != 2 {
		t.Fatalf("revoking the others advanced the fence %d times in total, want 2", fence.sessions)
	}

	// Sign-in hygiene stays off the fence: a refusing fence must not refuse it.
	if err := repo.RegisterAuthSession(ctx, authSessionFixture(owner.ID, "hash-prior", now)); err != nil {
		t.Fatal(err)
	}
	if ended, err := repo.RevokePriorAuthSession(ctx, owner.ID, "hash-prior", now); err != nil || !ended {
		t.Fatalf("revoke prior = %v, %v", ended, err)
	}
	if fence.sessions != 2 {
		t.Fatalf("the sign-in hygiene revoke moved the fence (%d advances, want 2)", fence.sessions)
	}

	refused := errors.New("fence volume unavailable")
	repo.calendarFeedFence = &refusingCalendarFeedFence{err: refused}
	live := authSessionFixture(owner.ID, "hash-refuse", now)
	live.SessionVersion = 2
	if err := repo.RegisterAuthSession(ctx, live); err != nil {
		t.Fatal(err)
	}
	if ended, err := repo.RevokeAuthSession(ctx, owner.ID, 2, "hash-refuse", now); !errors.Is(err, refused) || ended {
		t.Fatalf("revoke under a refusing fence = %v, %v; want the refusal", ended, err)
	}
	if version, err := repo.RevokeOtherAuthSessions(ctx, owner.ID, 2); !errors.Is(err, refused) || version != 0 {
		t.Fatalf("revoke others under a refusing fence = %d, %v; want the refusal", version, err)
	}
	if authSessionRevokedAt(t, repo, "hash-refuse") != nil || accountSessionVersion(t, repo, owner.ID) != 2 {
		t.Fatal("a refused fence left a session revoked")
	}
}

// The row of an expired session stays for the grace, but it is no device to sign
// out: a list left open answers not found, and nothing is written.
func TestAnExpiredSessionCannotBeSignedOut(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/expired.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "expired@example.com")
	expired := authSessionFixture(owner.ID, "hash-expired", now.Add(-48*time.Hour))
	expired.ExpiresAt = now
	if err := repo.RegisterAuthSession(ctx, expired); err != nil {
		t.Fatal(err)
	}

	if ended, err := repo.RevokeAuthSession(ctx, owner.ID, 1, expired.SIDHash, now); err != nil || ended {
		t.Fatalf("an expired session was signed out: ended=%v err=%v", ended, err)
	}
	row, found, err := repo.findAuthSession(ctx, owner.ID, expired.SIDHash)
	if err != nil || !found || row.RevokedAt != nil {
		t.Fatalf("the refused sign-out changed the row: found=%v revoked=%v err=%v", found, row.RevokedAt, err)
	}
	if ended, err := repo.RevokeAuthSession(ctx, owner.ID, 1, expired.SIDHash, now.Add(-time.Second)); err != nil || !ended {
		t.Fatalf("control: a second before its expiry it can be signed out: ended=%v err=%v", ended, err)
	}
}

// ASVS V7.1.2: registering a session sweeps rows whose token expired more than
// the grace ago, ended or not, and keeps a revoked-but-unexpired row, whose
// tombstone still refuses its cookie.
func TestRegisterAuthSessionSweepsExpiredRowsAndKeepsRevokedUnexpiredOnes(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/sweep.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	owner := createUserForTimezoneTest(t, repo, "sweep@example.com")

	expired := authSessionFixture(owner.ID, "hash-expired", now.Add(-48*time.Hour))
	expired.ExpiresAt = now.Add(-authSessionRowGrace - time.Hour)
	inGrace := authSessionFixture(owner.ID, "hash-in-grace", now.Add(-48*time.Hour))
	inGrace.ExpiresAt = now.Add(-authSessionRowGrace + time.Hour)
	revoked := authSessionFixture(owner.ID, "hash-revoked", now)
	for _, session := range []models.AuthSession{expired, inGrace, revoked} {
		if err := repo.RegisterAuthSession(ctx, session); err != nil {
			t.Fatal(err)
		}
	}
	if ended, err := repo.RevokeAuthSession(ctx, owner.ID, 1, "hash-revoked", now); err != nil || !ended {
		t.Fatalf("revoke = %v, %v", ended, err)
	}

	if err := repo.RegisterAuthSession(ctx, authSessionFixture(owner.ID, "hash-trigger", now)); err != nil {
		t.Fatal(err)
	}
	if left := countWhere(t, repo.database, &models.AuthSession{}, "sid_hash = ?", "hash-expired"); left != 0 {
		t.Fatalf("the expired row survived the sweep (%d)", left)
	}
	if left := countWhere(t, repo.database, &models.AuthSession{}, "sid_hash = ?", "hash-in-grace"); left != 1 {
		t.Fatalf("an unended row inside the grace was swept (%d left)", left)
	}
	if left := countWhere(t, repo.database, &models.AuthSession{}, "sid_hash = ?", "hash-revoked"); left != 1 {
		t.Fatalf("the revoked, unexpired row was swept (%d left)", left)
	}
	gone, err := repo.ResolveAuthSessionRecord(ctx, models.AuthSessionIdleLimits{}, authSessionFixture(owner.ID, "hash-revoked", now), now)
	if err != nil || !gone {
		t.Fatalf("the kept tombstone no longer refuses its cookie: gone=%v err=%v", gone, err)
	}
}

// ASVS V7.4.3: erasing an account removes its registry rows.
func TestDeleteAccountRemovesTheSessionRegistryRows(t *testing.T) {
	repo := NewUserRepository(openSQLiteForMigrationBootstrapTest(t, t.TempDir()+"/erase.db"))
	ctx := context.Background()
	now := time.Now().UTC()
	owner := createUserForTimezoneTest(t, repo, "erase@example.com")
	if err := repo.RegisterAuthSession(ctx, authSessionFixture(owner.ID, "hash-erase", now)); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteAccountAndRelatedData(ctx, shownAccountForTest(t, repo.database, owner.ID)); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	if left := countWhere(t, repo.database, &models.AuthSession{}, "user_id = ?", owner.ID); left != 0 {
		t.Fatalf("%d registry rows survived the erasure", left)
	}
}
