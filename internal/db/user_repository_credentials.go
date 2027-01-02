package db

import (
	"context"
	"maps"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// ClaimRecoveryCodeReveal atomically claims the one-time reveal of the owner's
// recovery code, scoped strictly to userID, and returns true iff this call is
// the one that consumed it. It is the recovery-code half of
// ClaimCalendarFeedReveal above and carries the same reasoning: both reveal
// surfaces enforced "shown once" by retracting a cookie, which a retained sealed
// value survives.
func (repo *UserRepository) ClaimRecoveryCodeReveal(ctx context.Context, userID uint, revealedAt time.Time) (bool, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND recovery_code_revealed_at IS NULL", userID).
		Update("recovery_code_revealed_at", revealedAt.UTC())
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// UpdateRecoveryCodeHashAndRevokeSessions rotates the recovery-code hash and
// bumps auth_session_version in one atomic update (recovery-code regeneration).
//
// It ALSO force-clears the calendar-feed token in the SAME Updates() — the
// compromise arm of the approved force-rotate-on-recovery rule. A feed token is
// a long-lived bearer capability that outlives login sessions, so regenerating
// the recovery code (a security-posture reset the owner performs when they
// suspect the account is compromised) must also disarm any feed URL that may
// have leaked. Clearing (not silently re-minting) is deliberate: the old URL
// dies immediately and the owner re-generates a fresh one afterward from
// settings, so a compromise never leaves a working feed behind. It lives in the
// same Updates() as the version bump so a partial failure can never revoke
// sessions while leaving the feed armed (or vice versa).
//
// recovery_code_revealed_at is NULLed in that same statement because the fresh
// code arms its own one-time reveal (migration 036). Only a MINT clears a reveal
// mark: the feed columns are cleared here rather than re-minted, so
// calendar_feed_revealed_at is deliberately left standing — re-arming the reveal
// of a token that no longer resolves would only make a retained sealed cookie
// presentable again. Regression: TestEveryRecoveryCodeMintClearsItsRevealMark.
//
// The session-version bump is a compare-and-set from expectedSessionVersion,
// the version the caller verified the current password against
// (updateFromAuthSessionVersionTx): if another write revoked the account's
// sessions in between, nothing is rotated and the result is
// models.ErrAuthSessionVersionChanged. The session beforeCommit seals is
// minted inside this transaction, after the row is locked, so no later
// revocation can land between the write and that mint.
func (repo *UserRepository) UpdateRecoveryCodeHashAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, recoveryHash string, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		if _, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"recovery_code_hash":            recoveryHash,
			"recovery_code_revealed_at":     nil,
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
		}); err != nil {
			return err
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// runBeforeCommit hands beforeCommit the auth_session_version the write inside
// tx just stored, before tx commits. A rotation that mints a secret its caller
// must still deliver — a recovery code, and the session the reveal is claimed
// under — seals that delivery here, so an error rolls the rotation back rather
// than committing a code nobody can be shown. The version is re-read from the
// row, never derived from a struct loaded before the write. A nil hook has
// nothing to deliver and commits as the write alone did.
func runBeforeCommit(tx *gorm.DB, userID uint, beforeCommit func(sessionVersion int) error) error {
	if beforeCommit == nil {
		return nil
	}
	query, err := scopedUserUpdateTx(tx, userID)
	if err != nil {
		return err // codecov:ignore -- scopedUserUpdateTx refuses only a zero id, and every caller ran requireUserOwnerID on this id before opening the transaction
	}
	var versions []int
	if err := query.Pluck("auth_session_version", &versions).Error; err != nil {
		return err
	}
	if len(versions) != 1 {
		return ErrUserOwnerRequired // codecov:ignore -- the write above matched this row inside the same transaction
	}
	if err := beforeCommit(versions[0]); err != nil {
		return err
	}
	// A session the hook sealed enters the signed-in-devices registry in this
	// transaction: a second connection would wait on the write lock held here,
	// and a row written outside it would outlive a rollback.
	pending := models.PendingAuthSessionFrom(tx.Statement.Context)
	if pending == nil || pending.Row == nil {
		return nil
	}
	if pending.Row.UserID != userID {
		return ErrAuthSessionUnattributed // codecov:ignore -- every hook seals the session of the account it was handed
	}
	return insertAuthSession(tx, *pending.Row)
}

// UpdatePasswordAndRevokeSessions rewrites the password hash and revokes every
// session, by a compare-and-set of auth_session_version from
// expectedSessionVersion, the version the caller verified the current password
// against (updateFromAuthSessionVersionTx). If another write revoked the
// account's sessions in between, nothing is written and the result is
// models.ErrAuthSessionVersionChanged; on success the stored version is
// exactly expectedSessionVersion+1, the one the caller re-issues its session
// at.
func (repo *UserRepository) UpdatePasswordAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, mustChangePassword bool) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		_, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"password_hash":        passwordHash,
			"must_change_password": mustChangePassword,
			"local_auth_enabled":   true,
		})
		return err
	})
}

// ForceResetPasswordAndRevokeSessions is the operator-driven variant of
// UpdatePasswordAndRevokeSessions (the CLI `ovumcy reset-password` path). It rewrites the
// password hash, forces a change-on-next-login, bumps auth_session_version, AND
// force-clears the calendar-feed token — all in one atomic Updates().
//
// It is deliberately SEPARATE from UpdatePasswordAndRevokeSessions because that
// method is ALSO the routine authenticated password-change path
// (SettingsService.ChangePassword), which must NOT disarm the feed: a routine
// change is not a compromise event, and the owner keeps a manual rotate control.
// A forced operator reset, by contrast, is used to recover a compromised or
// locked-out account, so it is the operator-reset arm of the approved
// force-rotate-on-recovery rule: any feed URL that may have leaked is cleared in
// the same write that resets the credential and revokes sessions.
//
// clearSecondFactors is `reset-password --full`: the same UPDATE also clears
// TOTP and the recovery code and withdraws the webhook endpoint, and the same
// transaction deletes every linked OIDC identity, so a factor an attacker
// enrolled or linked, or an endpoint they pointed reminders at, does not
// survive a compromise recovery. The endpoint is withdrawn, not merely
// disabled (WEB-428): a disabled row keeps the intruder's URL one toggle away
// from posting again, and the config-version bump is what makes a delivery
// pass that already read the old row discard its claim, as RevokeRestoredAccess
// does for the same columns. The delete runs after the UPDATE, which holds the owner
// row lock, so a concurrent link either committed before it (and is deleted
// here) or fails its session-version compare-and-set after it. Regression:
// TestForceResetFullDeletesAnIdentityLinkedConcurrentlyOnPostgres.
//
// The second-factor columns are a literal of their own merged into the reset's,
// not keys added by index: the reveal-mark and calendar-feed sweeps read column
// map literals and do not follow index assignment.
func (repo *UserRepository) ForceResetPasswordAndRevokeSessions(ctx context.Context, userID uint, passwordHash string, clearSecondFactors bool) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil {
			return err // codecov:ignore -- userID already passed requireUserOwnerID above, the helper's only refusal
		}
		columns := map[string]any{
			"password_hash":                 passwordHash,
			"must_change_password":          true,
			"local_auth_enabled":            true,
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
			"auth_session_version":          gorm.Expr("auth_session_version + 1"),
		}
		if clearSecondFactors {
			maps.Copy(columns, map[string]any{
				"totp_secret":                 "",
				"totp_enabled":                false,
				"totp_last_used_step":         0,
				"recovery_code_hash":          "",
				"recovery_code_revealed_at":   nil,
				"webhook_enabled":             false,
				"webhook_url":                 "",
				"webhook_last_delivered_at":   nil,
				"webhook_last_failed_at":      nil,
				"webhook_last_failure_reason": nil,
				"webhook_config_version":      gorm.Expr("webhook_config_version + 1"),
			})
		}
		result := query.Updates(columns)
		if result.Error != nil {
			return result.Error // codecov:ignore -- DB-layer error on the reset UPDATE; not reachable in unit tests
		}
		// An account erased between the operator's lookup and this write must not
		// be reported as reset.
		if result.RowsAffected == 0 {
			return ErrUserOwnerRequired
		}
		if !clearSecondFactors {
			return nil
		}
		return tx.Where("user_id = ?", userID).Delete(&models.OIDCIdentity{}).Error
	})
}

// UpgradePasswordHashCAS is the transparent bcrypt-cost upgrade the auth
// service performs after a successful login. It rewrites only password_hash,
// and only while the column still holds oldPasswordHash — the hash that login
// just verified. auth_session_version, must_change_password
// and local_auth_enabled are untouched: same password, stronger hash, so no
// active session is revoked by an internal storage upgrade.
//
// The predicate is what makes the upgrade safe to run late. Between the
// login's read and this write, a password change, reset or operator reset may
// have rewritten the credential; an unconditional write would put the OLD
// password back over it with no session-version bump, and the old password
// would authenticate again after the owner changed it. A lost race returns
// (false, nil) and leaves the newer credential in place; the error is a
// database failure only.
func (repo *UserRepository) UpgradePasswordHashCAS(ctx context.Context, userID uint, oldPasswordHash string, newPasswordHash string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("password_hash = ?", oldPasswordHash).Update("password_hash", newPasswordHash)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// UpdatePasswordRecoveryCodeAndRevokeSessions writes a password hash and a fresh
// recovery-code hash in one atomic update, bumping auth_session_version with
// them. It NULLs recovery_code_revealed_at in the same statement: the code it
// writes is about to be revealed once, so its consumption mark starts unset
// (migration 036). Regression: TestEveryRecoveryCodeMintClearsItsRevealMark.
//
// The session-version bump is a compare-and-set from expectedSessionVersion,
// the version of the session whose step-up authorised the enrollment
// (updateFromAuthSessionVersionTx): if another write revoked the account's
// sessions in between, nothing is enrolled and the result is
// models.ErrAuthSessionVersionChanged.
func (repo *UserRepository) UpdatePasswordRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, recoveryHash string, mustChangePassword bool, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		if _, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"password_hash":             passwordHash,
			"recovery_code_hash":        recoveryHash,
			"recovery_code_revealed_at": nil,
			"must_change_password":      mustChangePassword,
			"local_auth_enabled":        true,
		}); err != nil {
			return err
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// UpdatePasswordRecoveryCodeAndRevokeSessionsCAS is the single-use variant
// used by the password-reset flow. It adds a CAS predicate — `WHERE id = ?
// AND password_hash = <oldHash>` — so concurrent or replayed redeems of the
// same reset token both race to write the new hash and only one wins.
//
// The token embeds a fingerprint of the password_hash at issuance time
// (IsPasswordStateFingerprintMatch). If two requests arrive simultaneously
// with the same valid token, the first UPDATE wins (RowsAffected == 1) and
// writes the new hash; the second finds password_hash != oldHash and affects
// 0 rows, returning ErrResetTokenAlreadyConsumed.
//
// The predicate also carries the auth_session_version the caller read with the
// user row. The reset token is bound to that version, but the binding is only
// checked when the token is resolved; a session revocation, recovery-code
// rotation or 2FA change that lands between that read and this write bumps the
// column, and without the version in the predicate the reset would still land
// on the stale grant. oldSessionVersion is the normalized value (>= 1). A row
// stored at 0 or below cannot match: migration 041 (WEB-50/WEB-65) backfills
// every such row to 1 at boot, so by the time this runs the column is never
// <= 0, and a legacy-0 arm here would only ever match a row that was force-set
// by hand after that migration ran -- never a match this predicate should
// honor.
//
// Returns ErrResetTokenAlreadyConsumed when RowsAffected == 0 (token was
// already redeemed, or the password or session state changed since the row
// was read).
//
// It ALSO force-clears the calendar-feed token in the SAME Updates() — the
// password-reset arm of the approved force-rotate-on-recovery rule. A reset via
// recovery code is a compromise-recovery event (the owner lost the password), so
// any feed URL that may have leaked alongside the password is disarmed in the
// same atomic write that rotates the credential and revokes sessions; the owner
// re-generates a fresh feed afterward. Because the clear rides the same CAS
// UPDATE, a replayed/concurrent redeem that loses the race (RowsAffected == 0)
// neither rotates the credential nor clears the feed — both stay consistent.
// The restore fence is advanced ahead of the CAS (WEB-397), so a losing redeem
// still leaves it advanced; that is harmless, because both halves agree on the
// new token and the feed stays armed.
//
// recovery_code_revealed_at rides that CAS as well, NULLed because the fresh
// code arms its own one-time reveal (migration 036) — and for the same
// consistency reason: the redeem that loses the race must not re-arm a reveal it
// minted no code for. Regression: TestEveryRecoveryCodeMintClearsItsRevealMark.
func (repo *UserRepository) UpdatePasswordRecoveryCodeAndRevokeSessionsCAS(ctx context.Context, userID uint, oldPasswordHash string, oldSessionVersion int, newPasswordHash string, recoveryHash string, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	if oldSessionVersion < 1 {
		return ErrResetTokenAlreadyConsumed
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		result := tx.Model(&models.User{}).
			Where("id = ? AND password_hash = ?", userID, oldPasswordHash).
			Where("auth_session_version = ?", oldSessionVersion).
			Updates(map[string]any{
				"password_hash":                 newPasswordHash,
				"recovery_code_hash":            recoveryHash,
				"recovery_code_revealed_at":     nil,
				"must_change_password":          false,
				"local_auth_enabled":            true,
				"calendar_feed_selector":        nil,
				"calendar_feed_verifier_hash":   nil,
				"calendar_feed_verifier_mac":    nil,
				"calendar_feed_detailed_titles": false,
				"calendar_feed_period_span":     false,
				"calendar_feed_fertile_window":  false,
				"calendar_feed_last_polled_on":  nil,
				"auth_session_version":          gorm.Expr("auth_session_version + 1"),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrResetTokenAlreadyConsumed
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS is the reset write for an
// operator-forced reset of an account that has two-factor on: it rewrites the
// password exactly like UpdatePasswordRecoveryCodeAndRevokeSessionsCAS (same
// compare-and-set predicate, same calendar-feed force-clear and fence advance,
// same session-version bump, must_change_password cleared, local sign-in
// re-enabled) but leaves recovery_code_hash AND recovery_code_revealed_at
// untouched. A forced reset of a two-factor account keeps the owner's code
// unless its challenge spent it (forcedResetKeepsRecoveryCode). The owner's
// existing code stays valid, and the reveal mark stays where it was: NULLing it
// would re-arm the one-time reveal, and the sealed reveal cookie is not bound to
// a code version, so a held cookie would show the old code again.
// Regression: TestForcedResetOfATwoFactorAccountIssuesNoRecoveryCode.
func (repo *UserRepository) UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx context.Context, userID uint, oldPasswordHash string, oldSessionVersion int, newPasswordHash string, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	if oldSessionVersion < 1 {
		return ErrResetTokenAlreadyConsumed
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		result := tx.Model(&models.User{}).
			Where("id = ? AND password_hash = ?", userID, oldPasswordHash).
			Where("auth_session_version = ?", oldSessionVersion).
			Updates(map[string]any{
				"password_hash":                 newPasswordHash,
				"must_change_password":          false,
				"local_auth_enabled":            true,
				"calendar_feed_selector":        nil,
				"calendar_feed_verifier_hash":   nil,
				"calendar_feed_verifier_mac":    nil,
				"calendar_feed_detailed_titles": false,
				"calendar_feed_period_span":     false,
				"calendar_feed_fertile_window":  false,
				"calendar_feed_last_polled_on":  nil,
				"auth_session_version":          gorm.Expr("auth_session_version + 1"),
			})
		if result.Error != nil {
			return result.Error // codecov:ignore -- DB-layer error on the reset UPDATE; not reachable in unit tests
		}
		if result.RowsAffected == 0 {
			return ErrResetTokenAlreadyConsumed
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// BumpAuthSessionVersion is sign-out and sign-out everywhere. The bump is the
// whole revocation, so it advances the fence like every other session writer:
// a restore across nothing but a sign-out must still read as a restore.
//
// Under a request's session (models.WithRequestAuthSession) the bump is a
// compare-and-set from the version that session was authenticated at. A
// requester signed out meanwhile, alone or with every other device, is refused
// with models.ErrAuthSessionVersionChanged: it must not sign out the device that
// ended it. Nothing is ended then, and the session may have been replaced in the
// same browser, so the caller must not report a sign-out.
func (repo *UserRepository) BumpAuthSessionVersion(ctx context.Context, userID uint) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	session, bound := models.RequestAuthSessionFrom(ctx)
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		if bound {
			_, err := updateFromAuthSessionVersionTx(tx, userID, session.SessionVersion, nil)
			return err
		}
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		return query.UpdateColumn("auth_session_version", gorm.Expr("auth_session_version + 1")).Error
	})
}

// UpdateTOTPFieldsAndRevokeSessions atomically rewrites the TOTP-related
// columns and increments auth_session_version, so every active auth cookie
// for the user is invalidated in the same transaction. Both 2FA enable and
// disable change the account's auth posture and therefore must invalidate
// any session that was issued before the change.
//
// totp_last_used_step is set to lastUsedStep in the same statement. An enable
// passes the RFC 6238 step its confirmation code matched, so that code is
// already consumed when the factor goes live and the sign-in challenge
// (ClaimTOTPStep) refuses it as a replay; a disable passes 0, as there is no
// secret left whose steps could be claimed. An enable with a step of 0 or
// below is refused with ErrTOTPEnrollmentStepMissing and writes nothing: that
// floor would leave the confirmation code valid at the first sign-in.
//
// The increment is a compare-and-set from expectedSessionVersion, the version
// the caller verified its factors against (updateFromAuthSessionVersionTx): if
// another write revoked the account's sessions in between, nothing is written
// and the result is models.ErrAuthSessionVersionChanged; on success the stored
// version is exactly expectedSessionVersion+1.
func (repo *UserRepository) UpdateTOTPFieldsAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, encryptedSecret string, enabled bool, lastUsedStep int64) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	if enabled && lastUsedStep <= 0 {
		return ErrTOTPEnrollmentStepMissing
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		_, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"totp_secret":         encryptedSecret,
			"totp_enabled":        enabled,
			"totp_last_used_step": lastUsedStep,
		})
		return err
	})
}

// DisableTOTPConsumingRecoveryCodeAndRevokeSessions is the disable written when
// the second factor presented was the recovery code rather than an
// authenticator code: the TOTP columns are cleared as in
// UpdateTOTPFieldsAndRevokeSessions and the recovery code is spent in the same
// statement (hash and reveal mark cleared), under the same compare-and-set
// from expectedSessionVersion. Every writer of recovery_code_hash bumps the
// session version, so a code rotated after the caller verified it refuses
// this write rather than clearing a code nobody presented.
func (repo *UserRepository) DisableTOTPConsumingRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		_, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"totp_secret":               "",
			"totp_enabled":              false,
			"totp_last_used_step":       int64(0),
			"recovery_code_hash":        "",
			"recovery_code_revealed_at": nil,
		})
		return err
	})
}

// ConsumeRecoveryCodeAndRevokeSessions spends the recovery code an operator-
// forced reset's second-factor challenge was answered with: hash and reveal mark
// are cleared and auth_session_version advances in one compare-and-set write
// from expectedSessionVersion, and the version it left is returned so the reset
// token minted next is bound to it. A code rotated or revoked after the caller
// verified it refuses this write (models.ErrAuthSessionVersionChanged) rather
// than clearing a code nobody presented. Unlike a regeneration it leaves the
// calendar-feed token alone: nothing was minted, and a spent code is no new
// posture to re-arm.
func (repo *UserRepository) ConsumeRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int) (int, error) {
	if err := requireUserOwnerID(userID); err != nil {
		return 0, err
	}
	nextVersion := 0
	err := repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		next, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"recovery_code_hash":        "",
			"recovery_code_revealed_at": nil,
		})
		nextVersion = next
		return err
	})
	if err != nil {
		return 0, err
	}
	return nextVersion, nil
}

// UpgradeTOTPSecretCiphertextCAS is the transparent re-encryption of a legacy
// (pre-aad-binding) TOTP ciphertext under the current aad-bound format, run
// after a successful 2FA code check. It rewrites only totp_secret, and only
// while the column still holds oldCiphertext — the ciphertext that check just
// opened. auth_session_version, totp_enabled and totp_last_used_step are
// untouched: same secret, new sealing, so no active session is revoked by an
// internal storage upgrade.
//
// The predicate is what makes the upgrade safe to run late. Between the
// check's read and this write, a re-enrollment or a disable may have rewritten
// the secret; an unconditional write would put the OLD secret back over it
// with no session-version bump, and the replaced authenticator would pass 2FA
// again. A lost race returns (false, nil) and leaves the newer secret in
// place; the error is a database failure only.
func (repo *UserRepository) UpgradeTOTPSecretCiphertextCAS(ctx context.Context, userID uint, oldCiphertext string, newCiphertext string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("totp_secret = ?", oldCiphertext).Update("totp_secret", newCiphertext)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ClaimTOTPStep atomically claims a TOTP step for the given user. Returns true
// iff the row was updated, i.e. the persisted totp_last_used_step was strictly
// less than `step` at the moment of the UPDATE. Replays and concurrent losers
// observe RowsAffected == 0 and get false.
func (repo *UserRepository) ClaimTOTPStep(ctx context.Context, userID uint, step int64) (bool, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND totp_last_used_step < ?", userID, step).
		Update("totp_last_used_step", step)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}
