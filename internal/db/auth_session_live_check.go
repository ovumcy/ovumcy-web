package db

import (
	"context"
	"errors"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// requireLiveRequestSessionTx refuses with models.ErrAuthSessionVersionChanged
// when the session ctx was authenticated with (models.WithRequestAuthSession) is
// no longer live. It runs inside the write's transaction, after that
// transaction locked the owner row, which RevokeAuthSession locks too: a device
// ended before the write is seen here, and one ended after it waits. The read
// takes no lock of its own: the owner row is what orders the two, and a locked
// registry row would make the same device's other requests wait out this
// transaction to move last_seen_at. A context no session authenticated has
// nothing to check; a bound session that names another owner, no hash, or no
// registry row is a refusal.
func requireLiveRequestSessionTx(ctx context.Context, tx *gorm.DB, userID uint) error {
	session, bound := models.RequestAuthSessionFrom(ctx)
	if !bound {
		return nil
	}
	if userID == 0 || session.UserID != userID || strings.TrimSpace(session.SIDHash) == "" {
		return models.ErrAuthSessionVersionChanged
	}
	var row models.AuthSession
	err := tx.WithContext(ctx).
		Where("sid_hash = ? AND user_id = ?", session.SIDHash, userID).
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
