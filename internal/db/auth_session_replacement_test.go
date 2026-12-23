package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ASVS V7.2.4: the write that ends one device also swaps the requester's own
// session for the one its context carries, and an outcome that ends nothing
// swaps nothing.
func TestASVS_V7_2_4_EndingADeviceReplacesTheRequestersSessionInTheSameWrite(t *testing.T) {
	forEachMigrationReplayStore(t, func(t *testing.T, store migrationReplayStore) {
		repo := NewUserRepository(store.open(t))
		now := time.Now().UTC().Truncate(time.Second)
		owner := createUserForTimezoneTest(t, repo, "replaced@example.com")
		stranger := createUserForTimezoneTest(t, repo, "replaced-other@example.com")
		for _, hash := range []string{"hash-me", "hash-target", "hash-bystander"} {
			if err := repo.RegisterAuthSession(context.Background(), authSessionFixture(owner.ID, hash, now)); err != nil {
				t.Fatal(err)
			}
		}
		carrying := func(userID uint, hash string) context.Context {
			row := authSessionFixture(userID, hash, now)
			return models.WithPendingAuthSession(requestFrom(owner.ID, "hash-me"), &models.PendingAuthSession{Row: &row})
		}
		registered := func(hash string) int64 {
			return countWhere(t, repo.database, &models.AuthSession{}, "sid_hash = ?", hash)
		}

		if ended, err := repo.RevokeAuthSession(carrying(owner.ID, "hash-new"), owner.ID, 1, "hash-unknown", now); err != nil || ended {
			t.Fatalf("ending an unknown device = %v, %v; want nothing ended", ended, err)
		}
		if ended, err := repo.RevokeAuthSession(carrying(stranger.ID, "hash-new"), owner.ID, 1, "hash-target", now); !errors.Is(err, ErrAuthSessionUnattributed) || ended {
			t.Fatalf("carrying another owner's session = %v, %v; want the refusal", ended, err)
		}
		row := authSessionFixture(owner.ID, "hash-new", now)
		unbound := models.WithPendingAuthSession(context.Background(), &models.PendingAuthSession{Row: &row})
		if ended, err := repo.RevokeAuthSession(unbound, owner.ID, 1, "hash-target", now); !errors.Is(err, ErrAuthSessionUnattributed) || ended {
			t.Fatalf("a replacement with no request session = %v, %v; want the refusal", ended, err)
		}
		if registered("hash-new") != 0 || authSessionRevokedAt(t, repo, "hash-me") != nil || authSessionRevokedAt(t, repo, "hash-target") != nil {
			t.Fatal("a sign-out that ended nothing still replaced or ended a session")
		}

		if ended, err := repo.RevokeAuthSession(carrying(owner.ID, "hash-new"), owner.ID, 1, "hash-target", now); err != nil || !ended {
			t.Fatalf("ending the device = %v, %v", ended, err)
		}
		if authSessionRevokedAt(t, repo, "hash-target") == nil || authSessionRevokedAt(t, repo, "hash-me") == nil {
			t.Fatal("the ended device or the replaced session is still live")
		}
		if registered("hash-new") != 1 || authSessionRevokedAt(t, repo, "hash-new") != nil {
			t.Fatal("the replacement session is not live")
		}
		if authSessionRevokedAt(t, repo, "hash-bystander") != nil {
			t.Fatal("a device nobody named was ended")
		}
	})
}
