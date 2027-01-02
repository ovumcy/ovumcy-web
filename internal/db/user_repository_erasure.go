package db

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ClearAllDataAndResetSettings erases the owner's logs and custom symptoms and
// resets every preference, in one transaction that also revokes every session.
// The revocation is a compare-and-set of auth_session_version from
// expectedSessionVersion, the version the caller verified its re-auth factor
// against (updateFromAuthSessionVersionTx): if another write revoked the
// account's sessions in between, the whole wipe rolls back with
// models.ErrAuthSessionVersionChanged; on success the stored version is exactly
// expectedSessionVersion+1.
//
// On PostgreSQL the transaction locks the owner row FOR UPDATE first, and the
// deletes run last. A day or symptom insert takes FOR KEY SHARE on that row
// through its foreign key, which the UPDATE's own NO KEY UPDATE lock does not
// conflict with: with the deletes first, a row inserted by a transaction still
// open when they ran committed after them and outlived the wipe. FOR UPDATE
// waits for such a transaction and holds off the next one until the wipe
// commits, so the deletes see every row written before it. SQLite drops the
// clause and needs none (BEGIN IMMEDIATE serializes writers).
func (repo *UserRepository) ClearAllDataAndResetSettings(ctx context.Context, userID uint, expectedSessionVersion int) error {
	// The zero-id refusal precedes the advance: a wipe of no owner removes no
	// feed, and a fence advanced for it records a removal that never happened.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// The wipe takes the owner's feed with it: see advanceCalendarFeedFenceBestEffort.
	err := repo.advanceCalendarFeedFenceBestEffort(ctx, userID, func(tx *gorm.DB) error {
		owner, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		var locked []models.User
		if err := owner.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Find(&locked).Error; err != nil {
			return err
		}
		_, err = updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"cycle_length":  models.DefaultCycleLength,
			"period_length": models.DefaultPeriodLength,
			"luteal_phase":  models.DefaultLutealPhaseDays,
			// auto_period_fill resets to models.DefaultAutoPeriodFill (off), not
			// to the value the account carried. Auto-fill MANUFACTURES period
			// days the owner never logged, so leaving it armed would answer an
			// erasure gesture by restarting the generator that produced part of
			// what was just erased — containment has to survive the transition,
			// and the wiped account is a fresh account for this setting.
			"auto_period_fill":                models.DefaultAutoPeriodFill,
			"irregular_cycle":                 false,
			"track_bbt":                       false,
			"temperature_unit":                "c",
			"track_cervical_mucus":            false,
			"track_lh_test":                   false,
			"track_bbt_details":               false,
			"hide_sex_chip":                   false,
			"hide_cycle_factors":              false,
			"hide_notes_field":                false,
			"show_historical_phases":          false,
			"week_starts_on":                  models.DefaultWeekStart,
			"shown_period_tip":                false,
			"shown_dashboard_tour_tip":        false,
			"shown_sex_settings_tip":          false,
			"shown_cervical_mucus_tip":        false,
			"age_group":                       models.AgeGroupUnknown,
			"usage_goal":                      models.UsageGoalHealth,
			"unpredictable_cycle":             false,
			"long_period_warning_cycle_start": nil,
			"last_period_start":               nil,
			// users.timezone is the owner's last observed IANA zone, written from
			// the request (api.UpdateTimezone) and read by the request-free
			// reminder pass. It is a coarse location signal inferred from the
			// owner's browser, so a clear-data wipe must not leave it standing
			// when every other preference resets. Empty string is the value a
			// fresh account carries: migration 026 adds the column with no
			// DEFAULT and models.User.Timezone is a plain string with no gorm
			// default, so the zero value is what both the schema and a new row
			// agree on. The next request re-detects the zone and persists it
			// again, so the reset costs nothing but the stale value.
			"timezone": "",
			// users.interface_language is deliberately ABSENT from this map. It
			// is not health data and not a location signal: it is the language
			// the owner reads the interface in, and resetting it would answer a
			// "wipe my records" gesture by switching the UI back to English
			// mid-session. It survives the wipe exactly as email, password hash
			// and display name do; account deletion removes the row anyway.
			// Regression: TestClearAllDataPreservesInterfaceLanguage.
			//
			// Webhook notification settings (issue #124) are owner data: a
			// clear-data wipe disarms delivery, clears the encrypted endpoint,
			// resets the shared lead window to its default, and clears the
			// per-kind watermarks so no stale reminder fires against the freshly
			// emptied account. The per-kind opt-ins return to their column
			// defaults (both true) to match a fresh account.
			//
			// webhook_config_version is the one webhook column that ADVANCES
			// instead of resetting, and it has to: NULLing the watermarks is
			// precisely what re-opens the claim predicate's first-ever-send
			// branch, so a notify pass that snapshotted this owner before the
			// wipe would find its claim satisfied again and POST to the endpoint
			// this statement just erased. Advancing the epoch in the same
			// UPDATE is what makes the erasure hold against a pass already in
			// flight; resetting it to zero would hand that snapshot its own
			// value back and reopen the window from the other side. Regression:
			// TestClaimWebhookWatermarkIsLostAfterClearData,
			// TestClearAllDataAdvancesTheWebhookRevocationEpoch.
			"webhook_enabled":                         false,
			"webhook_url":                             "",
			"webhook_notify_period":                   true,
			"webhook_notify_ovulation":                true,
			"webhook_period_last_sent_cycle_start":    nil,
			"webhook_ovulation_last_sent_cycle_start": nil,
			"webhook_cycle_day_hold_sent_start":       nil,
			// The delivery mark (migration 039) goes with them, and
			// unconditionally: this statement erases the endpoint, so a mark
			// saying a delivery there was accepted would outlive the only thing
			// that gave it meaning. Unlike the reveal marks below, NULL here is
			// not an armed state — it is "no delivery recorded", which is exactly
			// true of an account whose endpoint this write just cleared.
			"webhook_last_delivered_at":   nil,
			"webhook_last_failed_at":      nil,
			"webhook_last_failure_reason": nil,
			"reminder_lead_days":          models.DefaultReminderLeadDays,
			"webhook_config_version":      gorm.Expr("webhook_config_version + 1"),
			// Calendar (.ics) feed token: a clear-data wipe revokes the feed by
			// NULLing all three columns (selector plus both verifier columns —
			// the MAC arrived with migration 032, after this comment was
			// written), so any previously-issued feed URL 404s against
			// the freshly emptied account (its selector no longer resolves). This
			// is the data-reset arm of the approved force-rotate-on-recovery rule;
			// the password-reset / operator-reset / recovery-regen force-rotate
			// hooks are a later slice.
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
			// The two shown-once reveal marks (migration 036) are deliberately
			// ABSENT from this map. They are not preferences and hold no health
			// data — each records that a secret was already displayed — and NULL
			// is the ARMED value, so resetting them here would answer a wipe by
			// re-arming a reveal for a sealed cookie the client may still hold.
			// Only a mint clears a mark, and the mints this wipe leaves possible
			// (generate a feed, regenerate the code) each clear their own in the
			// same write. Account deletion removes the row and the marks with it.
			//
			// auth_session_version is bumped by the helper, inside the same
			// transaction, so a successful clear-data wipe also revokes every
			// auth cookie that existed before the wipe. Without this bump a
			// stolen session that was used to trigger the wipe would retain
			// authenticated access to the freshly-empty account, and a
			// legitimate "panic clear" gesture would not actually sign other
			// devices out.
		})
		if err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Delete(&models.DailyLog{}).Error; err != nil {
			return err
		}
		// A rule's label may name a medication: the wipe takes the rules too.
		if err := tx.Where("user_id = ?", userID).Delete(&models.CycleDayReminder{}).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ? AND is_builtin = ?", userID, false).Delete(&models.SymptomType{}).Error
	})
	if err != nil {
		return err
	}
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// DeleteAccountAndRelatedData is the operator's erasure (the CLI
// `ovumcy users delete` path): no session stands behind it, so it erases whatever
// session version the row holds. What binds it instead is shown, the account the
// command looked up and put before the operator: a row that is no longer that
// account (OperatorUserSummary.SameAccount), or is gone, is left alone and the
// result is models.ErrShownAccountChanged. The owner's own erasure goes through
// DeleteAccountFromAuthSessionVersion.
func (repo *UserRepository) DeleteAccountAndRelatedData(ctx context.Context, shown models.OperatorUserSummary) error {
	userID := shown.ID
	// A zero id erases nothing, and the fence advance below would then record
	// a removal no owner caused.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// The erased account's feed leaves with its row, which is a removal like any
	// other: a restore that brings the account back brings its subscribe URL
	// back with it. See advanceCalendarFeedFenceBestEffort.
	err := repo.advanceCalendarFeedFenceBestEffort(ctx, userID, func(tx *gorm.DB) error {
		// The owner row is locked before any child row goes, as the owner's
		// erasure does through its claim: a logout-state save waits on it and
		// then finds no owner, instead of landing after the child delete.
		// The id was validated at the top of this function, so the helper's
		// refusal cannot fire here; it stays the way the owner scope is built.
		owner, _ := scopedUserUpdateTx(tx, userID)
		var locked []models.User
		if err := owner.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id", "email", "role", "created_at").Find(&locked).Error; err != nil {
			return err
		}
		// Judged under that lock, so no change fits between this and the delete.
		if len(locked) != 1 || !shown.SameAccount(locked[0]) {
			return models.ErrShownAccountChanged
		}
		if err := deleteAccountChildRowsTx(tx, userID); err != nil {
			return err
		}
		return tx.Delete(&models.User{}, userID).Error
	})
	if err != nil {
		return err
	}
	repo.purgeExpiredOIDCLogoutStatesBestEffort(ctx)
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// DeleteAccountFromAuthSessionVersion is the owner's erasure: it runs only
// while the account is still at expectedSessionVersion, the version the
// session that passed the erasure re-auth carries — the same compare-and-set
// ClearAllDataAndResetSettings applies. A revocation that committed after the
// re-auth (a password change, a sign-out everywhere from another device)
// leaves the account untouched and the result is
// models.ErrAuthSessionVersionChanged.
func (repo *UserRepository) DeleteAccountFromAuthSessionVersion(ctx context.Context, userID uint, expectedSessionVersion int) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// For the reason DeleteAccountAndRelatedData gives; a refused erasure costs
	// one spare file advance, which its rollback records alone, never a revival.
	err := repo.advanceCalendarFeedFenceBestEffort(ctx, userID, func(tx *gorm.DB) error {
		// The claim comes first so the row lock it takes holds every
		// concurrent revocation off until the erasure commits or rolls back.
		if _, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, nil); err != nil {
			return err
		}
		if err := deleteAccountChildRowsTx(tx, userID); err != nil {
			return err
		}
		return tx.Delete(&models.User{}, userID).Error
	})
	if err != nil {
		return err
	}
	repo.purgeExpiredOIDCLogoutStatesBestEffort(ctx)
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// deleteAccountChildRowsTx erases every row an account owns outside the users
// table; each erasure deletes the users row itself right after it.
func deleteAccountChildRowsTx(tx *gorm.DB, userID uint) error {
	if err := tx.Where("user_id = ?", userID).Delete(&models.DailyLog{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.SymptomType{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.CycleDayReminder{}).Error; err != nil {
		return err
	}
	// register_pickup_tokens carries no foreign key, and oidc_identities
	// relies on ON DELETE CASCADE. Delete both explicitly so account
	// erasure stays complete (no orphaned auth-linkage rows) and does not
	// depend on foreign_keys being enforced — GDPR erasure must hold even
	// if the FK pragma is ever disabled.
	if err := tx.Where("user_id = ?", userID).Delete(&models.RegisterPickupToken{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.OIDCIdentity{}).Error; err != nil {
		return err
	}
	// oidc_logout_states rows carry the owner's user_id (migration 031), so
	// erase them explicitly here alongside the other user-scoped tables. The
	// rows written before 031 had a NULL user_id that this predicate could
	// never match, leaving an id_token_hint behind for up to the state TTL
	// after erasure — migration 033 deleted them, so every row in the table is
	// now attributable and this delete covers all of them.
	if err := tx.Where("user_id = ?", userID).Delete(&models.OIDCLogoutState{}).Error; err != nil {
		return err
	}
	// The signed-in-devices registry (migration 055) cascades with the account,
	// but erasure does not lean on the foreign key being enforced.
	if err := tx.Where("user_id = ?", userID).Delete(&models.AuthSession{}).Error; err != nil {
		return err
	}
	// The operator journal survives the erasure (it holds no personal data and
	// no foreign key), but the id of the erased account is cleared from it in
	// this same transaction, so no row keeps naming an owner who no longer exists.
	return tx.Model(&models.OperatorAction{}).
		Where("target_user_id = ?", userID).
		Update("target_user_id", nil).Error
}

// purgeExpiredOIDCLogoutStatesBestEffort is housekeeping after an erasure has
// committed: purge all globally expired logout-state rows so the table does
// not accumulate stale data. It must NOT run inside the erasure transaction —
// on Postgres any errored statement poisons the transaction (SQLSTATE 25P02),
// so an "ignored" purge failure would abort the erasure itself. The error is
// intentionally dropped: a purge failure must not turn a completed erasure
// into a reported failure.
func (repo *UserRepository) purgeExpiredOIDCLogoutStatesBestEffort(ctx context.Context) {
	_ = repo.database.WithContext(ctx).Where("expires_at <= ?", time.Now().UTC()).Delete(&models.OIDCLogoutState{}).Error
}
