package db

import (
	"context"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func (repo *UserRepository) UpdateDisplayName(ctx context.Context, userID uint, displayName string) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	if err := query.Update("display_name", displayName).Error; err != nil {
		return err
	}
	// The previous name stays in the -wal file until a checkpoint; a change or
	// clear is an erasure of it, so cut the log as the note and label erasures do.
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// ReplaceDisplayName is UpdateDisplayName on condition: the name is written only
// while the stored one is among from. False means it is not, and nothing was
// written. One statement decides and writes, so no other save fits in between.
func (repo *UserRepository) ReplaceDisplayName(ctx context.Context, userID uint, from []string, displayName string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("display_name IN ?", from).Update("display_name", displayName)
	if result.Error != nil {
		return false, result.Error
	}
	repo.truncateSQLiteJournalBestEffort(ctx)
	return result.RowsAffected == 1, nil
}

// UpdateUserTimezone persists the owner's IANA timezone name (e.g.
// "Europe/Belgrade"), scoped strictly to userID. The caller (the settings
// service) is responsible for passing only a value that has already cleared the
// request-timezone validator; this method never validates and only writes the
// single column. It touches no security-posture field, so it deliberately does
// not bump auth_session_version.
func (repo *UserRepository) UpdateUserTimezone(ctx context.Context, userID uint, timezone string) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	return query.Update("timezone", timezone).Error
}

// ReplaceUserTimezone is UpdateUserTimezone on condition: the zone is written
// only while the stored one is from. False means it is not, and nothing was
// written. One statement decides and writes, so no other save fits in between.
// An account that never stored a zone may hold NULL, which reads as empty.
func (repo *UserRepository) ReplaceUserTimezone(ctx context.Context, userID uint, from string, timezone string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("COALESCE(timezone, '') = ?", from).Update("timezone", timezone)
	return result.RowsAffected == 1, result.Error
}

// UpdateInterfaceLanguage persists the owner's chosen UI language
// (users.interface_language, migration 034) scoped strictly to userID. The
// caller (SettingsService) passes a code already validated against the shipped
// locale catalogue — this method never validates and writes the single column
// only. It touches no security-posture field, so it deliberately does not bump
// auth_session_version.
//
// It returns whether a row was actually updated. A settings save is the one
// caller, and for it a zero-row outcome means the account is gone: reporting it
// as "saved" would show the owner a success flash for a preference nothing
// stored. The distinction has to come from here, because an UPDATE that matches
// nothing is not an error to the driver.
func (repo *UserRepository) UpdateInterfaceLanguage(ctx context.Context, userID uint, language string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Update("interface_language", language)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ReplaceInterfaceLanguage is UpdateInterfaceLanguage on condition: the language
// is written only while the stored one is among from.
func (repo *UserRepository) ReplaceInterfaceLanguage(ctx context.Context, userID uint, from []string, language string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("interface_language IN ?", from).Update("interface_language", language)
	return result.RowsAffected == 1, result.Error
}

// ListOwnerLutealPhaseRows returns the per-owner projection the one-shot boot
// recompute of the derived luteal-phase cache walks
// (services.LutealPhaseRecomputer): the id it may update, the stored timezone it
// resolves the owner's calendar day at without a browser request, and the stored
// estimate it compares the recomputed value against. Three columns and nothing
// else — the pass reads day logs through DailyLogRepository, so it never needs a
// sensitive users column.
//
// Scoped to owner rows: luteal_phase is meaningless for any other role, and the
// column CHECK still admits 'partner' even though both account-creating methods
// refuse it. Narrowing the population to one value is safe here for a reason
// worth stating, since a filter that silently drops a row leaves that account on
// its stale estimate forever: the column is NOT NULL and its CHECK admits only
// 'owner' and 'partner', so 'owner' is the whole of the population this pass is
// meant to walk. There is no NULL row, no empty-string row and no third spelling
// for the predicate to exclude by accident.
//
// Ordered by id for a stable listing the projection test can assert against.
// The pass itself does not depend on the order: it derives and writes each row
// independently, with no batching and no resume point, so a retry re-derives
// every row whatever sequence it sees.
func (repo *UserRepository) ListOwnerLutealPhaseRows(ctx context.Context) ([]models.LutealPhaseRecomputeRow, error) {
	rows := make([]models.LutealPhaseRecomputeRow, 0)
	if err := repo.database.WithContext(ctx).
		Model(&models.User{}).
		Select("id", "timezone", "luteal_phase", "last_period_start").
		Where("role = ?", models.RoleOwner).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (repo *UserRepository) UpdateByID(ctx context.Context, userID uint, updates map[string]any) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	return query.Updates(updates).Error
}

func (repo *UserRepository) LoadSettingsByID(ctx context.Context, userID uint) (models.User, error) {
	var user models.User
	if err := repo.database.WithContext(ctx).
		Select(
			"cycle_length",
			"period_length",
			"luteal_phase",
			"auto_period_fill",
			"local_auth_enabled",
			"irregular_cycle",
			"track_bbt",
			"temperature_unit",
			"track_cervical_mucus",
			"track_lh_test",
			"track_bbt_details",
			"hide_sex_chip",
			"hide_cycle_factors",
			"hide_notes_field",
			"show_historical_phases",
			"week_starts_on",
			"interface_language",
			"shown_period_tip",
			"age_group",
			"usage_goal",
			"unpredictable_cycle",
			"long_period_warning_cycle_start",
			"last_period_start",
			"reminder_lead_days",
			// The owner's persisted IANA zone (models.User.Timezone doc comment):
			// not sensitive, not a secret, and needed here so
			// DayService/ImportService.refreshDerivedCycleSettings can bound the
			// persisted luteal_phase cache at the OWNER's today via
			// resolveOwnerLocation instead of the request's zone (SEC-M14).
			"timezone",
			// Webhook notification settings (issue #124) load here so the
			// settings page can render the write-only URL field's status
			// (configured + host) and the enable/notify toggles. webhook_url is
			// CIPHERTEXT — the settings view decrypts only to extract the host.
			"webhook_enabled",
			"webhook_url",
			"webhook_notify_period",
			"webhook_notify_ovulation",
			// The revocation epoch a webhook save pins its UPDATE to, so a save
			// decided from this read cannot land over a later removal.
			"webhook_config_version",
			// The two marks migration 039 added. They are here and the two
			// *_last_sent_cycle_start watermarks are deliberately NOT: a watermark
			// is a claim taken before a POST and would be read as a delivery time
			// by anything that rendered it, which is the misreading these two
			// columns exist to replace.
			"webhook_last_delivered_at",
			// The last failed delivery (migration 053): a time and a coarse code.
			"webhook_last_failed_at",
			"webhook_last_failure_reason",
			"calendar_feed_key_epoch",
			// The feed columns the egress ledger reads. The selector says a
			// token exists; calendar_feed_revealed_at marks the one-time reveal
			// as CONSUMED and is not a record that anyone fetched the feed.
			// calendar_feed_last_polled_on (migration 040) IS such a record,
			// coarsened to the owner's calendar day on purpose -- it is the one
			// deliberate exception to "polls are unaudited", added so an owner
			// has something to act on beside revoke-and-rotate. No verifier
			// lands here: the plaintext is never stored and the hash and MAC
			// are not renderable.
			"calendar_feed_selector",
			"calendar_feed_revealed_at",
			"calendar_feed_last_polled_on",
			"calendar_feed_detailed_titles",
			"calendar_feed_period_span",
			"calendar_feed_fertile_window",
		).
		First(&user, userID).Error; err != nil {
		return models.User{}, err
	}
	return user, nil
}
