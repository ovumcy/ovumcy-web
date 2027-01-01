package db

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TestRegisterPickupTokenRepositoryIssueConsumeTTL locks the single-use +
// TTL contract of the register pickup nonce: a successful Consume marks the
// row consumed in the same transaction (replay is indistinguishable from
// missing), expired rows never consume, and DeleteExpired drops only the
// expired ones.
// assertPickupConsume consumes nonce at time `at` and asserts the returned
// (userID, ok) pair, folding the repeated Consume-and-check blocks out of the
// scenario so its cyclomatic complexity stays in range.
func assertPickupConsume(t *testing.T, repo *RegisterPickupTokenRepository, nonce string, at time.Time, wantUserID uint, wantOK bool) {
	t.Helper()
	userID, ok, err := repo.Consume(context.Background(), nonce, at)
	requireNoErr(t, err, "consume "+nonce)
	if ok != wantOK || userID != wantUserID {
		t.Fatalf("consume %q = (%d, %t), want (%d, %t)", nonce, userID, ok, wantUserID, wantOK)
	}
}

func TestRegisterPickupTokenRepositoryIssueConsumeTTL(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "pickup.db"))
	repo := NewRegisterPickupTokenRepository(database)
	// Issue purges expired rows against the real clock, so the TTL anchors
	// here must be near-now for "expired" and "future" to mean the same thing
	// to the repository and to the assertions.
	base := time.Now().UTC().Truncate(time.Second)

	// Issue validation.
	if err := repo.Issue(context.Background(), "", 42, base.Add(5*time.Minute)); err == nil {
		t.Fatal("expected empty nonce to be rejected")
	}
	if err := repo.Issue(context.Background(), "nonce-a", 0, base.Add(5*time.Minute)); err == nil {
		t.Fatal("expected zero user id to be rejected")
	}
	if err := repo.Issue(context.Background(), "nonce-a", 42, time.Time{}); err == nil {
		t.Fatal("expected zero expiry to be rejected")
	}

	// Issue + consume returns the original user id once; replay is an
	// indistinguishable no-op (single-use).
	requireNoErr(t, repo.Issue(context.Background(), "nonce-a", 42, base.Add(5*time.Minute)), "issue nonce-a")
	assertPickupConsume(t, repo, "nonce-a", base, 42, true)
	assertPickupConsume(t, repo, "nonce-a", base, 0, false)

	// Expired token cannot be consumed.
	requireNoErr(t, repo.Issue(context.Background(), "nonce-expired", 7, base.Add(-1*time.Minute)), "issue expired")
	assertPickupConsume(t, repo, "nonce-expired", base, 0, false)

	// Missing / empty nonce never consume.
	assertPickupConsume(t, repo, "does-not-exist", base, 0, false)
	assertPickupConsume(t, repo, "", base, 0, false)

	// DeleteExpired drops only expired rows.
	requireNoErr(t, repo.Issue(context.Background(), "nonce-future", 9, base.Add(5*time.Minute)), "issue future")
	requireNoErr(t, repo.Issue(context.Background(), "nonce-stale", 9, base.Add(-2*time.Minute)), "issue stale")
	requireNoErr(t, repo.DeleteExpired(context.Background(), base), "delete expired")
	assertPickupConsume(t, repo, "nonce-stale", base, 0, false)
	assertPickupConsume(t, repo, "nonce-future", base, 9, true)
}

// TestRegisterPickupTokenRepositoryIssuePurgesExpiredRows pins the retention
// contract: rows are only ever created by Issue, and Issue drops every row
// whose TTL has lapsed, so the table stays bounded without any background
// job or operator action.
func TestRegisterPickupTokenRepositoryIssuePurgesExpiredRows(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "pickup-purge.db"))
	repo := NewRegisterPickupTokenRepository(database)
	now := time.Now().UTC()

	// Seed one already-expired and one consumed-but-expired row.
	if err := repo.Issue(context.Background(), "stale-unconsumed", 7, now.Add(-10*time.Minute)); err != nil {
		t.Fatalf("issue stale: %v", err)
	}
	if err := repo.Issue(context.Background(), "stale-consumed", 8, now.Add(-5*time.Minute)); err != nil {
		t.Fatalf("issue stale consumed: %v", err)
	}

	countRows := func() int64 {
		var count int64
		if err := database.Model(&models.RegisterPickupToken{}).Count(&count).Error; err != nil {
			t.Fatalf("count rows: %v", err)
		}
		return count
	}
	// The second Issue already purged the first stale row, so at most the
	// freshly inserted row remains plus nothing older.
	if got := countRows(); got != 1 {
		t.Fatalf("after second issue: %d rows, want 1 (purge-on-issue)", got)
	}

	// A live issue purges the remaining expired rows and leaves only itself.
	if err := repo.Issue(context.Background(), "live", 9, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("issue live: %v", err)
	}
	if got := countRows(); got != 1 {
		t.Fatalf("after live issue: %d rows, want only the live row", got)
	}
	if userID, ok, err := repo.Consume(context.Background(), "live", now); err != nil || !ok || userID != 9 {
		t.Fatalf("live consume = (%d, %t, %v), want (9, true, nil)", userID, ok, err)
	}

	// Purge errors propagate and roll the insert back: with the table gone
	// the in-transaction delete fails before the create runs.
	if err := database.Exec("DROP TABLE register_pickup_tokens").Error; err != nil {
		t.Fatalf("drop register_pickup_tokens: %v", err)
	}
	if err := repo.Issue(context.Background(), "after-drop", 11, now.Add(5*time.Minute)); err == nil {
		t.Fatal("expected Issue to surface the purge error")
	}

	// Repository errors propagate: a closed connection surfaces from the
	// purge+insert transaction instead of being swallowed.
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("database.DB(): %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sql db: %v", err)
	}
	if err := repo.Issue(context.Background(), "after-close", 10, now.Add(5*time.Minute)); err == nil {
		t.Fatal("expected Issue on a closed database to fail")
	}
}

// TestRegisterPickupTokenRepositoryPeek covers the read-only Peek contract:
// unlike Consume, a successful Peek must NOT spend the token, so a live
// token stays consumable by a following Consume. Peek shares Consume's
// indistinguishable-outcomes contract for missing/consumed/expired rows —
// see Peek's own doc comment.
func TestRegisterPickupTokenRepositoryPeek(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "pickup-peek.db"))
	repo := NewRegisterPickupTokenRepository(database)
	base := time.Now().UTC().Truncate(time.Second)

	assertPeek := func(nonce string, at time.Time, wantUserID uint, wantOK bool) {
		t.Helper()
		userID, ok, err := repo.Peek(context.Background(), nonce, at)
		requireNoErr(t, err, "peek "+nonce)
		if ok != wantOK || userID != wantUserID {
			t.Fatalf("peek %q = (%d, %t), want (%d, %t)", nonce, userID, ok, wantUserID, wantOK)
		}
	}

	// Live token: Peek reports it without spending it, so a following Consume
	// still succeeds exactly once.
	requireNoErr(t, repo.Issue(context.Background(), "peek-live", 42, base.Add(5*time.Minute)), "issue peek-live")
	assertPeek("peek-live", base, 42, true)
	assertPeek("peek-live", base, 42, true)
	assertPickupConsume(t, repo, "peek-live", base, 42, true)
	assertPickupConsume(t, repo, "peek-live", base, 0, false)

	// Consumed token: Peek must not resurrect it.
	requireNoErr(t, repo.Issue(context.Background(), "peek-consumed", 43, base.Add(5*time.Minute)), "issue peek-consumed")
	assertPickupConsume(t, repo, "peek-consumed", base, 43, true)
	assertPeek("peek-consumed", base, 0, false)

	// Expired token.
	requireNoErr(t, repo.Issue(context.Background(), "peek-expired", 44, base.Add(-1*time.Minute)), "issue peek-expired")
	assertPeek("peek-expired", base, 0, false)

	// Unknown / blank / whitespace nonce.
	assertPeek("peek-does-not-exist", base, 0, false)
	assertPeek("", base, 0, false)
	assertPeek("   ", base, 0, false)

	// A zero `now` is treated as the current time, so a token whose TTL is
	// still ahead of the real clock is reported live.
	requireNoErr(t, repo.Issue(context.Background(), "peek-zero-now", 45, time.Now().UTC().Add(5*time.Minute)), "issue peek-zero-now")
	assertPeek("peek-zero-now", time.Time{}, 45, true)

	// A row whose user_id is 0: the schema has no CHECK forbidding it (only
	// NOT NULL, which 0 satisfies), and Issue's own validation is the only
	// barrier — bypassed here with a direct insert to reach the row.UserID
	// == 0 branch. Peek must refuse it exactly like a missing row.
	requireNoErr(t, database.Exec(
		"INSERT INTO register_pickup_tokens (nonce, user_id, expires_at, created_at) VALUES (?, 0, ?, ?)",
		"peek-zero-user", base.Add(5*time.Minute), base,
	).Error, "insert zero-user-id row")
	assertPeek("peek-zero-user", base, 0, false)

	// Repository errors propagate: a closed connection surfaces from Peek
	// instead of being folded into the not-found outcome.
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("database.DB(): %v", err)
	}
	requireNoErr(t, sqlDB.Close(), "close sql db")
	if _, _, err := repo.Peek(context.Background(), "peek-live", base); err == nil {
		t.Fatal("expected Peek on a closed database to fail")
	}
}

// TestOIDCLogoutStateRepositorySaveFindTTL covers the OIDC logout-state
// persistence: save/find round-trip, session_id upsert, not-found, targeted
// delete, and TTL sweep.
// assertLogoutState finds sessionID and asserts presence, plus — when present
// and wantEndpoint is set — the mutable columns, collapsing the repeated
// find-and-check blocks out of the scenario.
func assertLogoutState(t *testing.T, repo *OIDCLogoutStateRepository, sessionID string, wantOK bool, wantEndpoint, wantHint string) {
	t.Helper()
	got, ok, err := repo.FindBySessionID(context.Background(), sessionID, ttlLogoutStateOwnerID)
	requireNoErr(t, err, "find "+sessionID)
	if ok != wantOK {
		t.Fatalf("find %q ok=%t, want %t", sessionID, ok, wantOK)
	}
	if wantOK && wantEndpoint != "" && (got.EndSessionEndpoint != wantEndpoint || got.IDTokenHint != wantHint) {
		t.Fatalf("find %q returned %#v, want endpoint=%q hint=%q", sessionID, got, wantEndpoint, wantHint)
	}
}

func TestOIDCLogoutStateRepositorySaveFindTTL(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "logout.db"))
	repo := NewOIDCLogoutStateRepository(database)
	seedLogoutStateOwners(t, database, ttlLogoutStateOwnerID)
	base := time.Date(2026, time.June, 9, 12, 0, 0, 0, time.UTC)

	newState := func(sessionID, endpoint, hint string, expiresAt time.Time) *models.OIDCLogoutState {
		return &models.OIDCLogoutState{
			SessionID:             sessionID,
			UserID:                ttlLogoutStateOwnerID,
			EndSessionEndpoint:    endpoint,
			IDTokenHint:           hint,
			PostLogoutRedirectURL: "https://ovumcy.example.com/login",
			ExpiresAt:             expiresAt,
		}
	}

	// nil is a no-op.
	requireNoErr(t, repo.Save(context.Background(), nil), "save nil")

	requireNoErr(t, repo.Save(context.Background(), newState("sess-1", "https://id.example.com/logout", "hint-1", base.Add(10*time.Minute))), "save")
	assertLogoutState(t, repo, "sess-1", true, "https://id.example.com/logout", "hint-1")

	// Upsert on session_id conflict updates the mutable columns.
	requireNoErr(t, repo.Save(context.Background(), newState("sess-1", "https://id.example.com/logout-v2", "hint-2", base.Add(10*time.Minute))), "re-save")
	assertLogoutState(t, repo, "sess-1", true, "https://id.example.com/logout-v2", "hint-2")

	// Missing session.
	assertLogoutState(t, repo, "nope", false, "", "")

	// Targeted delete.
	requireNoErr(t, repo.DeleteBySessionID(context.Background(), "sess-1", ttlLogoutStateOwnerID), "delete")
	assertLogoutState(t, repo, "sess-1", false, "", "")

	// TTL sweep drops only expired rows.
	requireNoErr(t, repo.Save(context.Background(), newState("valid", "https://id.example.com/l", "h", base.Add(10*time.Minute))), "save valid")
	requireNoErr(t, repo.Save(context.Background(), newState("stale", "https://id.example.com/l", "h", base.Add(-1*time.Minute))), "save stale")
	requireNoErr(t, repo.DeleteExpired(context.Background(), base), "delete expired")
	assertLogoutState(t, repo, "stale", false, "", "")
	assertLogoutState(t, repo, "valid", true, "", "")
}

// ttlLogoutStateOwnerID is the owner every row in
// TestOIDCLogoutStateRepositorySaveFindTTL belongs to; the scenario there is
// about persistence and TTL, so it stays with one owner throughout.
const ttlLogoutStateOwnerID uint = 7

// seedLogoutStateOwners inserts owner rows with fixed ids: Save refuses a
// logout state whose owner row does not exist.
func seedLogoutStateOwners(t *testing.T, database *gorm.DB, ids ...uint) {
	t.Helper()
	for _, id := range ids {
		if err := database.Exec(
			`INSERT INTO users (id, email, password_hash, role, created_at) VALUES (?, ?, 'test-hash', 'owner', CURRENT_TIMESTAMP)`,
			id, fmt.Sprintf("logout-owner-%d@example.com", id),
		).Error; err != nil {
			t.Fatalf("insert owner %d: %v", id, err)
		}
	}
}

// A logout state for an owner row that is gone (erased, or never there) is
// refused, so no end-session material outlives the account it belongs to.
func TestOIDCLogoutStateRepositoryRefusesASaveForAnErasedOwner(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "logout-erased.db"))
	repo := NewOIDCLogoutStateRepository(database)
	users := NewUserRepository(database)
	ctx := context.Background()
	const owner uint = 21
	seedLogoutStateOwners(t, database, owner)
	state := func(sessionID string) *models.OIDCLogoutState {
		return &models.OIDCLogoutState{
			SessionID:             sessionID,
			UserID:                owner,
			EndSessionEndpoint:    "https://id.example.com/logout",
			IDTokenHint:           "hint",
			PostLogoutRedirectURL: "https://ovumcy.example.com/login",
			ExpiresAt:             time.Now().Add(time.Hour).UTC(),
		}
	}

	requireNoErr(t, repo.Save(ctx, state("before-erasure")), "save while the owner exists")
	requireNoErr(t, users.DeleteAccountAndRelatedData(ctx, shownAccountForTest(t, database, owner)), "erase the owner")
	if err := repo.Save(ctx, state("after-erasure")); !errors.Is(err, ErrOIDCLogoutStateUnattributed) {
		t.Fatalf("a save for an erased owner must be refused, got %v", err)
	}
	var left int64
	requireNoErr(t, database.Model(&models.OIDCLogoutState{}).Where("user_id = ?", owner).Count(&left).Error, "count")
	if left != 0 {
		t.Fatalf("%d logout state row(s) outlived the erased owner", left)
	}
}

// TestOIDCLogoutStateRepositoryScopesReadsAndDeletesToTheOwner pins the
// privacy boundary on the OIDC logout-state table: an instance may host more
// than one independent owner, and end-session material (the raw id_token_hint
// among it) is per-owner data. A session id is not a secret the way that hint
// is — it travels in a sealed cookie and is echoed back — so the predicate
// pairs it with the owner rather than trusting it alone.
//
// The row here belongs to owner B. Owner A asking for it by the very session
// id it is keyed on must see nothing, and owner A's delete must leave it
// standing. Both assertions are negative, so each has its positive anchor in
// the same test: owner B reads the row back and owner B's delete removes it —
// without those, a repository that found and deleted nothing at all would pass.
func TestOIDCLogoutStateRepositoryScopesReadsAndDeletesToTheOwner(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "logout-owner.db"))
	repo := NewOIDCLogoutStateRepository(database)
	ctx := context.Background()

	const (
		ownerA    uint = 11
		ownerB    uint = 12
		sessionID      = "sess-owned-by-b"
	)
	seedLogoutStateOwners(t, database, ownerA, ownerB)

	requireNoErr(t, repo.Save(ctx, &models.OIDCLogoutState{
		SessionID:             sessionID,
		UserID:                ownerB,
		EndSessionEndpoint:    "https://id.example.com/logout",
		IDTokenHint:           "owner-b-id-token",
		PostLogoutRedirectURL: "https://ovumcy.example.com/login",
		ExpiresAt:             time.Now().Add(time.Hour).UTC(),
	}), "save owner B state")

	got, found, err := repo.FindBySessionID(ctx, sessionID, ownerA)
	requireNoErr(t, err, "owner A find")
	if found {
		t.Fatalf("owner %d read owner %d's provider-logout state by session id: the lookup is not scoped to the owner (got %#v)", ownerA, ownerB, got)
	}

	requireNoErr(t, repo.DeleteBySessionID(ctx, sessionID, ownerA), "owner A delete")
	if _, stillThere, err := repo.FindBySessionID(ctx, sessionID, ownerB); err != nil || !stillThere {
		t.Fatalf("owner %d's delete removed owner %d's row: the delete is not scoped to the owner (found=%t, err=%v)", ownerA, ownerB, stillThere, err)
	}

	// A zero owner is invalid input, never "any owner": were it widened, the
	// two refusals above would be one forgotten argument away from undone.
	if _, found, err := repo.FindBySessionID(ctx, sessionID, 0); !errors.Is(err, ErrOIDCLogoutStateUnattributed) || found {
		t.Fatalf("find with no owner must be refused, got found=%t err=%v", found, err)
	}
	if err := repo.DeleteBySessionID(ctx, sessionID, 0); !errors.Is(err, ErrOIDCLogoutStateUnattributed) {
		t.Fatalf("delete with no owner must be refused, got %v", err)
	}
	if err := repo.Save(ctx, &models.OIDCLogoutState{
		SessionID:          "sess-unattributed",
		EndSessionEndpoint: "https://id.example.com/logout",
		IDTokenHint:        "hint",
		ExpiresAt:          time.Now().Add(time.Hour).UTC(),
	}); !errors.Is(err, ErrOIDCLogoutStateUnattributed) {
		t.Fatalf("saving a row no owner can be reached by must be refused, got %v", err)
	}

	// Positive anchors: owner B's own read and delete work, so the refusals
	// above are about the owner and not about a repository that does nothing.
	if _, found, err := repo.FindBySessionID(ctx, sessionID, ownerB); err != nil || !found {
		t.Fatalf("owner %d must read their own state back (found=%t, err=%v)", ownerB, found, err)
	}
	requireNoErr(t, repo.DeleteBySessionID(ctx, sessionID, ownerB), "owner B delete")
	if _, found, err := repo.FindBySessionID(ctx, sessionID, ownerB); err != nil || found {
		t.Fatalf("owner %d's own delete must remove their row (found=%t, err=%v)", ownerB, found, err)
	}
}

// refuseOwnerRowLockReads makes every owner-row read that takes a lock fail
// with the returned error, on whatever dialect the database is.
func refuseOwnerRowLockReads(t *testing.T, database *gorm.DB) error {
	t.Helper()
	injected := errors.New("injected owner row lock failure")
	if err := database.Callback().Query().Before("gorm:query").Register("test:refuse_owner_lock_read", func(tx *gorm.DB) {
		if _, locking := tx.Statement.Clauses["FOR"]; locking && tx.Statement.Table == "users" {
			_ = tx.AddError(injected)
		}
	}); err != nil {
		t.Fatalf("register callback: %v", err)
	}
	return injected
}

// A failed owner lookup in the save comes back as the error and writes nothing.
func TestOIDCLogoutStateRepositorySaveReturnsAFailedOwnerLookup(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "logout-lookup-fault.db"))
	const owner uint = 41
	seedLogoutStateOwners(t, database, owner)
	injected := refuseOwnerRowLockReads(t, database)

	err := NewOIDCLogoutStateRepository(database).Save(context.Background(), &models.OIDCLogoutState{
		SessionID:             "lookup-fault",
		UserID:                owner,
		EndSessionEndpoint:    "https://id.example.com/logout",
		IDTokenHint:           "hint",
		PostLogoutRedirectURL: "https://ovumcy.example.com/login",
		ExpiresAt:             time.Now().Add(time.Hour).UTC(),
	})
	if !errors.Is(err, injected) {
		t.Fatalf("expected the failed owner lookup back, got %v", err)
	}
	var rows int64
	requireNoErr(t, database.Model(&models.OIDCLogoutState{}).Where("user_id = ?", owner).Count(&rows).Error, "count")
	if rows != 0 {
		t.Fatalf("a failed lookup left %d logout state row(s)", rows)
	}
}

// A failed owner-row lock in the operator erasure aborts it before any child
// row goes: the account and its logout state stay whole.
func TestDeleteAccountAndRelatedDataReturnsAFailedOwnerRowLock(t *testing.T) {
	database := openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "erasure-lock-fault.db"))
	const owner uint = 42
	seedLogoutStateOwners(t, database, owner)
	requireNoErr(t, NewOIDCLogoutStateRepository(database).Save(context.Background(), &models.OIDCLogoutState{
		SessionID:             "kept-on-failure",
		UserID:                owner,
		EndSessionEndpoint:    "https://id.example.com/logout",
		IDTokenHint:           "hint",
		PostLogoutRedirectURL: "https://ovumcy.example.com/login",
		ExpiresAt:             time.Now().Add(time.Hour).UTC(),
	}), "save before the fault")
	shown := shownAccountForTest(t, database, owner)
	injected := refuseOwnerRowLockReads(t, database)

	err := NewUserRepository(database).DeleteAccountAndRelatedData(context.Background(), shown)
	if !errors.Is(err, injected) {
		t.Fatalf("expected the failed owner-row lock back, got %v", err)
	}
	var users, states int64
	requireNoErr(t, database.Model(&models.User{}).Where("id = ?", owner).Count(&users).Error, "count users")
	requireNoErr(t, database.Model(&models.OIDCLogoutState{}).Where("user_id = ?", owner).Count(&states).Error, "count states")
	if users != 1 || states != 1 {
		t.Fatalf("a failed lock must erase nothing, left users=%d states=%d", users, states)
	}
}

// settledWithin reports whether done delivers a value inside the window; the
// two lock-order scenarios below use it to assert a call is genuinely WAITING
// on a row lock, then that it finishes once the lock is released.
func settledWithin[T any](done <-chan T, window time.Duration) (T, bool) {
	select {
	case value := <-done:
		return value, true
	case <-time.After(window):
		var zero T
		return zero, false
	}
}

// SQLite drops the FOR SHARE / FOR UPDATE clauses, so only Postgres can show
// the logout-state save and the operator erasure serializing on the owner row.
// Skips without Docker unless OVUMCY_REQUIRE_POSTGRES=1 (see
// startPostgresTestConfig).
func TestOIDCLogoutStateSaveAndErasureSerializeOnTheOwnerRowOnPostgres(t *testing.T) {
	database := openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t))
	repo := NewOIDCLogoutStateRepository(database)
	users := NewUserRepository(database)
	ctx := context.Background()
	state := func(owner uint, sessionID string) *models.OIDCLogoutState {
		return &models.OIDCLogoutState{
			SessionID:             sessionID,
			UserID:                owner,
			EndSessionEndpoint:    "https://id.example.com/logout",
			IDTokenHint:           "hint",
			PostLogoutRedirectURL: "https://ovumcy.example.com/login",
			ExpiresAt:             time.Now().Add(time.Hour).UTC(),
		}
	}
	rowsFor := func(owner uint) int64 {
		var count int64
		requireNoErr(t, database.Model(&models.OIDCLogoutState{}).Where("user_id = ?", owner).Count(&count).Error, "count")
		return count
	}

	t.Run("a save arriving while the erasure holds the owner row waits, then finds no owner", func(t *testing.T) {
		const owner uint = 31
		seedLogoutStateOwners(t, database, owner)
		erasure := database.Begin()
		requireNoErr(t, erasure.Error, "begin erasure")
		defer erasure.Rollback()
		var locked []models.User
		requireNoErr(t, erasure.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Where("id = ?", owner).Find(&locked).Error, "lock the owner row")

		saved := make(chan error, 1)
		go func() { saved <- repo.Save(ctx, state(owner, "racing-save")) }()
		if _, finished := settledWithin(saved, 750*time.Millisecond); finished {
			t.Fatal("the save did not wait on the owner row the erasure holds")
		}

		requireNoErr(t, erasure.Exec(`DELETE FROM oidc_logout_states WHERE user_id = ?`, owner).Error, "erase the logout states")
		requireNoErr(t, erasure.Exec(`DELETE FROM users WHERE id = ?`, owner).Error, "erase the owner")
		requireNoErr(t, erasure.Commit().Error, "commit the erasure")

		err, finished := settledWithin(saved, 5*time.Second)
		if !finished {
			t.Fatal("the save never resumed after the erasure committed")
		}
		if !errors.Is(err, ErrOIDCLogoutStateUnattributed) {
			t.Fatalf("a save that lost the race to the erasure must find no owner, got %v", err)
		}
		if left := rowsFor(owner); left != 0 {
			t.Fatalf("%d logout state row(s) outlived the erased owner", left)
		}
	})

	t.Run("an erasure arriving while a save holds the owner row waits, then erases the saved state", func(t *testing.T) {
		const owner uint = 32
		seedLogoutStateOwners(t, database, owner)
		save := database.Begin()
		requireNoErr(t, save.Error, "begin save")
		defer save.Rollback()
		var held []uint
		requireNoErr(t, save.Model(&models.User{}).Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).Where("id = ?", owner).Pluck("id", &held).Error, "share-lock the owner row")
		if len(held) != 1 {
			t.Fatalf("expected the owner row to be locked, got %v", held)
		}

		shown := shownAccountForTest(t, database, owner)
		erased := make(chan error, 1)
		go func() { erased <- users.DeleteAccountAndRelatedData(ctx, shown) }()
		if _, finished := settledWithin(erased, 750*time.Millisecond); finished {
			t.Fatal("the erasure did not wait on the owner row the save holds")
		}

		requireNoErr(t, save.Create(state(owner, "winning-save")).Error, "write the state under the lock")
		requireNoErr(t, save.Commit().Error, "commit the save")

		err, finished := settledWithin(erased, 5*time.Second)
		if !finished {
			t.Fatal("the erasure never resumed after the save committed")
		}
		requireNoErr(t, err, "erasure")
		if left := rowsFor(owner); left != 0 {
			t.Fatalf("%d logout state row(s) outlived the erased owner", left)
		}
	})
}
