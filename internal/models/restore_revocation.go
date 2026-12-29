package models

// RestoreRevocationCounts reports what the restore fence revoked beside the
// calendar feeds on a boot that saw a restore (WEB-399), for the startup log.
type RestoreRevocationCounts struct {
	// Sessions counts the accounts whose auth_session_version was bumped:
	// every account, since every one of them may hold a cookie minted before
	// the backup point that a revocation after it had killed.
	Sessions int64
	// WebhookEndpoints counts the accounts whose stored webhook endpoint was
	// cleared.
	WebhookEndpoints int64
	// LocalSignIns counts the accounts whose local password was revoked
	// (WEB-408): the restored hash may be one a forced reset or a password
	// change after the backup point replaced, so it signs nobody in until an
	// operator sets a new one with `ovumcy reset-password`.
	// The name avoids "password": it is a row count, and CodeQL's
	// clear-text-logging query judges a logged field by its name.
	LocalSignIns int64
	// SecondFactors counts the accounts whose TOTP enrollment was cleared:
	// the restored seed may be one an operator removed after the backup
	// point, so the owner enrols again.
	SecondFactors int64
	// OIDCIdentities counts the deleted oidc_identities rows, for the same
	// reason: a restored link may be one an operator unlinked after the
	// backup point.
	OIDCIdentities int64
	// OIDCLogoutStates counts the deleted oidc_logout_states rows. Each holds a
	// provider ID token for a session this same pass ended.
	OIDCLogoutStates int64
}
