package api

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func buildLoginPageData(messages map[string]string, flash FlashPayload, needsSetup bool, registrationOpen bool, oidcEnabled bool, localPublicAuthEnabled bool) fiber.Map {
	errorSource := services.ResolveAuthErrorSource(flash.AuthError)
	errorKey := services.AuthErrorTranslationKey(errorSource)
	return fiber.Map{
		"Title":                  localizedPageTitle(messages, "meta.title.login", "Ovumcy | Login"),
		"ErrorKey":               errorKey,
		"InvalidFields":          services.InvalidAuthFields(errorKey),
		"Email":                  services.ResolveAuthPageEmail(flash.AuthEmail),
		"IsFirstLaunch":          needsSetup,
		"RegistrationOpen":       registrationOpen,
		"OIDCEnabled":            oidcEnabled,
		"LocalPublicAuthEnabled": localPublicAuthEnabled,
	}
}

func buildRegisterPageData(messages map[string]string, flash FlashPayload, needsSetup bool, registrationOpen bool) fiber.Map {
	errorSource := services.ResolveAuthErrorSource(flash.AuthError)
	if !registrationOpen && errorSource == "" {
		errorSource = "registration disabled"
	}
	errorKey := services.AuthErrorTranslationKey(errorSource)
	return fiber.Map{
		"Title":            localizedPageTitle(messages, "meta.title.register", "Ovumcy | Sign Up"),
		"ErrorKey":         errorKey,
		"InvalidFields":    services.InvalidAuthFields(errorKey),
		"Email":            services.ResolveAuthPageEmail(flash.AuthEmail),
		"IsFirstLaunch":    needsSetup,
		"RegistrationOpen": registrationOpen,
	}
}

func buildForgotPasswordPageData(messages map[string]string, flash FlashPayload) fiber.Map {
	errorSource := services.ResolveAuthErrorSource(flash.AuthError)
	email := services.ResolveAuthPageEmail(flash.ForgotEmail)
	showRecoveryCodeStep := email != ""
	if !showRecoveryCodeStep {
		email = services.ResolveAuthPageEmail(flash.AuthEmail)
	}
	errorKey := services.AuthErrorTranslationKey(errorSource)
	return fiber.Map{
		"Title":                localizedPageTitle(messages, "meta.title.forgot_password", "Ovumcy | Recovery code sign-in"),
		"ErrorKey":             errorKey,
		"InvalidFields":        services.InvalidAuthFields(errorKey),
		"Email":                email,
		"ShowRecoveryCodeStep": showRecoveryCodeStep,
	}
}

func (handler *Handler) buildResetPasswordPageData(c fiber.Ctx, messages map[string]string, flash FlashPayload) fiber.Map {
	token := handler.readResetPasswordCookie(c)
	invalidToken := false
	forcedReset := false
	if token != "" {
		// A single parse decides both the copy this page shows and whether the
		// token is even worth showing a form for — the SIGNED purpose, not the
		// cookie bool the display used to trust (PRIV-4). Any purpose other
		// than recovery renders the forced-reset copy; an unparsable token is
		// invalid regardless of what it claims to be.
		claims, err := handler.authService.ParsePasswordResetGrant(handler.secretKey, token, time.Now())
		if err != nil {
			invalidToken = true
			handler.clearResetPasswordCookie(c)
		} else {
			forcedReset = claims.Purpose != services.PasswordResetTokenPurposeRecovery
		}
	}

	errorSource := services.ResolveAuthErrorSource(flash.AuthError)
	errorKey := services.AuthErrorTranslationKey(errorSource)
	return fiber.Map{
		"Title":         localizedPageTitle(messages, "meta.title.reset_password", "Ovumcy | Reset Password"),
		"InvalidToken":  invalidToken,
		"ForcedReset":   forcedReset,
		"ErrorKey":      errorKey,
		"InvalidFields": services.InvalidAuthFields(errorKey),
	}
}
