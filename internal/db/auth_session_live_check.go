package db

import (
	"context"
	"errors"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// requireLiveRequestSessionTx refuses with models.ErrAuthSessionVersionChanged
// when the session ctx was authenticated with (models.WithRequestAuthSession) is
// no longer live. It runs inside the write's transaction, after that
// transaction locked the owner row, which RevokeAuthSession locks too: a device
// ended before the write is seen here, and one ended after it waits. A context
// no session authenticated has nothing to check; a bound session that names
// another owner, no hash, or no registry row is a refusal.
func requireLiveRequestSessionTx(ctx context.Context, tx *gorm.DB, userID uint) error {
	sessionUserID, sidHash, bound := models.RequestAuthSessionFrom(ctx)
	if !bound {
		return nil
	}
	if userID == 0 || sessionUserID != userID || strings.TrimSpace(sidHash) == "" {
		return models.ErrAuthSessionVersionChanged
	}
	var row models.AuthSession
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("sid_hash = ? AND user_id = ?", sidHash, userID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.ErrAuthSessionVersionChanged
	}
	if err != nil {
		return err
	}
	if row.RevokedAt != nil {
		return models.ErrAuthSessionVersionChanged
	}
	return nil
}
