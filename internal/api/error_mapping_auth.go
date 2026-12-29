package api

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func authValidationErrorSpec(key string) APIErrorSpec {
	return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, key)
}

func authInvalidInputErrorSpec() APIErrorSpec {
	return authValidationErrorSpec("invalid input")
}

func authConsentRequiredErrorSpec() APIErrorSpec {
	return authValidationErrorSpec("consent required")
}

func totpInvalidCodeErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "totp invalid code")
}

func totpSessionExpiredErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "totp session expired")
}

// totpAlreadyEnabledErrorSpec answers an enrollment submit that finds no setup
// cookie on an account whose second factor is already on: the first submit
// consumed the cookie, and a stale tab sent the form again.
func totpAlreadyEnabledErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "totp already enabled")
}

// totpSetupReplacedErrorSpec answers an enrollment submit from a setup page
// that a later visit replaced: its code belongs to a secret that is gone.
func totpSetupReplacedErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "totp setup replaced")
}

func totpInternalErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "totp internal error")
}

func totpRateLimitedErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "totp too many attempts")
}

// recoveryCodeSecondFactorErrorSpec answers a refused second factor on a
// recovery-code regeneration under the settings form, so the recovery block
// shows it in its own island.
func recoveryCodeSecondFactorErrorSpec(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrTOTPRateLimited):
		return totpDisableRateLimitedErrorSpec()
	case errors.Is(err, services.ErrTOTPDisableCodeMalformed),
		errors.Is(err, services.ErrTOTPDisableCodeInvalid):
		return settingsFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "totp invalid code")
	}
	return totpInternalErrorSpec()
}

// forcedOIDCResetSecondFactorErrorSpec answers a refused code on the challenge
// that stands before an OIDC-reached forced reset, under the sign-in
// challenge's own keys.
func forcedOIDCResetSecondFactorErrorSpec(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrTOTPRateLimited):
		return totpRateLimitedErrorSpec()
	case errors.Is(err, services.ErrTOTPDisableCodeMalformed),
		errors.Is(err, services.ErrTOTPDisableCodeInvalid):
		return totpInvalidCodeErrorSpec()
	}
	return totpInternalErrorSpec()
}

// mapForcedOIDCResetIssueError answers a forced-from-OIDC reset that stops
// before its token: SignInStop's refusals keep their own keys, and anything
// else is the token write failing.
func mapForcedOIDCResetIssueError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrOIDCAccountUnavailable),
		errors.Is(err, services.ErrAuthSecondFactorUnavailable):
		return mapAuthOIDCError(err)
	}
	return authResetTokenCreateErrorSpec()
}

func totpDisableRateLimitedErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "totp too many attempts")
}

// totpEnrollRateLimitedErrorSpec answers a spent totp.enroll budget the way the
// disable route answers a spent re-auth one: a settings-form refusal under
// the same key, so it needs no message of its own.
func totpEnrollRateLimitedErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "totp too many attempts")
}

func invalidResetTokenErrorSpec() APIErrorSpec {
	return authValidationErrorSpec("invalid reset token")
}

// authSecondFactorUnavailableErrorSpec refuses a sign-in whose enrolled TOTP
// secret no longer decrypts (WEB-621). Only a caller who passed the first
// factor reaches it, so naming the cause discloses nothing to anyone else.
func authSecondFactorUnavailableErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "two-factor unavailable")
}

func passwordChangeRequiredErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "password change required")
}

func mapAuthRegisterError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrAuthRegistrationDisabled):
		return authFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "registration disabled")
	case errors.Is(err, services.ErrAuthSetupCodeInvalid):
		return authValidationErrorSpec("setup code invalid")
	case errors.Is(err, services.ErrAuthPasswordMismatch):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "password mismatch")
	case errors.Is(err, services.ErrAuthPasswordTooLong):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "password too long")
	case errors.Is(err, services.ErrAuthPasswordTooCommon):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "password too common")
	case errors.Is(err, services.ErrAuthWeakPassword):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "weak password")
	case errors.Is(err, services.ErrAuthEmailExists):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid input")
	case errors.Is(err, services.ErrAuthRegisterInvalid):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid input")
	case errors.Is(err, services.ErrRegistrationSeedSymptoms):
		return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to seed symptoms")
	case errors.Is(err, services.ErrRegistrationPickup):
		return registerPickupCookieErrorSpec()
	// services.ErrAuthRegisterFailed and an unrecognized error share the
	// default: registration reports one internal outcome, and narrowing it
	// further would tell an unauthenticated caller where the flow stopped.
	default:
		return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to create account")
	}
}

func mapAuthLoginError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrAuthLoginRateLimited):
		return authFormErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "too many login attempts")
	case errors.Is(err, services.ErrAuthUnsupportedRole):
		return authWebSignInUnavailableErrorSpec()
	case errors.Is(err, services.ErrLoginResetTokenIssue):
		return authResetTokenCreateErrorSpec()
	case errors.Is(err, services.ErrAuthSecondFactorUnavailable):
		return authSecondFactorUnavailableErrorSpec()
	// services.ErrAuthInvalidCreds and an unrecognized error share the default
	// deliberately: any login failure the arms above did not name answers as
	// "invalid credentials", so no login response reveals account existence or
	// which factor failed.
	default:
		return authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "invalid credentials")
	}
}

// mapAuthOIDCError narrows only the outcomes the owner can act on; the
// callback-invalid and authentication-failed sentinels share the default with
// an unrecognized error, so provider state never leaks through error
// granularity.
func mapAuthOIDCError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrOIDCDisabled), errors.Is(err, services.ErrOIDCUnavailable):
		return authOIDCUnavailableErrorSpec()
	case errors.Is(err, services.ErrOIDCAccountUnavailable):
		return authOIDCAccountUnavailableErrorSpec()
	case errors.Is(err, services.ErrAuthSecondFactorUnavailable):
		return authSecondFactorUnavailableErrorSpec()
	case errors.Is(err, services.ErrOIDCIdentityResolveFailed), errors.Is(err, services.ErrOIDCLinkFailed), errors.Is(err, services.ErrOIDCProvisionFailed):
		return authOIDCUnavailableErrorSpec()
	default:
		return authOIDCAuthenticationFailedErrorSpec()
	}
}

func authLocalSignInDisabledErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "local sign-in unavailable")
}

func authLocalRecoveryDisabledErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "local recovery unavailable")
}

func authWebSignInUnavailableErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "web sign-in unavailable")
}

func mapPasswordRecoveryStartError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrPasswordRecoveryRateLimited):
		return authFormErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "too many recovery attempts")
	case errors.Is(err, services.ErrPasswordRecoveryInputInvalid):
		return authInvalidInputErrorSpec()
	case errors.Is(err, services.ErrPasswordRecoveryCodeInvalid):
		return authValidationErrorSpec("invalid recovery code")
	default:
		return authResetTokenCreateErrorSpec()
	}
}

// mapRecoveryCodeDeliveryError maps a delivery that could not be sealed. The
// rotation it belonged to was rolled back, so the refusal names what failed
// and nothing was spent: the reveal, a role the web surface does not serve,
// or the session itself.
func mapRecoveryCodeDeliveryError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, errRecoveryCodeRevealSeal):
		return authRecoveryCodePersistErrorSpec()
	case errors.Is(err, services.ErrAuthUnsupportedRole):
		return authWebSignInUnavailableErrorSpec()
	default:
		return authSessionCreateErrorSpec()
	}
}

func mapPasswordResetCompleteError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrAuthPasswordMismatch):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "password mismatch")
	case errors.Is(err, services.ErrAuthPasswordTooLong):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "password too long")
	case errors.Is(err, services.ErrAuthPasswordTooCommon):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "password too common")
	case errors.Is(err, services.ErrAuthWeakPassword):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "weak password")
	case errors.Is(err, services.ErrAuthPasswordUnchanged):
		return authFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "new password must differ")
	case errors.Is(err, services.ErrAuthResetInvalid):
		return authInvalidInputErrorSpec()
	case errors.Is(err, services.ErrInvalidResetToken):
		return invalidResetTokenErrorSpec()
	case errors.Is(err, services.ErrResetTokenAlreadyConsumed):
		// A concurrent redeem of the same token won the compare-and-swap, so the
		// token is spent: the loser gets the answer a replay after the win gets,
		// and the caller clears the sealed reset cookie on this key.
		return invalidResetTokenErrorSpec()
	default:
		return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to reset password")
	}
}

func authSessionCreateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to create session")
}

// authIdentityChangeAppliedSignInAgainErrorSpec answers a link or unlink whose
// AuthSessionVersion bump already committed but whose session could not be
// carried forward — a revocation raced the post-commit reload, or the re-mint
// itself failed. Unlike authSessionCreateErrorSpec, this tells the owner the
// change went through rather than leaving them to guess whether anything
// happened: "failed to create session" describes a write that never landed,
// which is false here. 401 rather than 500: the session the request came with
// is over, so the correct next step is signing in again, not retrying a
// request that already succeeded.
func authIdentityChangeAppliedSignInAgainErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "identity change applied sign in again")
}

// totpEnabledSignInAgainErrorSpec answers a TOTP enrollment whose EnableTOTP
// write (the encrypted secret and the AuthSessionVersion bump) already
// committed but whose session could not be re-issued afterward. Same
// reasoning as authIdentityChangeAppliedSignInAgainErrorSpec above: the
// enrollment went through, so "failed to create session" would be false, and
// 401 says the right next step is signing in again, since the caller has
// already cleared the cookie. Built with authFormErrorSpec rather than
// settingsFormErrorSpec, matching totpInvalidCodeErrorSpec and its siblings on
// the same VerifyTOTP2FAEnrollment route.
func totpEnabledSignInAgainErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "two factor enabled sign in again")
}

// totpDisabledSignInAgainErrorSpec is totpEnabledSignInAgainErrorSpec's
// counterpart for DisableTOTP2FA: the disable already committed, only the
// follow-up re-issue failed.
func totpDisabledSignInAgainErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "two factor disabled sign in again")
}

func authSessionRevokeErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to revoke session")
}

func tooManyLogoutAttemptsErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "too many logout attempts")
}

func authResetTokenCreateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to create reset token")
}

func authRecoveryCodePersistErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to persist recovery code")
}

func registerPickupCookieErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to issue register pickup")
}

func authOIDCUnavailableErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusServiceUnavailable, APIErrorCategoryInternal, "sso temporarily unavailable")
}

func authOIDCAuthenticationFailedErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "sso authentication failed")
}

// authOIDCAccountUnavailableErrorSpec is also the reply to
// ErrOIDCLinkRequiresConfirmation: an unlinked identity gets one answer
// whether or not a local account holds its email (WEB-360).
func authOIDCAccountUnavailableErrorSpec() APIErrorSpec {
	return authFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "sso sign-in unavailable")
}
