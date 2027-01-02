package db

import (
	"context"
	"errors"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// SaveCalendarFeedToken sets (creates or rotates) the calendar-feed token
// columns for one owner, scoped strictly to userID. VerifierHash MUST already be
// a bcrypt hash and VerifierMAC an already-computed keyed authenticator — the
// caller derives both from the secret verifier via
// services.GenerateCalendarFeedToken before this method runs, so persistence
// never writes the verifier plaintext. Selector is the non-secret,
// UNIQUE-indexed lookup id.
//
// Both verifier columns are written on every mint: the MAC is what the feed
// endpoint compares, and the bcrypt hash stays current so a rollback to a binary
// that predates migration 032 keeps verifying freshly minted tokens.
//
// Rotation reuses this method: writing a fresh triple overwrites the previous
// one, so the old token stops verifying (its verifier matches neither the new MAC
// nor the new hash, and its selector no longer resolves). It touches only the
// feed-token columns and deliberately does NOT bump auth_session_version: a feed
// token is a per-surface capability, not an account credential, so rotating it
// must not revoke the owner's login sessions.
//
// It also NULLs calendar_feed_revealed_at in the SAME Updates(): a mint arms a
// fresh one-time reveal of the new subscribe URL, so the consumption mark of the
// previous one must not outlive the token it was about. Riding the same write
// means a mint can never leave a token armed with a stale mark that would refuse
// its own reveal.
//
// calendar_feed_key_epoch (migration 039) rides it for the same reason and is
// the only place that value is ever stamped: it names the verification regime
// this token was minted under, so arming a token and recording what armed it are
// one event. Revoke and both bulk disarms deliberately leave it standing — they
// clear the token, and a stamp without a token asserts nothing. That keeps this
// the sole writer, so the restore-fence completeness guard needs no exemption
// for it.
func (repo *UserRepository) SaveCalendarFeedToken(ctx context.Context, userID uint, columns models.CalendarFeedTokenColumns) error {
	// The zero-id refusal comes before the fence, not after it: an id that names
	// no owner retires no token, and a fence advanced for it records a
	// revocation that never happened — a restore from any backup taken before it
	// then disarms every armed feed.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// Fence file ahead of the row write, marker in its transaction: see
	// advanceCalendarFeedFenceOrRefuse. A rotation retires the previous token, so this
	// write is a revocation as much as ClearCalendarFeedToken is.
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		// The comparison is part of the update itself, so no other mint or
		// revoke lands between the two. A removed link reads as empty.
		pinned := query
		if columns.ReplacesSelector != nil {
			pinned = query.Where("COALESCE(calendar_feed_selector, '') = ?", *columns.ReplacesSelector)
		}
		result := pinned.Updates(map[string]any{
			"calendar_feed_selector":      columns.Selector,
			"calendar_feed_verifier_hash": columns.VerifierHash,
			"calendar_feed_verifier_mac":  columns.VerifierMAC,
			"calendar_feed_revealed_at":   nil,
			"calendar_feed_key_epoch":     columns.KeyEpoch,
			// A mint/rotate starts a fresh mark for the fresh link: the
			// previous token's poll history says nothing about whether anyone
			// has polled THIS one yet, and NULL is the "never successfully
			// polled" state every rearmed feed starts in.
			"calendar_feed_last_polled_on": nil,
			// The title choice belongs to this link (WEB-379). Every disarm
			// clears it too: a pre-v2 binary mints without writing it, so a flag
			// left on a revoked row would carry over to that link after a
			// re-upgrade (WEB-389).
			"calendar_feed_detailed_titles": columns.DetailedTitles,
			// The span opt-ins belong to this link the same way (WEB-381).
			"calendar_feed_period_span":    columns.PeriodSpan,
			"calendar_feed_fertile_window": columns.FertileWindow,
		})
		if result.Error == nil && result.RowsAffected == 0 && columns.ReplacesSelector != nil {
			return models.ErrCalendarFeedChanged
		}
		return result.Error
	})
}

// ClaimCalendarFeedReveal atomically claims the one-time reveal of the owner's
// calendar-feed subscribe URL, scoped strictly to userID. It returns true iff
// this call is the one that consumed it — the persisted
// calendar_feed_revealed_at was NULL at the moment of the UPDATE.
//
// The compare-and-set is the whole mechanism: clearing the sealed cookie in the
// reveal response asks the browser to forget the value, while a client that kept
// it can present it again. A replay and a concurrent second reveal both find the
// column already set, affect zero rows, and get false. Shaped after ClaimTOTPStep,
// which claims a TOTP step the same way and for the same reason.
//
// The claim also names the selector the reveal was minted for and matches only
// while the row still carries it: a reveal cookie from before a rotation then
// claims nothing, and the new link's mark stays unclaimed for its own cookie.
// An empty selector claims nothing — a missing operand must not disable the
// comparison.
func (repo *UserRepository) ClaimCalendarFeedReveal(ctx context.Context, userID uint, selector string, revealedAt time.Time) (bool, error) {
	if selector == "" {
		return false, nil
	}
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND calendar_feed_selector = ? AND calendar_feed_revealed_at IS NULL", userID, selector).
		Update("calendar_feed_revealed_at", revealedAt.UTC())
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// BackfillCalendarFeedVerifierMAC writes the keyed verifier authenticator into a
// row minted before migration 032, which carries a bcrypt hash but no MAC. The
// MAC cannot be derived from the hash (that is the point of a hash), so the only
// moment it can be computed is a request that presents the correct verifier
// plaintext — the feed's own verification path calls this after a successful
// bcrypt fallback, and the row then joins the microsecond fast path.
//
// The UPDATE is a compare-and-set, not a blind write, and every predicate earns
// its place:
//
//   - id = ? scopes the write to the resolved owner (never another row).
//   - calendar_feed_selector = ? pins it to the token that was just verified. If
//     the owner rotated or revoked the feed between the read and this write, the
//     selector no longer matches, zero rows are affected, and the stale MAC is
//     NOT written — without this, a backfill racing a rotation could pair the old
//     token's MAC with the new token's hash and break the fresh subscribe URL
//     until the next rotation.
//   - the NULL-or-empty guard keeps it idempotent and one-way: a row that already
//     carries a MAC is never overwritten, so this path can never replace a live
//     authenticator (in particular it can never "repair" a MAC that mismatches
//     because SECRET_KEY was rotated — that case is a deliberate hard refusal).
//
// A zero-row outcome is a normal, expected result, so it is not an error: the
// caller treats a failed backfill as a missed optimization and still serves the
// feed.
func (repo *UserRepository) BackfillCalendarFeedVerifierMAC(ctx context.Context, userID uint, selector string, verifierMAC string) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND calendar_feed_selector = ? AND (calendar_feed_verifier_mac IS NULL OR calendar_feed_verifier_mac = '')", userID, selector).
		Update("calendar_feed_verifier_mac", verifierMAC).Error
}

// MarkCalendarFeedPolled records, at most once per owner calendar day, that a
// successful token-verified poll served the .ics feed for `day` (WEB-46,
// migration 040; cited by SECURITY.md's Calendar Feed Subscription rows). It
// is called synchronously by CalendarFeedService.ResolveFeed
// right after it builds a successful feed body, never on a failure path, and
// its caller drops the error -- a missed write costs one calendar day of
// staleness on the "last checked" indicator, never a failed poll.
//
// The UPDATE is a compare-and-set shaped exactly like MarkWebhookDelivered's:
//
//   - id = ? scopes the write to the resolved owner (never another row).
//   - calendar_feed_selector = ? pins it to the token that was just verified.
//     If the owner rotated or revoked the feed between the read and this
//     write, the selector no longer matches, zero rows are affected, and no
//     stale mark is written for a token that no longer resolves.
//   - the NULL-or-earlier guard is monotonic: a row already holding today (or
//     a later date, defensively) is never moved backwards. The caller already
//     skips the call in the common case where the loaded row holds today, so
//     this predicate is the belt to that suspenders -- it is what keeps the
//     write safe even if a caller someday stops checking first.
//
// A zero-row outcome is a normal, expected result (lost race with a rotation,
// or the mark already stood at today), so it is not an error.
func (repo *UserRepository) MarkCalendarFeedPolled(ctx context.Context, userID uint, selector string, day time.Time) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	stamp := day.UTC()
	return repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND calendar_feed_selector = ?", userID, selector).
		Where("calendar_feed_last_polled_on IS NULL OR calendar_feed_last_polled_on < ?", stamp).
		Update("calendar_feed_last_polled_on", stamp).Error
}

// ClearCalendarFeedToken revokes an owner's calendar feed by NULLing every feed
// token column, scoped strictly to userID. After this the feed URL 404s (its
// selector resolves no row). Like SaveCalendarFeedToken it does not bump
// auth_session_version — revoking a per-surface capability is not a change to the
// account's login security posture. Uses a typed nil so the columns become SQL
// NULL (feed off), matching the "both NULL = off" default.
func (repo *UserRepository) ClearCalendarFeedToken(ctx context.Context, userID uint) error {
	// The zero-id refusal comes before the fence, not after it: an id that names
	// no owner revokes nothing, and a fence advanced for it records a revocation
	// that never happened — a restore from any backup taken before it then
	// disarms every armed feed.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// Fence file ahead of the row write, marker in its transaction: see
	// advanceCalendarFeedFenceOrRefuse. This write IS the revocation, so the fence has
	// to be ahead of it — a crash in between then leaves the owner's intent
	// enforced at the next boot instead of lost.
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		return query.Updates(map[string]any{
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
		}).Error
	})
}

// DisarmCalendarFeedTokensWithoutMAC clears the feed-token columns of every row
// that is armed (non-empty selector) but carries NO verifier MAC — the rows
// minted before migration 032, whose bcrypt hash verifies independently of
// SECRET_KEY. The boot-time rotation sentinel calls it only on the boot where
// no calendar-feed key epoch is stored yet (a first start, or an upgrade past
// the sentinel): nothing records which key minted those rows, so the legacy
// ones, which a MAC backfill under today's key would re-arm, are cleared. A
// detected rotation uses DisarmAllCalendarFeedTokens instead.
//
// Rows that do carry a MAC are left in place here: on the absent-epoch boot the
// running key is the only key there is evidence of, and they verify under it.
//
// Like every feed-token write it does not bump auth_session_version: a feed
// capability is not a login credential. The row count feeds the startup log.
func (repo *UserRepository) DisarmCalendarFeedTokensWithoutMAC(ctx context.Context) (int64, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("calendar_feed_selector IS NOT NULL AND calendar_feed_selector != '' AND (calendar_feed_verifier_mac IS NULL OR calendar_feed_verifier_mac = '')").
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

// HasArmedCalendarFeed reports whether any account holds a feed link. It spans
// accounts on purpose: the boot asks it about the server, never about an owner.
func (repo *UserRepository) HasArmedCalendarFeed(ctx context.Context) (bool, error) {
	var armed int64
	err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("calendar_feed_selector IS NOT NULL AND calendar_feed_selector != ''").
		Count(&armed).Error
	return armed > 0, err
}

// FindByCalendarFeedSelector resolves the single owner whose calendar_feed_selector
// equals selector, for the by-selector feed lookup (a later slice). It returns
// (user, true, nil) on a hit and (zero, false, nil) when no row matches — the
// same not-found shape as FindByIDOptional — so the caller can keep
// a missing selector and a wrong verifier observationally identical (no oracle).
//
// An empty selector is treated as an immediate miss and never hits the database:
// a feed-off row stores NULL (not the empty string), and an equality match on the
// empty string would never match a NULL column anyway, but the guard makes the
// intent explicit and avoids a pointless query. The returned user carries both
// CalendarFeedVerifierMAC and CalendarFeedVerifierHash so the caller can
// constant-time-verify the verifier half — via the MAC, or via bcrypt for a row
// minted before migration 032 — without a second read.
func (repo *UserRepository) FindByCalendarFeedSelector(ctx context.Context, selector string) (models.User, bool, error) {
	if selector == "" {
		return models.User{}, false, nil
	}
	var user models.User
	if err := repo.database.WithContext(ctx).Where("calendar_feed_selector = ?", selector).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.User{}, false, nil
		}
		return models.User{}, false, err
	}
	return user, true, nil
}
