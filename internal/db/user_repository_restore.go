package db

import (
	"context"
	"errors"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// DisarmAllCalendarFeedTokens clears the feed-token columns of EVERY armed row,
// whatever its verifier generation. The boot-time restore fence calls it when
// the database turns out not to be the one this instance last ran with — a
// backup restore, or a fence that was recreated — and so does the key-rotation
// sentinel when the stored key epoch differs from the running key's.
//
// The wider predicate is what both triggers demand, and is the one difference
// from DisarmCalendarFeedTokensWithoutMAC above. A restore changes no key:
// selector, bcrypt hash and MAC all come back valid together, and every armed
// row, legacy or current, would serve its old subscribe URL again. A rotation
// only makes a MAC row refuse while the new key runs; returning to the old key
// (K1 to K2 to K1) would make it verify again, so the row itself is cleared.
// Narrowing here would leave exactly the rows the findings are about.
//
// calendar_feed_revealed_at is deliberately left standing, as in every other
// disarm: whether the owner has already been shown a URL is a separate fact
// from whether one is armed. Like every feed-token write it does not bump
// auth_session_version — a feed capability is not a login credential — and the
// row count feeds the startup log.
func (repo *UserRepository) DisarmAllCalendarFeedTokens(ctx context.Context) (int64, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("calendar_feed_selector IS NOT NULL AND calendar_feed_selector != ''").
		Updates(map[string]any{
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
		})
	return result.RowsAffected, result.Error
}

// RevokeRestoredAccess is the restore fence's second bulk write (WEB-399,
// WEB-408), run after DisarmAllCalendarFeedTokens on a boot that saw a
// restore. It bumps auth_session_version on EVERY account, so no cookie minted
// before the boot validates, and clears every stored webhook endpoint with its
// delivery mark, advancing webhook_config_version so a claim snapshotted
// against the restored row cannot complete. The per-kind opt-ins and the lead
// window stay: they are preferences, not a destination.
//
// It also revokes every local password, leaving the account in the shape an
// OIDC-only account has (no hash, no recovery code, local sign-in off). The
// restored hash may be the compromised one a forced reset after the backup
// point replaced, and nothing in the row says which; must_change_password
// would not contain it, because the forced-reset route accepts that same
// password, and the TOTP enrolment that would gate it is cleared below. The account has no sign-in path until an
// operator runs `ovumcy reset-password --full` (and, under oidc_only,
// `ovumcy link-oidc-identity`).
//
// Every TOTP enrollment (secret, enabled flag, replay step) is cleared and
// every oidc_identities row is deleted in the same transaction: a restored
// seed or link cannot be told from one that an operator's compromise reset
// removed after the backup point. With the recovery code revoked above and the
// links gone, no restored account has a sign-in path left, so each owner needs
// the operator's `ovumcy reset-password <email> --full`, then re-enrols TOTP
// and re-links SSO from settings.
//
// Every oidc_logout_states row goes too. It holds a provider ID token for the
// sign-out of one session, and the bump ends every session, so nothing can use
// the row again; a sign-out after the backup point had already deleted it.
//
// The +1 above is not what keeps a pre-restore cookie out: a cookie minted at a
// later version than the backup holds, or for an id the restore frees for a new
// account, can still match a row the bump leaves at the same number. The
// session epoch does (models.AppStateKeyAuthSessionEpoch): newEpoch replaces
// the stored one in the same transaction, so a restore boot that revoked
// accounts cannot have left the old epoch in force. A blank newEpoch is refused
// before anything is written.
//
// All statements run in one transaction, so a failure leaves none of them and
// the boot retries.
func (repo *UserRepository) RevokeRestoredAccess(ctx context.Context, newEpoch string) (models.RestoreRevocationCounts, error) {
	if strings.TrimSpace(newEpoch) == "" {
		return models.RestoreRevocationCounts{}, errors.New("revoke restored access: a session epoch is required")
	}
	var counts models.RestoreRevocationCounts
	err := repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setAppStateTx(tx, models.AppStateKeyAuthSessionEpoch, newEpoch); err != nil {
			return err
		}
		// The second factor rides in the dump too, and a restore cannot tell
		// whether an operator removed it after the backup point: a TOTP seed an
		// attacker enrolled before a compromise reset would come back. Counted
		// first, because the two bumping statements below clear it on every row.
		var secondFactors int64
		if err := tx.Model(&models.User{}).
			Where("totp_enabled = ? OR (totp_secret IS NOT NULL AND totp_secret != '')", true).
			Count(&secondFactors).Error; err != nil {
			return err
		}
		// Accounts without a local password first: once the statement below
		// has run, every account matches this predicate and would be bumped
		// twice. A legacy passwordless row can still hold a recovery-code
		// hash, so it is cleared here too.
		passwordless := tx.Model(&models.User{}).
			Where("id > 0 AND local_auth_enabled = ? AND password_hash = ''", false).
			Updates(map[string]any{
				"recovery_code_hash":        "",
				"recovery_code_revealed_at": nil,
				"totp_secret":               "",
				"totp_enabled":              false,
				"totp_last_used_step":       int64(0),
				"auth_session_version":      gorm.Expr("auth_session_version + 1"),
			})
		if passwordless.Error != nil {
			return passwordless.Error
		}
		// The bump rides in the same UPDATE as the hash it revokes, as every
		// password_hash writer's must.
		passwords := tx.Model(&models.User{}).
			Where("id > 0 AND (local_auth_enabled = ? OR password_hash != '')", true).
			Updates(map[string]any{
				"password_hash":             "",
				"recovery_code_hash":        "",
				"recovery_code_revealed_at": nil,
				"local_auth_enabled":        false,
				"totp_secret":               "",
				"totp_enabled":              false,
				"totp_last_used_step":       int64(0),
				"auth_session_version":      gorm.Expr("auth_session_version + 1"),
			})
		if passwords.Error != nil {
			return passwords.Error
		}
		webhooks := tx.Model(&models.User{}).
			Where("webhook_url != '' OR webhook_enabled = ?", true).
			Updates(map[string]any{
				"webhook_enabled":             false,
				"webhook_url":                 "",
				"webhook_last_delivered_at":   nil,
				"webhook_last_failed_at":      nil,
				"webhook_last_failure_reason": nil,
				"webhook_config_version":      gorm.Expr("webhook_config_version + 1"),
			})
		if webhooks.Error != nil {
			return webhooks.Error
		}
		// The SSO links ride in the dump too, and a restore cannot tell a link
		// an operator removed after the backup point from one that survived.
		identities := tx.Where("id > 0").Delete(&models.OIDCIdentity{})
		if identities.Error != nil {
			return identities.Error
		}
		logoutStates := tx.Where("1 = 1").Delete(&models.OIDCLogoutState{})
		if logoutStates.Error != nil {
			return logoutStates.Error
		}
		counts = models.RestoreRevocationCounts{
			Sessions:         passwordless.RowsAffected + passwords.RowsAffected,
			WebhookEndpoints: webhooks.RowsAffected,
			LocalSignIns:     passwords.RowsAffected,
			SecondFactors:    secondFactors,
			OIDCIdentities:   identities.RowsAffected,
			OIDCLogoutStates: logoutStates.RowsAffected,
		}
		return nil
	})
	if err != nil {
		return models.RestoreRevocationCounts{}, err
	}
	return counts, nil
}
