package db

import (
	"context"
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
		revoked, err := repo.RevokeAuthSession(ctx, owner.ID, "hash-c", now)
		if err != nil || revoked {
			t.Fatalf("revoking another owner's hash = %v, %v; want false", revoked, err)
		}
		if revoked, err = repo.RevokeAuthSession(ctx, owner.ID, "hash-b", now); err != nil || !revoked {
			t.Fatalf("revoking own session = %v, %v; want true", revoked, err)
		}

		// A revoked session stays refused when its cookie is seen again.
		gone, err := repo.ResolveAuthSessionRecord(ctx, authSessionFixture(owner.ID, "hash-b", now), now)
		if err != nil || !gone {
			t.Fatalf("revoked session resolved as live: gone=%v err=%v", gone, err)
		}
		if gone, err = repo.ResolveAuthSessionRecord(ctx, authSessionFixture(owner.ID, "hash-a", now), now); err != nil || gone {
			t.Fatalf("live session resolved as revoked: gone=%v err=%v", gone, err)
		}
		// A session the registry has never seen is registered, not refused.
		if gone, err = repo.ResolveAuthSessionRecord(ctx, authSessionFixture(owner.ID, "hash-new", now), now); err != nil || gone {
			t.Fatalf("pre-upgrade cookie refused: gone=%v err=%v", gone, err)
		}

		count, err := repo.RevokeOtherAuthSessions(ctx, owner.ID, "hash-a", now)
		if err != nil || count != 1 {
			t.Fatalf("revoke others ended %d (err %v), want 1 (hash-new)", count, err)
		}
		if rows, _ = repo.ListActiveAuthSessions(ctx, other.ID, 1, now); len(rows) != 1 {
			t.Fatalf("another owner's session was touched: %+v", rows)
		}

		if _, err := repo.RevokeAuthSession(ctx, 0, "hash-a", now); err == nil {
			t.Fatal("a zero owner id was accepted")
		}
		if _, err := repo.RevokeOtherAuthSessions(ctx, owner.ID, "", now); err == nil {
			t.Fatal("revoke-others without the kept session was accepted")
		}
	})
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
	if _, err := repo.ResolveAuthSessionRecord(ctx, authSessionFixture(owner.ID, "hash-seen", now), now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !lastSeen().Equal(now) {
		t.Fatalf("last_seen_at moved inside the interval: %v", lastSeen())
	}
	later := now.Add(2 * time.Minute)
	if _, err := repo.ResolveAuthSessionRecord(ctx, authSessionFixture(owner.ID, "hash-seen", now), later); err != nil {
		t.Fatal(err)
	}
	if !lastSeen().Equal(later) {
		t.Fatalf("last_seen_at = %v after the interval, want %v", lastSeen(), later)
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
	if err := repo.DeleteAccountAndRelatedData(ctx, owner.ID); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	if left := countWhere(t, repo.database, &models.AuthSession{}, "user_id = ?", owner.ID); left != 0 {
		t.Fatalf("%d registry rows survived the erasure", left)
	}
}
