package models

import "errors"

// Sentinels that more than one layer has to name.
//
// internal/services deliberately does not import internal/db: the business
// layer would then carry the driver and the migration set in its build graph.
// A fact both layers speak about therefore has nowhere to live inside either of
// them, and declaring it in both produces two errors.New values with identical
// text — never errors.Is-equal, so a comparison across the boundary is false
// for an error whose message is character-for-character the one being tested
// for, while reading as a working check.
//
// internal/models is the one package both already import, and it costs nothing
// to reach: it is transport-free, and neither layer's dependency set grows by a
// single package. Each layer re-exports the value under its own name, so both
// spellings are the same error.
//
// A sentinel belongs here only when both layers need it. One that a single
// layer raises and only its own callers inspect stays in that layer.
// Regression: TestNoErrorSentinelTextIsDeclaredInMoreThanOneLayer.
var (
	// ErrResetTokenAlreadyConsumed reports that a password-reset redeem lost
	// the compare-and-swap: the token had already been redeemed, or the
	// password state changed after the token was issued. Raised by the CAS
	// update in the user repository and surfaced unchanged by the auth
	// service, it marks a replay or a concurrent redeem, not a DB failure.
	ErrResetTokenAlreadyConsumed = errors.New("reset token already consumed")

	// ErrTOTPEnrollmentStepMissing reports a 2FA enable whose replay floor is
	// not a positive RFC 6238 step: no enrollment code produced it, and with it
	// the confirmation code would stay valid at the first sign-in. Raised by
	// the TOTP service ahead of the write, and by the user repository's TOTP
	// writer for a caller that reaches it directly.
	ErrTOTPEnrollmentStepMissing = errors.New("totp enrollment step missing")

	// ErrOIDCLogoutStateUnattributed reports that a provider-logout state
	// read, write or delete arrived with no owner id. Every row is one
	// owner's, so a missing owner is invalid input rather than a licence to
	// match every owner. Raised by the logout-state repository, and ahead of
	// it by the service that fronts it: both layers refuse a zero owner on
	// their own, and this is the one value both refusals carry.
	ErrOIDCLogoutStateUnattributed = errors.New("oidc logout state requires an owner id")

	// ErrOIDCUnlinkLastSignIn reports that removing an identity would leave the
	// account with no way to sign in: no other linked identity, and no local
	// password sign-in available. The service answers it from its own read for
	// the common case; the identity repository raises it again from inside the
	// delete transaction, after locking the account row, so two concurrent
	// unlinks cannot each count the other's identity and remove both.
	ErrOIDCUnlinkLastSignIn = errors.New("oidc unlink would remove the last sign-in method")

	// ErrAuthSessionVersionChanged reports that a revoking write found the
	// account at a session version other than the one its caller verified a
	// factor against: another write revoked the account's sessions in between,
	// and this write rolled back rather than hand its caller a session that
	// outlives that revocation.
	ErrAuthSessionVersionChanged = errors.New("auth session version changed since it was read")

	// ErrShownAccountChanged reports that the operator's erasure did not find
	// the account it was handed: the row is gone, or its id now carries another
	// address, role or creation time. Nothing was erased.
	ErrShownAccountChanged = errors.New("the account has changed or is gone since the command looked it up")

	// ErrCalendarFeedChanged reports that a mint named a calendar link state the
	// account no longer has: another link was created, or this one removed,
	// since the page that asked was rendered. Nothing was written.
	ErrCalendarFeedChanged = errors.New("calendar feed changed since it was shown")

	// ErrStoredDayLimit reports that a new day would take the account past
	// MaxStoredDaysPerOwner. Nothing was written.
	ErrStoredDayLimit = errors.New("stored day limit reached")

	// ErrWebhookConfigVersionChanged reports that a webhook-settings save found
	// the row at a revocation epoch other than the one its caller read: another
	// delivery-configuration write (a removal, a save from another device or the
	// CLI) landed in between, and this save wrote nothing rather than re-store an
	// endpoint decided from a row that no longer exists.
	ErrWebhookConfigVersionChanged = errors.New("webhook settings changed since they were read")
	// ErrCycleDayReminderNotFound reports that no cycle-day reminder with the id
	// belongs to the owner — the same answer for another owner's id.
	ErrCycleDayReminderNotFound = errors.New("cycle-day reminder not found")
	// ErrCycleDayReminderLimit reports that the owner already holds
	// CycleDayReminderMaxPerOwner rules.
	ErrCycleDayReminderLimit = errors.New("cycle-day reminder limit reached")
	// ErrUserOwnerRequired reports a write meant for exactly one account that
	// found none to act on: a zero id, or a guarded update whose guard matched
	// no row. Raised by the user repository; the onboarding service reads it to
	// tell a step that lost the race to a completion from a storage fault, which
	// must surface as itself.
	ErrUserOwnerRequired = errors.New("user owner is required")
)
