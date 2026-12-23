package db

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// RegisterPickupTokenRepository persists and consumes the nonces that back the
// sealed `ovumcy_register_pickup` cookie. The contract is single-use: every
// successful Consume() invocation marks the row consumed in the same UPDATE,
// so a captured cookie cannot be replayed to mint a second auth session
// inside the 5-minute TTL.
type RegisterPickupTokenRepository struct {
	database *gorm.DB
}

func NewRegisterPickupTokenRepository(database *gorm.DB) *RegisterPickupTokenRepository {
	return &RegisterPickupTokenRepository{database: database}
}

// Issue inserts a fresh pickup token, first dropping rows that have already
// expired. Rows are only ever created here, so the purge-on-issue keeps the
// table bounded without a background job: consumed and expired rows survive
// at most until the next registration issues a token. The nonce must be
// unique; callers should source it from a 16-byte CSPRNG draw. ExpiresAt is
// treated as the hard cap for the matching cookie's TTL. A sign-up does not call
// it: its token is issued by issueRegisterPickupTokenTx beside the account.
func (repo *RegisterPickupTokenRepository) Issue(ctx context.Context, nonce string, userID uint, expiresAt time.Time) error {
	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return issueRegisterPickupTokenTx(tx, nonce, userID, expiresAt)
	})
}

// issueRegisterPickupTokenTx is Issue on the caller's transaction.
func issueRegisterPickupTokenTx(tx *gorm.DB, nonce string, userID uint, expiresAt time.Time) error {
	trimmed := strings.TrimSpace(nonce)
	if trimmed == "" {
		return errors.New("register_pickup_tokens: nonce is required")
	}
	if userID == 0 {
		return errors.New("register_pickup_tokens: user id is required")
	}
	if expiresAt.IsZero() {
		return errors.New("register_pickup_tokens: expires_at is required")
	}

	row := &models.RegisterPickupToken{
		Nonce:     trimmed,
		UserID:    userID,
		ExpiresAt: expiresAt.UTC(),
		CreatedAt: time.Now().UTC(),
	}
	if err := tx.Where("expires_at <= ?", row.CreatedAt).Delete(&models.RegisterPickupToken{}).Error; err != nil {
		return err
	}
	return tx.Create(row).Error
}

// Peek reports the user_id a live, unconsumed, unexpired token identified by
// nonce would resolve to, without spending it. A caller that must seal
// something fallible — a session, a one-time reveal — before the single-use
// grant is spent calls Peek first and Consume only once every seal has
// succeeded, so a sealing failure leaves the token exactly as redeemable as
// it was (WEB-64, the WEB-58 shape: seal before the spend). A missing,
// already-consumed, or expired row returns (0, false, nil), matching
// Consume's own indistinguishable-outcomes contract; callers MUST treat all
// three cases the same way for the same reason Consume's doc states.
func (repo *RegisterPickupTokenRepository) Peek(ctx context.Context, nonce string, now time.Time) (uint, bool, error) {
	trimmed := strings.TrimSpace(nonce)
	if trimmed == "" {
		return 0, false, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var row models.RegisterPickupToken
	err := repo.database.WithContext(ctx).
		Where("nonce = ? AND consumed_at IS NULL AND expires_at > ?", trimmed, now.UTC()).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if row.UserID == 0 {
		return 0, false, nil
	}
	return row.UserID, true, nil
}

// Consume atomically marks the row identified by nonce as consumed and
// returns the original user_id. A row that does not exist, has already been
// consumed, or has expired returns (0, false, nil) — callers MUST treat all
// three cases the same way to keep replay attempts indistinguishable from
// missing/expired cookies and decoys.
func (repo *RegisterPickupTokenRepository) Consume(ctx context.Context, nonce string, now time.Time) (uint, bool, error) {
	trimmed := strings.TrimSpace(nonce)
	if trimmed == "" {
		return 0, false, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var userID uint
	err := repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row models.RegisterPickupToken
		if err := tx.Where("nonce = ?", trimmed).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		result := tx.Model(&models.RegisterPickupToken{}).
			Where("nonce = ? AND consumed_at IS NULL AND expires_at > ?", trimmed, now.UTC()).
			Update("consumed_at", now.UTC())
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return nil
		}
		userID = row.UserID
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	if userID == 0 {
		return 0, false, nil
	}
	return userID, true, nil
}

// DeleteExpired drops rows whose expires_at is at or before cutoff. Issue
// already purges expired rows on every insert; this method remains for
// explicit cleanup with a caller-controlled cutoff.
func (repo *RegisterPickupTokenRepository) DeleteExpired(ctx context.Context, cutoff time.Time) error {
	if cutoff.IsZero() {
		cutoff = time.Now().UTC()
	}
	return repo.database.WithContext(ctx).Where("expires_at <= ?", cutoff.UTC()).Delete(&models.RegisterPickupToken{}).Error
}
