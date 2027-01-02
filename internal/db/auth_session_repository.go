package db

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrAuthSessionUnattributed refuses a registry operation that names no owner or
// no session: every query below is scoped to (sid_hash, user_id), and a missing
// operand must not widen it.
var ErrAuthSessionUnattributed = errors.New("auth session registry operation requires a user id and a session hash")

// AuthSessionLastSeenInterval bounds how often a request moves last_seen_at, so
// the registry costs one write per device per interval rather than one per
// request.
const AuthSessionLastSeenInterval = time.Minute

// RegisterAuthSession records an issued session. A second registration of the
// same hash changes nothing: the first row, including a revocation, stands.
func (repo *UserRepository) RegisterAuthSession(ctx context.Context, session models.AuthSession) error {
	if err := insertAuthSession(repo.database.WithContext(ctx), session); err != nil {
		return err
	}
	// Housekeeping, never part of the registration.
	_ = repo.sweepExpiredAuthSessions(ctx, time.Now())
	return nil
}

// authSessionRowGrace is how long a session's row outlives its token, whether
// the session was ended or not. A server clock that ran ahead makes a valid
// token look expired, and without its row ResolveAuthSessionRecord would
// register the session as new once the clock is set right: an ended one would
// be live again, and one past its idle limit would count as just used.
const authSessionRowGrace = 30 * 24 * time.Hour

// sweepExpiredAuthSessions deletes rows whose token no request can present any
// more.
func (repo *UserRepository) sweepExpiredAuthSessions(ctx context.Context, now time.Time) error {
	return repo.database.WithContext(ctx).
		Where("expires_at <= ?", now.UTC().Add(-authSessionRowGrace)).
		Delete(&models.AuthSession{}).Error
}

// insertAuthSession writes one registry row on the handle it is given, which is
// a rotating write's transaction when the session was sealed inside one.
func insertAuthSession(database *gorm.DB, session models.AuthSession) error {
	if session.UserID == 0 || strings.TrimSpace(session.SIDHash) == "" {
		return ErrAuthSessionUnattributed
	}
	session.CreatedAt = session.CreatedAt.UTC()
	session.LastSeenAt = session.LastSeenAt.UTC()
	session.ExpiresAt = session.ExpiresAt.UTC()
	session.RevokedAt = nil
	return database.Clauses(clause.OnConflict{DoNothing: true}).Create(&session).Error
}

// ResolveAuthSessionRecord answers whether the session behind seed may be used.
// A session the registry has never seen (a cookie issued before the table
// existed) is registered from seed; a revoked one is reported revoked; a live
// one has its last_seen_at moved at most once per AuthSessionLastSeenInterval.
// One unused past limits is ended and answered with models.ErrAuthSessionIdle,
// unless limits.ForSignOut lets it through to be signed out.
// The recorded time is the only evidence of use, so a database that takes no
// write ends even an active session once the limit has passed.
func (repo *UserRepository) ResolveAuthSessionRecord(ctx context.Context, limits models.AuthSessionIdleLimits, seed models.AuthSession, now time.Time) (bool, error) {
	if seed.UserID == 0 || strings.TrimSpace(seed.SIDHash) == "" {
		return false, ErrAuthSessionUnattributed
	}
	row, found, err := repo.findAuthSession(ctx, seed.UserID, seed.SIDHash)
	if err != nil {
		return false, err
	}
	if !found {
		seed.LastSeenAt = now
		if err := repo.RegisterAuthSession(ctx, seed); err != nil {
			return false, err
		}
		row, found, err = repo.findAuthSession(ctx, seed.UserID, seed.SIDHash)
		if err != nil {
			return false, err
		}
		if !found {
			// The hash is registered under another owner: refuse rather than share it.
			return true, nil
		}
	}
	if row.RevokedAt != nil {
		if limits.JustEnded != nil {
			*limits.JustEnded = now.Sub(*row.RevokedAt).Abs() < models.EndedAuthSessionCookieGrace
		}
		return true, nil
	}
	if limits.Exceeded(row, now) {
		if limits.ForSignOut {
			if limits.PastLimit != nil {
				*limits.PastLimit = true
			}
			return false, nil
		}
		// The tombstone keeps the session ended if the limit is raised later. This
		// request is refused whether or not it can be written.
		if _, err := repo.RevokePriorAuthSession(ctx, seed.UserID, seed.SIDHash, now); err != nil {
			return false, models.ErrAuthSessionIdleNotEnded
		}
		return false, models.ErrAuthSessionIdle
	}
	// Abs: a time left ahead of now by a clock set back is corrected too.
	if now.UTC().Sub(row.LastSeenAt).Abs() >= AuthSessionLastSeenInterval {
		// Best effort: the bookkeeping must not turn a page read into a failure
		// while the database takes no write.
		_ = repo.database.WithContext(ctx).Model(&models.AuthSession{}).
			Where("sid_hash = ? AND user_id = ? AND revoked_at IS NULL", seed.SIDHash, seed.UserID).
			Update("last_seen_at", now.UTC()).Error
	}
	return false, nil
}

func (repo *UserRepository) findAuthSession(ctx context.Context, userID uint, sidHash string) (models.AuthSession, bool, error) {
	var row models.AuthSession
	err := repo.database.WithContext(ctx).
		Where("sid_hash = ? AND user_id = ?", sidHash, userID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.AuthSession{}, false, nil
	}
	if err != nil {
		return models.AuthSession{}, false, err
	}
	return row, true, nil
}

// ListActiveAuthSessions returns the owner's unrevoked, unexpired sessions at
// the account's current session version, most recently used first.
func (repo *UserRepository) ListActiveAuthSessions(ctx context.Context, userID uint, sessionVersion int, now time.Time) ([]models.AuthSession, error) {
	if userID == 0 {
		return nil, ErrAuthSessionUnattributed
	}
	var rows []models.AuthSession
	if err := repo.database.WithContext(ctx).
		Where("user_id = ? AND session_version = ? AND revoked_at IS NULL AND expires_at > ?", userID, sessionVersion, now.UTC()).
		Order("last_seen_at DESC, created_at DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// RevokeAuthSession tombstones one of the owner's sessions while the requester
// is still entitled to: the account is at sessionVersion, the version the
// re-authentication was verified against, and the requester's own session has
// not been ended (requireLiveRequestSessionTx); otherwise it is
// models.ErrAuthSessionVersionChanged and nothing is written. It reports false
// when the owner has no live session with that hash, which is also what another
// owner's hash answers. A session ctx carries for the requester
// (models.WithPendingAuthSession) replaces the requester's own in the same
// transaction.
func (repo *UserRepository) RevokeAuthSession(ctx context.Context, userID uint, sessionVersion int, sidHash string, now time.Time) (bool, error) {
	if userID == 0 || strings.TrimSpace(sidHash) == "" {
		return false, ErrAuthSessionUnattributed
	}
	// Asked before the fence moves, or an unknown, expired or already ended id
	// would record a revocation that never happened. The write below asks again.
	target, found, err := repo.findAuthSession(ctx, userID, sidHash)
	if err != nil {
		return false, err
	}
	if !found || target.RevokedAt != nil || !target.ExpiresAt.After(now) {
		return false, nil
	}
	var affected int64
	err = repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		if err := requireOwnerSessionVersionForUpdate(ctx, tx, userID, sessionVersion); err != nil {
			return err
		}
		result := tx.Model(&models.AuthSession{}).
			Where("sid_hash = ? AND user_id = ? AND session_version = ? AND revoked_at IS NULL", sidHash, userID, sessionVersion).
			Update("revoked_at", now.UTC())
		affected = result.RowsAffected
		if result.Error != nil || affected == 0 {
			return result.Error
		}
		return replaceRequestSessionTx(ctx, tx, userID, now)
	})
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// replaceRequestSessionTx registers the session ctx carries for the requester
// and tombstones the one the request was authenticated with. Both happen under
// the owner row lock the caller holds: between two transactions, a sign-out of
// this device from another one would end the old session and miss the new.
func replaceRequestSessionTx(ctx context.Context, tx *gorm.DB, userID uint, now time.Time) error {
	pending := models.PendingAuthSessionFrom(ctx)
	if pending == nil || pending.Row == nil {
		return nil
	}
	// With no request session there is none to replace: registering the new one
	// alone would leave two live.
	request, bound := models.RequestAuthSessionFrom(ctx)
	if !bound || pending.Row.UserID != userID {
		return ErrAuthSessionUnattributed
	}
	if err := insertAuthSession(tx, *pending.Row); err != nil {
		return err
	}
	return tx.Model(&models.AuthSession{}).
		Where("sid_hash = ? AND user_id = ? AND revoked_at IS NULL", request.SIDHash, userID).
		Update("revoked_at", now.UTC()).Error
}

// RevokePriorAuthSession is the sign-in hygiene form of RevokeAuthSession: it
// ends the session a browser held before signing in again, and deliberately does
// not move the restore fence: a refusing fence volume must not be able to refuse
// a sign-in. A backup taken before the sign-in, restored with nothing that moves
// the fence since, is then not read as a restore, and the session it holds is
// accepted again until its token expires or its idle limit passes
// (docs/SECURITY_INVARIANTS.md, the declared exception for signing in again).
func (repo *UserRepository) RevokePriorAuthSession(ctx context.Context, userID uint, sidHash string, now time.Time) (bool, error) {
	if userID == 0 || strings.TrimSpace(sidHash) == "" {
		return false, ErrAuthSessionUnattributed
	}
	result := repo.database.WithContext(ctx).Model(&models.AuthSession{}).
		Where("sid_hash = ? AND user_id = ? AND revoked_at IS NULL", sidHash, userID).
		Update("revoked_at", now.UTC())
	return result.RowsAffected > 0, result.Error
}

// RevokeOtherAuthSessions ends every session of the owner by moving
// auth_session_version from expectedSessionVersion, and returns the version it
// left for the requesting device to be re-issued at. The version, not the
// registry, is what ends them: a cookie issued before the registry existed and
// not seen since has no row to tombstone, and would otherwise be registered as
// live on its next request.
func (repo *UserRepository) RevokeOtherAuthSessions(ctx context.Context, userID uint, expectedSessionVersion int) (int, error) {
	if userID == 0 {
		return 0, ErrAuthSessionUnattributed
	}
	var next int
	err := repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		var err error
		next, err = updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, nil)
		return err
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}
