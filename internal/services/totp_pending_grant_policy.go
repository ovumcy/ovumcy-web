package services

import "github.com/ovumcy/ovumcy-web/internal/models"

// SecondFactorGrantCurrent decides whether a pending second-factor grant — the
// state a first factor leaves behind while the TOTP challenge is outstanding —
// may still be completed for user.
//
// The grant carries the auth_session_version its first factor was verified at.
// Every credential or posture change (password change or reset, recovery-code
// regeneration, forced operator reset, TOTP enable/disable, session revocation)
// bumps that column, so a grant minted before any of them is refused: a correct
// code must not finish a sign-in whose password has since been changed or whose
// sessions the owner has since revoked. A grant carrying no version is refused
// rather than read as version 1.
//
// An account with a pending forced reset (forcedResetPending) is refused as
// well: such an account is challenged by a forced-reset grant instead
// (ForcedResetGrantCurrent), and an ordinary grant minted before the flag was set
// must not mint a session the flag exists to withhold. The operator reset
// bumps the version too, so the flag check is the second of two gates, not the
// only one.
func SecondFactorGrantCurrent(grantedSessionVersion int, user *models.User) bool {
	if user == nil || grantedSessionVersion < 1 {
		return false
	}
	if forcedResetPending(*user) {
		return false
	}
	return AuthSessionVersionsMatch(grantedSessionVersion, user.AuthSessionVersion)
}

// ForcedResetGrantCurrent is SecondFactorGrantCurrent's counterpart for the
// challenge an OIDC sign-in into an operator-forced reset raises: that grant
// exists only while the flag is set and TOTP is on, and dies with any change
// that moves the session version (a completed reset among them).
func ForcedResetGrantCurrent(grantedSessionVersion int, user *models.User) bool {
	if user == nil || grantedSessionVersion < 1 {
		return false
	}
	if !forcedResetPending(*user) || !user.TOTPEnabled {
		return false
	}
	return AuthSessionVersionsMatch(grantedSessionVersion, user.AuthSessionVersion)
}
