package db

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCycleDayReminderNotFound = models.ErrCycleDayReminderNotFound
	ErrCycleDayReminderLimit    = models.ErrCycleDayReminderLimit
)

// cycleDayReminderUniqueConstraint names the (user_id, cycle_day,
// remind_at_hour) index for UniqueConstraintError.
const cycleDayReminderUniqueConstraint = "cycle_day_reminders(user_id, cycle_day, remind_at_hour)"

// CycleDayReminderRepository persists the owner's cycle-day reminder rules
// (migration 046). Every query is scoped by user_id. A rule write does not
// advance users.webhook_config_version: that would void the period/ovulation
// claims of a pass running at the time. Instead ClaimSend pins the rule as the
// pass read it, so a pass that read a rule before it was edited or removed
// loses that rule's claim and nothing else.
type CycleDayReminderRepository struct {
	database *gorm.DB
	// ownerSession, when set (UnderOwnerSession), is checked inside Create's
	// and Update's own transaction before the write runs.
	ownerSession *ownerSessionBinding
}

func NewCycleDayReminderRepository(database *gorm.DB) *CycleDayReminderRepository {
	return &CycleDayReminderRepository{database: database}
}

// UnderOwnerSession is this repository with Create and Update refused with
// models.ErrAuthSessionVersionChanged unless userID's stored
// auth_session_version is still sessionVersion, checked under the owner-row
// lock in the write's own transaction. Clear-data erases the rules (a label
// may name a medication) and bumps the version in one transaction, so a rule
// a session revoked mid-request writes cannot outlive the wipe. Delete is not
// checked: after the wipe it only removes again.
func (repo *CycleDayReminderRepository) UnderOwnerSession(userID uint, sessionVersion int) *CycleDayReminderRepository {
	return &CycleDayReminderRepository{
		database:     repo.database,
		ownerSession: &ownerSessionBinding{userID: userID, sessionVersion: sessionVersion},
	}
}

// requireOwnerSession is the bound owner-session check on tx; unbound it
// passes.
func (repo *CycleDayReminderRepository) requireOwnerSession(ctx context.Context, tx *gorm.DB, userID uint) error {
	if repo.ownerSession == nil {
		return nil
	}
	return repo.ownerSession.require(ctx, tx, userID)
}

// ListByUser returns the owner's rules ordered by cycle day, then hour.
func (repo *CycleDayReminderRepository) ListByUser(ctx context.Context, userID uint) ([]models.CycleDayReminder, error) {
	if err := requireUserOwnerID(userID); err != nil {
		return nil, err
	}
	rules := make([]models.CycleDayReminder, 0)
	if err := repo.database.WithContext(ctx).
		Where("user_id = ?", userID).
		Order("cycle_day ASC, remind_at_hour ASC, id ASC").
		Find(&rules).Error; err != nil {
		return nil, err
	}
	return rules, nil
}

// Create inserts a rule for the owner, refusing past the per-owner cap.
func (repo *CycleDayReminderRepository) Create(ctx context.Context, userID uint, input models.CycleDayReminderInput, guards ...models.CycleDayReminderGuard) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repo.requireOwnerSession(ctx, tx, userID); err != nil {
			return err
		}
		if err := lockCycleDayReminderOwnerTx(tx, userID); err != nil {
			return err
		}
		if err := runCycleDayReminderGuardsTx(tx, userID, 0, guards); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&models.CycleDayReminder{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count >= models.CycleDayReminderMaxPerOwner {
			return ErrCycleDayReminderLimit
		}
		rule := models.CycleDayReminder{
			UserID:       userID,
			CycleDay:     input.CycleDay,
			RemindAtHour: input.RemindAtHour,
			Label:        input.Label,
			SendLabel:    input.SendLabel,
		}
		return classifyUniqueConstraintError(tx.Create(&rule).Error, cycleDayReminderUniqueConstraint)
	}, readCommitted)
}

// lockCycleDayReminderOwnerTx locks the owner row so two concurrent creates
// cannot both pass the per-owner count. PostgreSQL takes FOR UPDATE, and the
// count after it sees the rule the other create stored only in a readCommitted
// transaction; SQLite drops the clause and needs none (BEGIN IMMEDIATE
// serializes writers). An absent owner row is refused.
func lockCycleDayReminderOwnerTx(tx *gorm.DB, userID uint) error {
	owner, err := scopedUserUpdateTx(tx, userID)
	if err != nil { // codecov:ignore -- Create's requireUserOwnerID already refused the one id scopedUserUpdateTx rejects
		return err // codecov:ignore -- see above
	}
	var locked []models.User
	if err := owner.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Find(&locked).Error; err != nil {
		return err
	}
	if len(locked) == 0 {
		return ErrUserOwnerRequired
	}
	return nil
}

// runCycleDayReminderGuardsTx runs guards over the rows as tx holds them: the
// owner row, locked so no address save lands before the write that follows, and
// for ruleID other than zero the rule itself. Without guards it reads nothing.
func runCycleDayReminderGuardsTx(tx *gorm.DB, userID uint, ruleID uint, guards []models.CycleDayReminderGuard) error {
	if len(guards) == 0 {
		return nil
	}
	owner, err := scopedUserUpdateTx(tx, userID)
	if err != nil { // codecov:ignore -- every caller's requireUserOwnerID already refused the one id scopedUserUpdateTx rejects
		return err // codecov:ignore -- see above
	}
	var users []models.User
	if err := owner.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id", "webhook_url").Find(&users).Error; err != nil {
		return err
	}
	if len(users) == 0 {
		return ErrUserOwnerRequired
	}
	var stored models.CycleDayReminder
	if ruleID != 0 {
		var rules []models.CycleDayReminder
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Where("id = ? AND user_id = ?", ruleID, userID).Find(&rules).Error; err != nil {
			return err
		}
		if len(rules) == 0 {
			return ErrCycleDayReminderNotFound
		}
		stored = rules[0]
	}
	for _, guard := range guards {
		if err := guard(stored, users[0].WebhookURL); err != nil {
			return err
		}
	}
	return nil
}

// Update rewrites a rule's editable fields in place. last_sent_on is kept when
// the cycle day is unchanged, so an edit made after today's send does not
// re-arm the rule within the same cycle; a rule moved to another day is reset,
// or the send on its old day would silence it for the rest of the cycle, and
// takes a new created_at, by which ClaimSend and ReleaseSend tell it from the
// rule it was.
func (repo *CycleDayReminderRepository) Update(ctx context.Context, userID uint, ruleID uint, input models.CycleDayReminderInput) error {
	_, err := repo.UpdateReportingLabelCleared(ctx, userID, ruleID, input)
	return err
}

// UpdateReportingLabelCleared is Update that also reports whether the write
// replaced a stored label with a blank one. The stored label is read inside the
// update's own transaction, so a concurrent edit of the same rule cannot slip
// between the read and the write and hide the erasure from the caller, which
// owes the WAL cut after it.
func (repo *CycleDayReminderRepository) UpdateReportingLabelCleared(ctx context.Context, userID uint, ruleID uint, input models.CycleDayReminderInput, guards ...models.CycleDayReminderGuard) (bool, error) {
	if err := requireUserOwnerID(userID); err != nil {
		return false, err
	}
	if ruleID == 0 {
		return false, ErrCycleDayReminderNotFound
	}
	labelCleared := false
	err := repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		labelCleared = false
		if err := repo.requireOwnerSession(ctx, tx, userID); err != nil {
			return err
		}
		if err := runCycleDayReminderGuardsTx(tx, userID, ruleID, guards); err != nil {
			return err
		}
		if input.Label == "" {
			// FOR UPDATE on PostgreSQL holds the row until the write below; SQLite
			// drops the clause, and its single writer needs none.
			var stored []models.CycleDayReminder
			if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("label").Where("id = ? AND user_id = ?", ruleID, userID).Find(&stored).Error; err != nil {
				return err
			}
			labelCleared = len(stored) == 1 && stored[0].Label != ""
		}
		// Each CASE reads the stored cycle_day: SET expressions see the row as it
		// was before the update.
		result := tx.Model(&models.CycleDayReminder{}).
			Where("id = ? AND user_id = ?", ruleID, userID).
			Updates(map[string]any{
				"cycle_day":      input.CycleDay,
				"remind_at_hour": input.RemindAtHour,
				"label":          input.Label,
				"send_label":     input.SendLabel,
				"last_sent_on":   gorm.Expr("CASE WHEN cycle_day = ? THEN last_sent_on ELSE NULL END", input.CycleDay),
				"created_at":     gorm.Expr("CASE WHEN cycle_day = ? THEN created_at ELSE ? END", input.CycleDay, tx.NowFunc().UTC()),
			})
		if err := classifyUniqueConstraintError(result.Error, cycleDayReminderUniqueConstraint); err != nil {
			return err
		}
		if result.RowsAffected == 0 {
			return ErrCycleDayReminderNotFound
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return labelCleared, nil
}

// Delete removes one of the owner's rules.
func (repo *CycleDayReminderRepository) Delete(ctx context.Context, userID uint, ruleID uint, guards ...models.CycleDayReminderGuard) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	if ruleID == 0 {
		return ErrCycleDayReminderNotFound
	}
	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := runCycleDayReminderGuardsTx(tx, userID, ruleID, guards); err != nil {
			return err
		}
		result := tx.Where("id = ? AND user_id = ?", ruleID, userID).Delete(&models.CycleDayReminder{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrCycleDayReminderNotFound
		}
		return nil
	})
}

// ClaimSend takes an exclusive claim on one rule's send for day (the owner-local
// calendar day), by compare-and-set on last_sent_on against previous — the value
// the caller's snapshot carried. rule is that snapshot: the claim is lost when
// the rule was edited (cycle day, hour, label or its opt-in), moved to another
// day and back, or removed since, when last_sent_on moved, when the owner's delivery configuration epoch is no
// longer configVersion (an endpoint change, disabling delivery, clear-data), or
// when delivery is disabled. A zero-row outcome is returned as false.
func (repo *CycleDayReminderRepository) ClaimSend(ctx context.Context, userID uint, rule models.CycleDayReminder, day time.Time, previous *time.Time, configVersion int) (bool, error) {
	if err := requireUserOwnerID(userID); err != nil {
		return false, err
	}
	if rule.ID == 0 {
		return false, ErrCycleDayReminderNotFound
	}
	won := false
	err := repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		unmoved, err := cycleDayRuleUnmovedTx(tx, userID, rule)
		if err != nil || !unmoved {
			return err
		}
		claim := tx.Model(&models.CycleDayReminder{}).
			Where("id = ? AND user_id = ?", rule.ID, userID).
			Where("cycle_day = ? AND remind_at_hour = ? AND label = ? AND send_label = ?", rule.CycleDay, rule.RemindAtHour, rule.Label, rule.SendLabel).
			Where("EXISTS (SELECT 1 FROM users WHERE users.id = cycle_day_reminders.user_id AND users.webhook_config_version = ? AND users.webhook_enabled = ?)", configVersion, true)
		if previous == nil || previous.IsZero() {
			claim = claim.Where("last_sent_on IS NULL")
		} else {
			claim = claim.Where("last_sent_on = ?", canonicalWatermarkAnchor(*previous))
		}
		result := claim.Update("last_sent_on", canonicalWatermarkAnchor(day))
		won = result.RowsAffected > 0
		return result.Error
	})
	if err != nil {
		return false, err
	}
	return won, nil
}

// cycleDayRuleUnmovedTx locks the rule's row and reports whether it still holds
// the cycle day it had when the caller read it. A day moved away and back reads
// the same in every other column. created_at is compared here and not in SQL:
// SQLite would compare the stored text, which need not be the same for one
// instant.
func cycleDayRuleUnmovedTx(tx *gorm.DB, userID uint, rule models.CycleDayReminder) (bool, error) {
	var stored []models.CycleDayReminder
	err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("created_at").
		Where("id = ? AND user_id = ?", rule.ID, userID).Find(&stored).Error
	return err == nil && len(stored) == 1 && stored[0].CreatedAt.Equal(rule.CreatedAt), err
}

// ReleaseSend restores last_sent_on to previous after the delivery a claim
// covered failed, conditional on the column still holding day and on the rule not
// having been moved to another cycle day since the caller read it: a rule moved
// away and back holds no claim, or one that a later pass took. Like
// ReleaseWebhookWatermark it runs under a cancelled ctx too, for ClaimReleaseBudget at most.
func (repo *CycleDayReminderRepository) ReleaseSend(ctx context.Context, userID uint, rule models.CycleDayReminder, day time.Time, previous *time.Time) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	var restored any
	if previous != nil && !previous.IsZero() {
		restored = canonicalWatermarkAnchor(*previous)
	}
	releaseCtx, cancel := claimReleaseContext(ctx)
	defer cancel()
	return repo.database.WithContext(releaseCtx).Transaction(func(tx *gorm.DB) error {
		unmoved, err := cycleDayRuleUnmovedTx(tx, userID, rule)
		if err != nil || !unmoved {
			return err
		}
		return tx.Model(&models.CycleDayReminder{}).
			Where("id = ? AND user_id = ? AND last_sent_on = ?", rule.ID, userID, canonicalWatermarkAnchor(day)).
			Updates(map[string]any{"last_sent_on": restored}).Error
	})
}
