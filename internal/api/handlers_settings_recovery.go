package api

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) RegenerateRecoveryCode(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, "auth.recovery_code_regenerate", spec)
		return handler.respondMappedError(c, spec)
	}
	// Refused on the instance's mode before the password is read: the mode is
	// instance-wide, so the answer names nothing about this account, and the
	// re-auth budget is not spent on a route that cannot succeed (WEB-340).
	localSignInEnabled := handler.localPublicAuthEnabled()
	if !localSignInEnabled {
		spec := mapRecoveryCodeRegenerationError(services.ErrRecoveryCodeUnredeemable)
		handler.logSecurityError(c, "auth.recovery_code_regenerate", spec)
		return handler.respondMappedError(c, spec)
	}
	// WEB-54: no early `!user.LocalAuthEnabled` exit here — that used to answer
	// an OIDC-only account with a distinct 403 "local password required"
	// before ever reading the submitted password, which was a faster and
	// differently-shaped oracle than the one closed everywhere else this
	// account state is refused. validateSettingsActionPassword now carries
	// this account exactly like every other password-gated settings action:
	// budgeted, equalized-timing, and answered with the same 401 "invalid
	// password" a wrong password gets. Regression:
	// TestSettingsReauthMergesNoLocalPasswordIntoInvalidPassword.
	reauth, spec, cause, valid := handler.validateSettingsActionPassword(c)
	if !valid {
		handler.logSecurityError(c, "auth.recovery_code_regenerate", spec, cause)
		return handler.respondRecoveryRefusal(c, user, spec)
	}

	// With 2FA on, a new recovery code also takes the second factor: the
	// recovery code turns 2FA off, so minting one from the password alone would
	// strip the factor with the password alone. The code draws the sign-in
	// "totp" budget like the disable's; the current recovery code is accepted
	// and is replaced by the rotation below.
	secondFactorAttempt := services.ReauthAttempt{ClientKey: requestClientKey(c), UserID: user.ID, Now: time.Now()}
	if user.TOTPEnabled {
		input := secondFactorCodeInput{}
		if err := bindRequestBody(c, &input); err != nil {
			return handler.respondRecoveryRefusal(c, user, recoveryCodeSecondFactorErrorSpec(services.ErrTOTPDisableCodeMalformed))
		}
		if _, err := handler.totpService.VerifySecondFactor(c.Context(), handler.secretKey, secondFactorAttempt, *user, strings.TrimSpace(input.Code)); err != nil {
			spec := recoveryCodeSecondFactorErrorSpec(err)
			if !errors.Is(err, services.ErrTOTPDisableCodeMalformed) {
				handler.logSecurityError(c, "auth.recovery_code_regenerate", spec)
			}
			return handler.respondRecoveryRefusal(c, user, spec)
		}
	}

	// The rotation revokes every session, this one included, so the device is
	// re-issued one at the version the write stored. That session and the
	// code's reveal are sealed before the write commits: if either cannot be,
	// the rotation rolls back and the owner keeps the code she has and the
	// session she is using (WEB-58).
	//
	// The re-issue carries the owner's remember-me choice, like every other
	// posture change. This one mints directly instead of through
	// refreshCurrentSession — it owns its own error scope — so the choice has to
	// be read here too, or this becomes the one screen that quietly un-remembers
	// a device.
	deliver, delivery := handler.newRecoveryCodeDelivery(sessionWasRemembered(c), settingsContinuePath, recoveryCodeSurfaceDedicated)
	_, err := handler.authService.RegenerateRecoveryCode(delivery.registering(c.Context()), user, localSignInEnabled, deliver)
	if delivery.failure != nil {
		spec := mapRecoveryCodeDeliveryError(delivery.failure)
		handler.logSecurityError(c, "auth.recovery_code_regenerate", spec)
		return handler.respondRecoveryRefusal(c, user, spec)
	}
	if errors.Is(err, services.ErrAuthSessionVersionChanged) {
		return handler.respondSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, "auth.recovery_code_regenerate", "recovery_code_regenerate"))
	}
	if err != nil {
		spec := mapRecoveryCodeRegenerationError(err)
		handler.logSecurityError(c, "auth.recovery_code_regenerate", spec)
		return handler.respondRecoveryRefusal(c, user, spec)
	}
	// The rotation committed and its delivery was sealed: only now does the
	// correct password clear settings.reauth. A rotation that rolled back, for
	// whatever reason, leaves the count where it was.
	reauth.resetBudget()
	if user.TOTPEnabled {
		handler.totpService.ResetSecondFactorAttempts(handler.secretKey, secondFactorAttempt)
	}

	handler.writeAuthCookie(c, user, delivery.session)
	handler.writeSealed(c, delivery.reveal)
	handler.logSecurityEvent(c, "auth.recovery_code_regenerate", "success")
	return respondRecoveryCodeNextStep(c, fiber.StatusOK, delivery.nextPath)
}

// respondRecoveryRefusal answers a refused regeneration. An htmx caller gets the
// recovery block rebuilt from a read, with the refusal in the island beside the
// form and the password field emptied, invalid and focused: the shared settings
// error transport would answer 200 with a bare status fragment, and the form
// targets the whole block. A refusal that carries no settings copy (an
// internal fault) keeps the shared transport, as do JSON and plain-form
// callers; the plain form is flashed and sent back to this block's anchor.
func (handler *Handler) respondRecoveryRefusal(c fiber.Ctx, user *models.User, spec APIErrorSpec) error {
	if !isHTMX(c) || spec.Target != APIErrorTargetSettingsForm {
		return handler.respondMappedError(c, spec)
	}
	fresh, err := handler.authService.FindByID(c.Context(), user.ID)
	if err != nil {
		return handler.respondMappedError(c, settingsLoadErrorSpec())
	}
	c.Status(fiber.StatusOK)
	return handler.renderPartial(c, "settings_recovery_code_section", fiber.Map{
		"CurrentUser":            &fresh,
		"LocalPublicAuthEnabled": handler.localPublicAuthEnabled(),
		"RecoveryErrorKey":       recoveryErrorMessageKey(spec.Key),
	})
}

// flashTargetRecoveryCode marks a settings flash error as the recovery block's
// own: the page load renders it in that block's island, not the page banner.
const flashTargetRecoveryCode = "recovery_code"

// recoveryErrorMessageKey resolves a refusal's spec key to the translation key
// the recovery island renders. A spec key with no mapping would otherwise reach
// the page as a raw English phrase; it gets the generic localized error instead.
func recoveryErrorMessageKey(specKey string) string {
	if key := services.AuthErrorTranslationKey(specKey); key != "" {
		return key
	}
	return "common.error.internal_error"
}

// settingsContinuePath is where a reveal minted from the settings page sends
// the owner once she has saved the code.
func settingsContinuePath(*models.User) string {
	return "/settings"
}
