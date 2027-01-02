package db

import (
	"context"
	"errors"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// UpdateCycleSettingsMovingPeriodStart writes the cycle-settings columns and
// carries out move in the same transaction, so a moved start never lands
// without the day logs that follow it, nor the reverse. Every day-log read and
// write is scoped to userID. ClearRows is evaluated on the rows read inside the
// transaction, so a day edited after the service planned the move is judged as
// it now stands. The fill rows share one creation stamp, the cohort a later
// move recognises them by. The caller must already hold the lock on userID's
// row, in the transaction this one nests in: nothing here locks it before the
// day logs are read.
func (repo *UserRepository) UpdateCycleSettingsMovingPeriodStart(ctx context.Context, userID uint, updates map[string]any, move models.PeriodStartMove) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if move.ClearRows != nil && !move.ClearFrom.IsZero() {
			var entries []models.DailyLog
			if err := tx.Where("user_id = ? AND date >= ? AND date < ?", userID, move.ClearFrom, move.ClearTo).
				Order("date ASC, id ASC").Find(&entries).Error; err != nil {
				return err
			}
			for _, entry := range move.ClearRows(entries) {
				if err := tx.Where("id = ? AND user_id = ?", entry.ID, userID).Delete(&models.DailyLog{}).Error; err != nil {
					return err
				}
			}
		}
		stamp := time.Now().UTC()
		for _, day := range move.FillDays {
			var count int64
			if err := tx.Model(&models.DailyLog{}).Where("user_id = ? AND date >= ? AND date < ?", userID, day, day.AddDate(0, 0, 1)).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				continue
			}
			entry := bareOnboardingPeriodDay(userID, day, stamp)
			if err := createPeriodDayIfRoom(tx, &entry); err != nil {
				return err
			}
		}
		if !move.ReleaseStart.IsZero() {
			if err := releaseOldPeriodStart(tx, userID, move); err != nil {
				return err
			}
		}
		if !move.MarkDay.IsZero() {
			if err := markNewPeriodStart(tx, userID, move.MarkDay); err != nil {
				return err
			}
		}

		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil {
			return err // codecov:ignore -- unreachable: requireUserOwnerID above already refused a zero userID before this transaction started
		}
		return query.Updates(updates).Error
	})
}

// releaseOldPeriodStart takes the cycle-start mark off the old start's rows. A
// row the move's predicate calls bare once the mark is off is deleted; one that
// carries other data keeps it. Every read and write is scoped to userID.
func releaseOldPeriodStart(tx *gorm.DB, userID uint, move models.PeriodStartMove) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	var rows []models.DailyLog
	if err := tx.Where("user_id = ? AND date >= ? AND date < ?", userID, move.ReleaseStart, move.ReleaseStart.AddDate(0, 0, 1)).
		Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if !row.CycleStart && !row.IsUncertain {
			continue
		}
		row.CycleStart = false
		row.IsUncertain = false
		if move.ReleaseIsBare != nil && move.ReleaseIsBare(row) {
			if err := tx.Where("id = ? AND user_id = ?", row.ID, userID).Delete(&models.DailyLog{}).Error; err != nil {
				return err
			}
			continue
		}
		if err := tx.Model(&models.DailyLog{}).Where("id = ? AND user_id = ?", row.ID, userID).
			Updates(map[string]any{"cycle_start": false, "is_uncertain": false}).Error; err != nil {
			return err
		}
	}
	return nil
}

// markNewPeriodStart makes day a logged cycle start, as onboarding does: a
// non-period row becomes a period day, a missing row is created as the
// owner's own bare period day, and the cycle-start mark is set.
func markNewPeriodStart(tx *gorm.DB, userID uint, day time.Time) error {
	dayEnd := day.AddDate(0, 0, 1)
	var count int64
	if err := tx.Model(&models.DailyLog{}).Where("user_id = ? AND date >= ? AND date < ?", userID, day, dayEnd).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		entry := bareOnboardingPeriodDay(userID, day, time.Now().UTC())
		entry.CycleStart = true
		manual := false
		entry.AutoFilled = &manual
		return createPeriodDayIfRoom(tx, &entry)
	}
	if err := tx.Model(&models.DailyLog{}).
		Where("user_id = ? AND date >= ? AND date < ? AND is_period = ?", userID, day, dayEnd, false).
		Updates(map[string]any{"is_period": true, "auto_filled": false}).Error; err != nil {
		return err
	}
	return tx.Model(&models.DailyLog{}).
		Where("user_id = ? AND date >= ? AND date < ?", userID, day, dayEnd).
		Update("cycle_start", true).Error
}

// bareOnboardingPeriodDay is the row onboarding's auto-fill writes for a day
// that has none: a period day carrying no other signal. Every row of one fill
// carries the same createdAt, so the rows that write produced stay one
// recognisable cohort — a day the owner ticked by hand later has its own.
func bareOnboardingPeriodDay(userID uint, day time.Time, createdAt time.Time) models.DailyLog {
	autoFilled := true
	return models.DailyLog{
		UserID:        userID,
		Date:          day,
		CreatedAt:     createdAt,
		UpdatedAt:     createdAt,
		IsPeriod:      true,
		Flow:          models.FlowNone,
		SexActivity:   models.SexActivityNone,
		CervicalMucus: models.CervicalMucusNone,
		PregnancyTest: models.PregnancyTestNone,
		LHTest:        models.LHTestNone,
		SymptomIDs:    []uint{},
		AutoFilled:    &autoFilled,
	}
}

// recordOnboardingCycleStart makes the start date the owner entered a logged
// cycle start: a period day carrying the cycle-start mark, so the calendar,
// the export and the observed-cycle count agree on it. The day is the row the
// fill already wrote when auto-fill is on (marked, never duplicated), or a
// single new row when it is off. With auto-fill off the row is the owner's
// own entry, not an auto-fill row, so it carries the manual provenance mark.
func recordOnboardingCycleStart(tx *gorm.DB, userID uint, startDay time.Time, autoPeriodFill bool) error {
	dayEnd := startDay.AddDate(0, 0, 1)
	var entry models.DailyLog
	result := tx.
		Where("user_id = ? AND date >= ? AND date < ?", userID, startDay, dayEnd).
		Order("date DESC, id DESC").
		First(&entry)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		entry = bareOnboardingPeriodDay(userID, startDay, time.Now().UTC())
		entry.CycleStart = true
		if !autoPeriodFill {
			manual := false
			entry.AutoFilled = &manual
		}
		return createPeriodDayIfRoom(tx, &entry)
	}
	if result.Error != nil {
		return result.Error
	}
	return tx.Model(&entry).Where("user_id = ?", userID).Updates(map[string]any{
		"is_period":   true,
		"cycle_start": true,
	}).Error
}

func (repo *UserRepository) SaveOnboardingStep1(ctx context.Context, userID uint, start time.Time) error {
	return repo.updateOnboardingOwner(ctx, userID, map[string]any{
		"last_period_start": start,
	})
}

// ClearOnboardingStart answers step 1 with "later": last_period_start returns
// to NULL, which also withdraws a date an earlier step-1 submit of the same
// onboarding stored, so a skip never leaves a start the owner no longer stands
// behind.
func (repo *UserRepository) ClearOnboardingStart(ctx context.Context, userID uint) error {
	return repo.updateOnboardingOwner(ctx, userID, map[string]any{
		"last_period_start": nil,
	})
}

// SaveOnboardingStep2 writes the columns the second onboarding step owns.
// age_group is not among them — onboarding no longer collects it, and the
// column is written by the settings cycle form only.
func (repo *UserRepository) SaveOnboardingStep2(ctx context.Context, userID uint, cycleLength int, periodLength int, autoPeriodFill bool, irregularCycle bool, usageGoal string) error {
	return repo.updateOnboardingOwner(ctx, userID, map[string]any{
		"cycle_length":     cycleLength,
		"period_length":    periodLength,
		"luteal_phase":     models.DefaultLutealPhaseDays,
		"auto_period_fill": autoPeriodFill,
		"irregular_cycle":  irregularCycle,
		"usage_goal":       usageGoal,
	})
}

// CompleteOnboarding records the onboarding baseline and, when autoPeriodFill
// is on, marks startDay through fillEndDay (both inclusive, UTC-midnight
// calendar days) as period days. Whatever the fill setting, startDay itself is
// written as one logged cycle-start period day (never twice) unless it lies
// past fillEndDay. The caller decides fillEndDay — the period's
// last day or the owner's local today, whichever comes first — so the bound by
// today is not computed here; an end before startDay writes no day at all.
//
// A nil startDay is an owner who skipped the last-period date: no day is
// written, last_period_start is left as it is (NULL after the skip) and only
// the completion flag and the locale-bound preferences are settled. It is a
// pointer so that "no start" cannot be spelled as a zero time, which would
// walk the fill from year 1.
//
// A non-empty weekStart replaces users.week_starts_on; a non-empty language is
// stored in users.interface_language only while that column is still empty, so
// a language the owner already chose is never overwritten.
func (repo *UserRepository) CompleteOnboarding(ctx context.Context, userID uint, start *time.Time, fillEndDay time.Time, autoPeriodFill bool, language string, weekStart string) error {
	// Checked up front, before any DailyLog write runs inside the
	// transaction below: letting a zero id reach those writes first would
	// create owner-less daily-log rows before the users UPDATE ever refused
	// them.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}

	hasStart := start != nil
	var startDay time.Time
	if hasStart {
		startDay = *start
	}

	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if hasStart && autoPeriodFill {
			stamp := time.Now().UTC()
			for cursor := startDay; !cursor.After(fillEndDay); cursor = cursor.AddDate(0, 0, 1) {
				dayStart := cursor
				dayEnd := dayStart.AddDate(0, 0, 1)

				var entry models.DailyLog
				result := tx.
					Where("user_id = ? AND date >= ? AND date < ?", userID, dayStart, dayEnd).
					Order("date DESC, id DESC").
					First(&entry)
				if errors.Is(result.Error, gorm.ErrRecordNotFound) {
					entry = bareOnboardingPeriodDay(userID, dayStart, stamp)
					if err := createPeriodDayIfRoom(tx, &entry); err != nil {
						return err
					}
					continue
				}
				if result.Error != nil {
					return result.Error
				}

				if err := tx.Model(&entry).Where("user_id = ?", userID).Updates(map[string]any{
					"is_period":   true,
					"flow":        models.FlowNone,
					"auto_filled": true,
				}).Error; err != nil {
					return err
				}
			}
		}

		// A start the owner's today has not reached yet (fillEndDay is bounded
		// by today) is stored as the baseline only: no logged day is written
		// ahead of the day the owner has reached.
		if hasStart && !fillEndDay.Before(startDay) {
			if err := recordOnboardingCycleStart(tx, userID, startDay, autoPeriodFill); err != nil {
				return err
			}
		}

		if language != "" {
			languageQuery, err := scopedUserUpdateTx(tx, userID)
			if err != nil {
				return err // codecov:ignore -- unreachable: requireUserOwnerID above already refused a zero userID before this transaction started, and userID does not change inside it
			}
			if err := languageQuery.Where("interface_language = ?", "").Update("interface_language", language).Error; err != nil {
				return err
			}
		}

		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil {
			return err // codecov:ignore -- unreachable: requireUserOwnerID above already refused a zero userID before this transaction started, and userID does not change inside it
		}
		updates := map[string]any{
			"onboarding_completed": true,
		}
		if hasStart {
			updates["last_period_start"] = startDay
		}
		if weekStart != "" {
			updates["week_starts_on"] = weekStart
		}
		// A completed owner matches no row, so the refusal also rolls back the
		// day fill above: a second completion never seeds the period again.
		return requireOnboardingOwnerRow(query.Where("role = ? AND onboarding_completed = ?", models.RoleOwner, false).Updates(updates))
	})
}

// requireOnboardingOwnerRow refuses an onboarding write that matched no
// owner's row, so the role check does not rest on the handler alone; inside
// CompleteOnboarding's transaction the refusal also rolls back its day writes.
func requireOnboardingOwnerRow(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrUserOwnerRequired
	}
	return nil
}

// updateOnboardingOwner writes one onboarding step's columns on userID's row
// while it is an owner's still in onboarding (requireOnboardingOwnerRow): a
// late or second-tab step never rewrites a completed account's settings.
func (repo *UserRepository) updateOnboardingOwner(ctx context.Context, userID uint, updates map[string]any) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	return requireOnboardingOwnerRow(query.Where("role = ? AND onboarding_completed = ?", models.RoleOwner, false).Updates(updates))
}
