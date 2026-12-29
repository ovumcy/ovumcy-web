package api

import (
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) Register(c fiber.Ctx) error {
	if !handler.localPublicAuthEnabled() {
		spec := authLocalSignInDisabledErrorSpec()
		handler.logSecurityError(c, "auth.register", spec)
		if acceptsJSON(c) || isHTMX(c) {
			return handler.respondMappedError(c, spec)
		}
		handler.setFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
	credentials, err := parseCredentials(c)
	if err != nil {
		spec := authInvalidInputErrorSpec()
		handler.logSecurityError(c, "auth.register", spec)
		return handler.respondMappedError(c, spec)
	}
	handler.noteAuditAccount(c, credentials.Email)
	if !services.ParseBoolLike(credentials.Consent) {
		spec := authConsentRequiredErrorSpec()
		handler.logSecurityError(c, "auth.register", spec)
		return handler.respondMappedError(c, spec)
	}

	// Cookie-less register: do not issue ovumcy_auth or ovumcy_recovery_code
	// directly. Instead, build a sealed pickup cookie whose ciphertext shape
	// is identical for new-email success and duplicate-email collision, and
	// redirect to GET /register/welcome. That endpoint dispatches to either
	// the inline recovery surface (real pickup) or /login (decoy / expired).
	// See SECURITY.md "Register enumeration" for the residual two-step oracle.
	now := time.Now().In(handler.location)
	nonce, err := generatePickupNonce()
	if err != nil {
		// codecov:ignore:start -- defensive: crypto/rand failure, which a test cannot induce
		spec := registerPickupCookieErrorSpec()
		handler.logSecurityError(c, "auth.register", spec)
		return handler.respondMappedError(c, spec)
		// codecov:ignore:end
	}
	user, recoveryCode, err := handler.registrationService.RegisterOwnerAccount(
		c.Context(),
		credentials.Email,
		credentials.Password,
		credentials.ConfirmPassword,
		credentials.SetupCode,
		now,
		handler.onboardingAccountLanguage(c),
		models.RegisterPickupToken{Nonce: nonce, ExpiresAt: now.Add(registerPickupCookieTTL)},
	)
	if err != nil {
		if errors.Is(err, services.ErrAuthEmailExists) {
			handler.logSecurityEvent(c, "auth.register", "duplicate_silenced")
			return handler.respondRegisterPickup(c, registerPickupOutcomeDecoy(now))
		}
		spec := mapAuthRegisterError(err)
		handler.logSecurityError(c, "auth.register", spec)
		return handler.respondMappedError(c, spec)
	}

	handler.logSecurityEvent(c, "auth.register", "success")
	return handler.respondRegisterPickup(c, registerPickupOutcomeReal(now, nonce, recoveryCode, user.AuthSessionVersion))
}

func (handler *Handler) Login(c fiber.Ctx) error {
	if !handler.localPublicAuthEnabled() {
		spec := authLocalSignInDisabledErrorSpec()
		handler.logSecurityError(c, "auth.login", spec)
		if acceptsJSON(c) || isHTMX(c) {
			return handler.respondMappedError(c, spec)
		}
		handler.setFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}
	credentials, err := parseCredentials(c)
	if err != nil {
		spec := authInvalidInputErrorSpec()
		handler.logSecurityError(c, "auth.login", spec)
		return handler.respondMappedError(c, spec)
	}
	handler.noteAuditAccount(c, credentials.Email)
	clientKey := requestClientKey(c)
	result, err := handler.loginService.Authenticate(
		c.Context(),
		handler.secretKey,
		clientKey,
		credentials.Email,
		credentials.Password,
		resetTokenTTL,
		time.Now(),
	)
	if err != nil {
		spec := mapAuthLoginError(err)
		handler.logSecurityError(c, "auth.login", spec)
		return handler.respondMappedError(c, spec)
	}

	// Each arm below forgives the client's failures only once the cookie that
	// carries the sign-in onward has been issued: a correct password whose
	// sign-in could not continue keeps the count it found.
	//
	// A forced reset of a TOTP account mints no reset token on the password:
	// the second-factor challenge does (VerifyTOTPLogin → completeForcedReset),
	// and the session only comes at the redeem after it.
	if result.RequiresPasswordReset && result.RequiresTOTP {
		// codecov:ignore:start -- defensive: sealing fails only on a broken process secret or epoch, which NewHandler refuses
		if err := handler.setForcedLocalResetPendingCookie(c, result.User.ID, result.User.AuthSessionVersion); err != nil {
			spec := authSessionCreateErrorSpec()
			handler.logSecurityError(c, "auth.login", spec)
			return handler.respondMappedError(c, spec)
		}
		// codecov:ignore:end
		handler.loginService.ResetAttempts(clientKey)
		handler.logSecurityEvent(c, "auth.login", "totp_required", securityEventField("cause", result.ResetCause))
		if acceptsJSON(c) {
			return c.Status(fiber.StatusOK).JSON(fiber.Map{"requires_totp": true})
		}
		return redirectToPath(c, "/auth/2fa")
	}
	if result.RequiresPasswordReset {
		if err := handler.setResetPasswordCookie(c, result.ResetToken); err != nil {
			spec := authResetTokenCreateErrorSpec()
			handler.logSecurityError(c, "auth.login", spec)
			return handler.respondMappedError(c, spec)
		}
		handler.loginService.ResetAttempts(clientKey)
		handler.logSecurityEvent(c, "auth.login", "reset_required", securityEventField("cause", result.ResetCause))
		if acceptsJSON(c) {
			return handler.respondMappedError(c, passwordChangeRequiredErrorSpec())
		}
		return redirectToPath(c, "/reset-password")
	}

	if result.RequiresTOTP {
		if err := handler.setTOTPPendingCookie(c, result.User.ID, result.User.AuthSessionVersion, credentials.RememberMe, ""); err != nil {
			spec := authSessionCreateErrorSpec()
			handler.logSecurityError(c, "auth.login", spec)
			return handler.respondMappedError(c, spec)
		}
		handler.loginService.ResetAttempts(clientKey)
		handler.logSecurityEvent(c, "auth.login", "totp_required")
		if acceptsJSON(c) {
			return c.Status(fiber.StatusOK).JSON(fiber.Map{"requires_totp": true})
		}
		return redirectToPath(c, "/auth/2fa")
	}

	user := result.User
	if _, err := handler.setAuthCookie(c, &user, credentials.RememberMe); err != nil {
		spec := authSessionCreateErrorSpec()
		if errors.Is(err, services.ErrAuthUnsupportedRole) {
			spec = authWebSignInUnavailableErrorSpec()
		}
		handler.logSecurityError(c, "auth.login", spec)
		return handler.respondMappedError(c, spec)
	}
	handler.clearOIDCLogoutBridgeCookie(c)

	handler.loginService.ResetAttempts(clientKey)
	handler.logSecurityEvent(
		c,
		"auth.login",
		"success",
		securityEventField("remember_me", strconv.FormatBool(credentials.RememberMe)),
	)
	return redirectOrJSON(c, services.PostLoginRedirectPath(&user))
}

// respondSignOutOfReplacedSession answers a sign-out that ended nothing. No
// cookie rides on it: the browser may already hold the newer session, which the
// next press signs out. A browser gets a page and not a redirect, because a
// navigation started now could still carry the old cookie.
func (handler *Handler) respondSignOutOfReplacedSession(c fiber.Ctx, spec APIErrorSpec) error {
	if acceptsJSON(c) || isHTMX(c) || !acceptsHTMLPage(c) {
		return handler.respondMappedError(c, spec)
	}
	handler.ensureRequestMessages(c)
	return handler.sendPageFormRefusalPage(c, spec, "/settings")
}

func (handler *Handler) Logout(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		spec := unauthorizedErrorSpec()
		handler.logSecurityError(c, "auth.logout", spec)
		return handler.respondMappedError(c, spec)
	}
	sessionClaims, hasSession := currentAuthSession(c)
	var idle []SecurityEventField
	if hasSession && sessionClaims != nil && sessionClaims.PastIdleLimit {
		idle = []SecurityEventField{securityEventField("idle", "true")}
	}
	// Before the revoke: a page of another account ends nothing here.
	if handler.signOutNamesAnotherAccount(c) {
		spec := signOutOtherAccountErrorSpec()
		handler.logSecurityError(c, "auth.logout", spec, idle...)
		return handler.respondSignOutOfAnotherAccount(c, spec)
	}
	// The revoke comes first and the budget check second: a sign-out the owner
	// asked for must end the session even when the budget is spent, or an
	// exhausted budget would keep a session alive on a device the owner is
	// leaving. What the refusal below still withholds is the provider sign-out
	// bridge and the success answer — the cookies are already gone.
	// A refused revoke — a storage error, or a restore fence that cannot record
	// it (WEB-464) — keeps the cookies: clearing them would sign this browser out
	// while the session itself stays valid everywhere else, and leave the owner
	// no session to retry the sign-out from. A browser is still signed in, so
	// it lands on settings with a retry banner rather than on a JSON body.
	// ErrAuthSessionVersionChanged ended nothing either: this session was replaced
	// or ended while the request was in flight. It does not say which, and a
	// replacement made from another tab is live in this very browser, so the
	// answer claims no sign-out (respondSignOutOfReplacedSession).
	err := handler.authService.RevokeAuthSessions(c.Context(), user.ID)
	if errors.Is(err, services.ErrAuthSessionVersionChanged) {
		spec := settingsSessionChangedErrorSpec()
		handler.logSecurityError(c, "auth.logout", spec, idle...)
		return handler.respondSignOutOfReplacedSession(c, spec)
	}
	if err != nil {
		spec := authSessionRevokeErrorSpec()
		handler.logSecurityError(c, "auth.logout", spec, idle...)
		if acceptsJSON(c) || isHTMX(c) {
			return handler.respondMappedError(c, spec)
		}
		return handler.redirectSettingsRefusal(c, settingsSessionFaultErrorSpec())
	}
	handler.clearSessionEndCookies(c)
	// "cache" only: "storage" would also wipe the theme and cycle-view
	// preferences, and "cookies" the language cookie a signed-out page needs.
	c.Set(headerClearSiteData, clearSiteDataCache)
	// The session has ended by this line on every branch below, so the audit
	// record of it is written here rather than on the success answer alone: a
	// refused sign-out still terminated a session and must not read as a bare 429.
	handler.logSecurityEvent(c, "auth.logout", "success", idle...)
	if handler.authService.CheckAndRecordLogoutAttempt(
		handler.secretKey,
		requestClientKey(c),
		services.LogoutAttemptIdentity(user.ID),
		time.Now(),
	) {
		spec := tooManyLogoutAttemptsErrorSpec()
		handler.logSecurityError(c, "auth.logout", spec)
		if acceptsJSON(c) || isHTMX(c) {
			return handler.respondMappedError(c, spec)
		}
		// The session is already gone, so a browser lands where a signed-out
		// browser belongs, with the refusal as a flash, not on a JSON body.
		handler.setFlashCookie(c, FlashPayload{AuthError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	logoutTransportPath := ""
	if hasSession && sessionClaims != nil {
		logoutState, found, err := handler.oidcLogoutStateSvc.Load(c.Context(), sessionClaims.SessionID, sessionClaims.UserID, time.Now())
		if err != nil {
			handler.logSecurityEvent(c, "auth.logout", "provider_logout_state_unavailable")
		} else if found && !handler.providerLogoutConfigured() {
			// The row was written under a configuration that asked for a
			// provider sign-out; the one in force now does not. It carries the
			// per-session material for a hop this instance no longer makes, so
			// the sign-out completes locally and the row goes with the session
			// rather than waiting out its days-long TTL.
			_ = handler.oidcLogoutStateSvc.Delete(c.Context(), sessionClaims.SessionID, sessionClaims.UserID)
			handler.logSecurityEvent(c, "auth.logout", "provider_logout_state_discarded")
		} else if found && validOIDCLogoutState(logoutState, handler.oidcIssuerURL()) {
			if err := handler.setOIDCLogoutBridgeCookie(c, sessionClaims.SessionID, sessionClaims.UserID, time.Now()); err == nil {
				logoutTransportPath = oidcLogoutBridgePath
			}
		}
	}
	if logoutTransportPath != "" {
		if isHTMX(c) {
			c.Set("HX-Redirect", logoutTransportPath)
			return c.SendStatus(fiber.StatusOK)
		}
		if acceptsJSON(c) {
			return c.JSON(fiber.Map{"ok": true, "redirect": logoutTransportPath})
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To(logoutTransportPath)
	}
	if isHTMX(c) {
		c.Set("HX-Redirect", "/login")
		return c.SendStatus(fiber.StatusOK)
	}
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
}
