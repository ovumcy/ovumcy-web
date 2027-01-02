package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OperatorActionRetention is how long a journal row is kept. Rows older than
// this are deleted at server start.
const OperatorActionRetention = 400 * 24 * time.Hour

// OperatorActionRepository persists the operator journal (migration 054). It
// holds process bookkeeping about the command line, never per-owner health data,
// so its operations are unscoped by user_id.
type OperatorActionRepository struct {
	database *gorm.DB
}

func NewOperatorActionRepository(database *gorm.DB) *OperatorActionRepository {
	return &OperatorActionRepository{database: database}
}

// Record appends one row. The caller supplies only the closed vocabulary the
// model documents: the repository stamps nothing and trims nothing, so what is
// stored is exactly what the command named.
func (repo *OperatorActionRepository) Record(ctx context.Context, action models.OperatorAction) error {
	_, err := repo.Open(ctx, action)
	return err
}

// RecordUnlessErased is Record for a command that has finished: a target whose
// account is gone by now is stored as none. The account is read under a share
// lock in the transaction that writes the row. An erasure locks the account
// before it clears the journal, so it either finds the row and clears it, or
// commits first and leaves no account to name; both transactions are
// readCommitted, without which the one that waited would not see the other. On
// SQLite write transactions open with BEGIN IMMEDIATE and run wholly before or
// after the erasure.
func (repo *OperatorActionRepository) RecordUnlessErased(ctx context.Context, action models.OperatorAction) error {
	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if action.TargetUserID != nil {
			account, err := scopedUserUpdateTx(tx, *action.TargetUserID)
			if err != nil {
				return err
			}
			var accounts []uint
			if err := account.Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).Pluck("id", &accounts).Error; err != nil {
				return fmt.Errorf("check the account the row names: %w", err)
			}
			if len(accounts) == 0 {
				action.TargetUserID = nil
			}
		}
		return NewOperatorActionRepository(tx).Record(ctx, action)
	}, readCommitted)
}

// Open is Record for a row Settle will finish: it returns the row's id.
func (repo *OperatorActionRepository) Open(ctx context.Context, action models.OperatorAction) (uint, error) {
	if action.Command == "" {
		return 0, errors.New("operator action command is required")
	}
	action.ID = 0
	action.ReportedAt = nil
	action.OccurredAt = action.OccurredAt.UTC()
	err := repo.database.WithContext(ctx).Create(&action).Error
	return action.ID, err
}

// Settle gives the row Open wrote its final outcome and time. It clears
// reported_at, so a row a server start printed while the command still ran is
// printed again with the result.
func (repo *OperatorActionRepository) Settle(ctx context.Context, id uint, outcome string, occurredAt time.Time) error {
	result := repo.database.WithContext(ctx).Model(&models.OperatorAction{}).Where("id = ?", id).
		Updates(map[string]any{"outcome": outcome, "occurred_at": occurredAt.UTC(), "reported_at": nil})
	if result.Error == nil && result.RowsAffected == 0 {
		return errors.New("operator action row is gone")
	}
	return result.Error
}

// ListUnreported returns the rows no server start has printed yet, up to and
// including throughID, oldest first and capped at limit, together with how many
// such rows there are in all.
func (repo *OperatorActionRepository) ListUnreported(ctx context.Context, throughID uint, limit int) ([]models.OperatorAction, int64, error) {
	query := repo.database.WithContext(ctx).Model(&models.OperatorAction{}).Where("reported_at IS NULL AND id <= ?", throughID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []models.OperatorAction
	if err := query.Order("occurred_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err // codecov:ignore -- reachable only when the table disappears between the count just above and this read
	}
	return rows, total, nil
}

// MarkReported stamps exactly the rows named by ids, so a row the start did not
// print (past its line cap, or recorded after the list was read) stays
// unreported for the next start.
func (repo *OperatorActionRepository) MarkReported(ctx context.Context, ids []uint, reportedAt time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	return repo.database.WithContext(ctx).Model(&models.OperatorAction{}).
		Where("reported_at IS NULL AND id IN ?", ids).
		Update("reported_at", reportedAt.UTC()).Error
}

// MaxUnreportedID is the highest id among the unreported rows, or zero.
func (repo *OperatorActionRepository) MaxUnreportedID(ctx context.Context) (uint, error) {
	var maxID *uint
	err := repo.database.WithContext(ctx).Model(&models.OperatorAction{}).
		Where("reported_at IS NULL").Select("MAX(id)").Scan(&maxID).Error
	if err != nil || maxID == nil {
		return 0, err
	}
	return *maxID, nil
}

// PurgeOlderThan deletes rows that occurred before cutoff and reports how many.
func (repo *OperatorActionRepository) PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	result := repo.database.WithContext(ctx).Where("occurred_at < ?", cutoff.UTC()).Delete(&models.OperatorAction{})
	return result.RowsAffected, result.Error
}
