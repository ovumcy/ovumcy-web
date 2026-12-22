package api

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"html/template"
	"image/png"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const totpIssuer = "Ovumcy"

// ShowTOTPSetupPage renders the TOTP enrollment or management page.
// If TOTP is already enabled it shows the management view (status + disable button).
// If not enabled it generates a new key, stores the raw secret in a short-lived
// sealed cookie, and renders the QR code + manual secret.
func (handler *Handler) ShowTOTPSetupPage(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	messages := currentMessages(c)
	data := fiber.Map{
		"Title":       brandedPageTitle(messages, "settings.2fa.title", "Ovumcy | Two-Factor Authentication"),
		"CurrentUser": user,
		"TOTPEnabled": user.TOTPEnabled,
		// Both 2FA writes re-authenticate against the account's own password
		// (VerifyReauthPassword), so an account without one — SSO-provisioned,
		// local password not yet set — cannot complete either form; it is
		// offered the local-password setup instead. No enrollment seed is
		// minted for a form that cannot succeed.
		"LocalPasswordRequired": !user.LocalAuthEnabled,
	}

	if handler.totpSetupRequired(user) {
		data["TOTPRequired"] = true
		data["HideNavigation"] = true
		data["LocalPublicAuthEnabled"] = handler.localPublicAuthEnabled()
	}
	if handler.requireTOTP {
		// Under the requirement every refusal and confirmation flashed for
		// /settings ends up here: that page is closed until setup is done.
		flash := handler.popFlashCookie(c)
		if status := services.ResolveSettingsStatus(flash.SettingsSuccess); status != "" {
			data["SuccessKey"] = services.SettingsStatusTranslationKey(status)
		} else {
			data["ErrorKey"] = services.AuthErrorTranslationKey(services.ResolveSettingsErrorSource(flash.SettingsError))
		}
	}

	if user.TOTPEnabled || !user.LocalAuthEnabled {
		return handler.render(c, "settings_2fa", data)
	}

	// SameSite=Lax sends the session along with a link followed from another
	// site, so without this any site could replace the key an owner has just
	// scanned. The pending setup stays; starting over is a click on this page.
	// "none" passes the shared check as a typed URL, but a link opened from a
	// mail or chat application states the same, so it does not start over either.
	reason, firstParty := firstPartyRequestRefusal(c)
	if firstParty && strings.EqualFold(strings.TrimSpace(c.Get(headerSecFetchSite)), secFetchSiteNone) {
		reason, firstParty = "no_initiator", false
	}
	if !firstParty {
		if _, err := handler.parseTOTPSetupCookie(c, user.ID); err == nil {
			handler.logSecurityEvent(c, "settings.2fa.setup", "denied", securityEventField("reason", reason))
			data["TOTPSetupPending"] = true
			return handler.render(c, "settings_2fa", data)
		}
	}

	key, err := handler.totpService.GenerateSetupKey(totpIssuer, user.Email)
	if err != nil {
		handler.logSecurityEvent(c, "settings.2fa.setup", "keygen_failed")
		return handler.respondMappedError(c, settingsLoadErrorSpec())
	}

	// Generate QR code PNG and encode as base64 data URL.
	img, err := key.Image(200, 200)
	if err != nil {
		handler.logSecurityEvent(c, "settings.2fa.setup", "qr_failed")
		return handler.respondMappedError(c, settingsLoadErrorSpec())
	}
	var qrBuf bytes.Buffer
	if err := png.Encode(&qrBuf, img); err != nil {
		handler.logSecurityEvent(c, "settings.2fa.setup", "qr_encode_failed")
		return handler.respondMappedError(c, settingsLoadErrorSpec())
	}
	qrDataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(qrBuf.Bytes())

	// Persist the raw secret in a short-lived sealed cookie so it survives the
	// form submission without touching the database before the user confirms.
	setupID := rand.Text()
	if err := handler.setTOTPSetupCookie(c, user.ID, key.Secret(), setupID); err != nil {
		handler.logSecurityEvent(c, "settings.2fa.setup", "cookie_failed")
		return handler.respondMappedError(c, settingsLoadErrorSpec())
	}

	data["TOTPSetupID"] = setupID
	data["QRDataURL"] = template.URL(qrDataURL) // #nosec G203 -- server-built data: URI from a server-rendered PNG, no user input
	data["TOTPSecret"] = groupTOTPSecret(key.Secret())
	return handler.render(c, "settings_2fa", data)
}

// groupTOTPSecret spaces the base32 seed into groups of four for transcription;
// authenticators ignore the whitespace when the key is typed or pasted.
func groupTOTPSecret(secret string) string {
	var grouped strings.Builder
	for index, character := range secret {
		if index > 0 && index%4 == 0 {
			grouped.WriteByte(' ')
		}
		grouped.WriteRune(character)
	}
	return grouped.String()
}

// VerifyTOTP2FAEnrollment confirms TOTP enrollment by validating the user-supplied
// code against the secret held in the setup cookie, then persists the encrypted
// secret and marks TOTP as enabled.
func (handler *Handler) VerifyTOTP2FAEnrollment(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.respondMappedError(c, unauthorizedErrorSpec())
	}

	reauth, spec, cause, valid := handler.validateSettingsActionPassword(c)
	if !valid {
		handler.logSecurityError(c, "settings.2fa.verify", spec, cause)
		return handler.respondMappedError(c, spec)
	}

	// The pending secret is only enrollable by the account it was generated for.
	// A cookie that names a different account, or none, is refused — as is one
	// that cannot be opened, parsed, or has expired — and the reader clears it on
	// every one of those branches, so it cannot be replayed onto this session on
	// a retry. All of them map to the same answer: the response must not tell an
	// attacker whether the enrollment expired or was minted for someone else.
	//
	// An account that already has the factor is refused whatever the cookie
	// holds: a setup cookie minted while 2FA was off would otherwise replace
	// the enrolled secret with the password alone, which turning 2FA off no
	// longer allows. A second Enable from a stale tab lands here too, and
	// "your login session expired" would be false for it. This says it only
	// to the authenticated owner about her own account, after her password
	// verified, and verifies nothing that was not verified before.
	if user.TOTPEnabled {
		handler.clearTOTPSetupCookie(c)
		return handler.respondMappedError(c, totpAlreadyEnabledErrorSpec())
	}
	pending, err := handler.parseTOTPSetupCookie(c, user.ID)
	if err != nil {
		return handler.respondMappedError(c, totpSessionExpiredErrorSpec())
	}

	// A body the binder rejected is answered as an invalid code, like a missing
	// one, and its code is never used: a decoder may have filled the field
	// before it stopped, and a code taken from half a body is not one the
	// client sent.
	input := totpEnrollmentInput{}
	if err := bindRequestBody(c, &input); err != nil {
		return handler.respondMappedError(c, totpInvalidCodeErrorSpec())
	}
	// Every visit to the setup page replaces the pending secret, and under
	// REQUIRE_TOTP every closed page leads there, so a second tab is enough to
	// strand the first. Its codes cannot verify and are not guesses at the
	// current secret: refused before the budget, uncounted, or five of them
	// would lock a held account out of setup. The cookie stays, because it
	// belongs to the newer page.
	if input.SetupID != "" && input.SetupID != pending.SetupID {
		handler.logSecurityError(c, "settings.2fa.verify", totpSetupReplacedErrorSpec())
		return handler.respondMappedError(c, totpSetupReplacedErrorSpec())
	}
	rawSecret := pending.RawSecret
	// A missing or wrong-length code is the caller's own input, refused before
	// any budget is read and uncounted, like the disable route's blank password.
	code := strings.TrimSpace(input.Code)
	if len(code) != 6 {
		return handler.respondMappedError(c, totpInvalidCodeErrorSpec())
	}

	// The code draws totp.enroll, its own budget: the password above drew
	// settings.reauth, which books only a wrong password. An exhausted budget
	// refuses before the code is checked, the correct code included. A code
	// that verifies yields the step it matched, which EnableTOTP records as
	// consumed, so this code cannot also pass the next sign-in challenge.
	attempt := services.ReauthAttempt{ClientKey: requestClientKey(c), UserID: user.ID, Now: handler.clockNow()}
	enrollBudget := handler.totpService.EnrollCodeBudget(handler.secretKey)
	enrollmentStep, err := handler.totpService.VerifyEnrollmentCode(enrollBudget, attempt, rawSecret, code)
	if err != nil {
		if errors.Is(err, services.ErrTOTPEnrollRateLimited) {
			spec := totpEnrollRateLimitedErrorSpec()
			handler.logSecurityError(c, "settings.2fa.verify", spec)
			return handler.respondMappedError(c, spec)
		}
		handler.logSecurityError(c, "settings.2fa.verify", totpInvalidCodeErrorSpec())
		return handler.respondMappedError(c, totpInvalidCodeErrorSpec())
	}

	if err := handler.totpService.EnableTOTP(c.Context(), user.ID, user.AuthSessionVersion, rawSecret, enrollmentStep); err != nil {
		if errors.Is(err, services.ErrAuthSessionVersionChanged) {
			// Nothing was enrolled and this session is revoked: the seed goes
			// with it, and a fresh sign-in starts a fresh enrollment.
			handler.clearTOTPSetupCookie(c)
			return handler.respondSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, "settings.2fa.verify", "totp_enable"))
		}
		// codecov:ignore:start -- defensive: VerifyEnrollmentCode's success path always yields a positive step
		if errors.Is(err, services.ErrTOTPEnrollmentStepMissing) {
			handler.logSecurityEvent(c, "settings.2fa.verify", "enrollment_step_missing")
			return handler.respondMappedError(c, totpInternalErrorSpec())
			// codecov:ignore:end
		}
		handler.logSecurityError(c, "settings.2fa.verify", totpInternalErrorSpec())
		return handler.respondMappedError(c, totpInternalErrorSpec())
	}
	// Only an enrollment that committed clears settings.reauth and totp.enroll: a
	// correct password or code whose enrollment was refused (an expired seed, a
	// wrong code, a revocation mid-request) proved nothing lasting.
	reauth.resetBudget()
	enrollBudget.Reset(attempt)

	// EnableTOTP atomically bumped auth_session_version on the user row; mirror
	// the bump in memory and re-issue the auth cookie so this device stays
	// signed in while every other session that existed before 2FA was enabled
	// is invalidated on its next request.
	user.AuthSessionVersion = services.NormalizeAuthSessionVersion(user.AuthSessionVersion) + 1
	user.TOTPEnabled = true
	// Logged before the reissue attempt below, not after: EnableTOTP has
	// already committed, so the event is true regardless of whether this
	// device's session can be carried forward past it (precedent: "unlinked"
	// before UnlinkOIDCIdentity's reissue).
	handler.logSecurityEvent(c, "settings.2fa.verify", "enabled")
	if _, ok := handler.refreshCurrentSession(c, user, "settings.2fa.verify"); !ok {
		// The setup cookie is cleared HERE and not only in the success arm
		// below. EnableTOTP has already persisted the encrypted secret, so the
		// enrollment seed this sealed cookie carries is spent — and stopping at
		// this refusal skips the clear that used to run when the dead guard fell
		// through. Left in place it would ride every request for the rest of the
		// browser session, past the moment its own scope ends: the seed is held
		// in the setup cookie only until the first code verifies, and by this
		// line it has verified.
		handler.clearTOTPSetupCookie(c)
		// refreshCurrentSession has cleared the auth cookie, so the refusal goes
		// out on the signed-out channel — and only stands if the handler stops
		// here. The success arm below writes an HTMX toast or a 303 over
		// whatever was already in the response. The enrollment already
		// committed (unlike a failure inside EnableTOTP itself, refused above),
		// so the caller is told to sign in again rather than that it failed;
		// refreshCurrentSession still logs authSessionCreateErrorSpec
		// internally under this scope.
		return handler.respondSignedOutRefusal(c, totpEnabledSignInAgainErrorSpec())
	}

	handler.clearTOTPSetupCookie(c)

	// Under the requirement setup is the only page this account had, so a
	// finished one leads into the app, the htmx form included.
	if handler.requireTOTP && !acceptsJSON(c) {
		if services.RequiresOnboarding(user) {
			return redirectToPath(c, "/onboarding")
		}
		handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "two_factor_enabled"})
		return redirectToPath(c, "/settings")
	}

	if isHTMX(c) {
		return handler.respondTOTPPanel(c, user, totpPanelEnabled)
	}
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	// The mirror image of the refusal side of this branch: a verdict has to be
	// written to a channel its destination reads. /settings/2fa builds its
	// template data inline and never pops the flash cookie, so a confirmation
	// left here was invisible and rode along until some later page consumed it.
	// The redirect goes to /settings — the one page that reads the flash and
	// renders it through the single status island — rather than teaching a
	// second page to read it: /settings also shows the new 2FA state in its
	// account card, so the confirmation and the state it is about arrive
	// together. The flashed value is a status SLUG, never a translation key:
	// the island resolves it through services.SettingsStatusTranslationKey, and
	// an unmapped value renders an empty banner.
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: "two_factor_enabled"})
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

// DisableTOTP2FA disables TOTP for the current user after verifying their
// password and a second factor: a current authenticator code or the account's
// unused recovery code, which the disable spends.
func (handler *Handler) DisableTOTP2FA(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.respondMappedError(c, unauthorizedErrorSpec())
	}

	input := disableTOTPInput{}
	if err := bindRequestBody(c, &input); err != nil {
		return handler.respondMappedError(c, settingsInvalidInputErrorSpec())
	}
	password := input.Password
	// This route's own request check, answered before any budget is read: a
	// blank password is refused as invalid input here, uncounted, where the
	// settings actions answer it after their budget check. The password is
	// judged as typed: only an empty one is blank.
	if password == "" {
		return handler.respondMappedError(c, settingsInvalidInputErrorSpec())
	}

	// The same budgeted verify as every other Settings action, against the session
	// user's own hash (never an email lookup), and the same per-account budget:
	// the disable draws the account's one password re-auth budget, so its
	// failures and the settings actions' fill one bucket. Only the refusal's
	// response differs: this route answers a spent budget with its own 429.
	attempt := services.ReauthAttempt{ClientKey: requestClientKey(c), UserID: user.ID, Now: time.Now()}
	disableBudget := handler.settingsService.SettingsReauthBudget()
	if err := handler.settingsService.VerifyReauth(disableBudget, attempt, user, password); err != nil {
		if errors.Is(err, services.ErrSettingsReauthRateLimited) {
			spec := totpDisableRateLimitedErrorSpec()
			handler.logSecurityError(c, "settings.2fa.disable", spec)
			return handler.respondMappedError(c, spec)
		}
		// The settings password refusal, like every other password-gated settings
		// action: the login page's "Invalid email or password." names an email
		// field this form does not have.
		// Kept on the auth-form channel so the plain-form refusal page keeps
		// its back link to this page; only the copy changes.
		spec := authFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, settingsInvalidPasswordErrorSpec().Key)
		handler.logSecurityError(c, "settings.2fa.disable", spec, settingsReauthCauseField(err))
		return handler.respondMappedError(c, spec)
	}

	// The second factor draws the sign-in "totp" budget, checked only once the
	// password verified: a wrong password never spends a code attempt, and a
	// blank or malformed code is refused uncounted.
	proof, err := handler.totpService.VerifySecondFactor(c.Context(), handler.secretKey, attempt, *user, strings.TrimSpace(input.Code))
	if err != nil {
		switch {
		case errors.Is(err, services.ErrTOTPRateLimited):
			spec := totpDisableRateLimitedErrorSpec()
			handler.logSecurityError(c, "settings.2fa.disable", spec)
			return handler.respondMappedError(c, spec)
		case errors.Is(err, services.ErrTOTPDisableCodeMalformed):
			return handler.respondMappedError(c, totpInvalidCodeErrorSpec())
		case errors.Is(err, services.ErrTOTPDisableCodeInvalid):
			handler.logSecurityError(c, "settings.2fa.disable", totpInvalidCodeErrorSpec())
			return handler.respondMappedError(c, totpInvalidCodeErrorSpec())
		}
		handler.logSecurityError(c, "settings.2fa.disable", totpInternalErrorSpec())
		return handler.respondMappedError(c, totpInternalErrorSpec())
	}

	if err := handler.totpService.DisableTOTP(c.Context(), user.ID, user.AuthSessionVersion, proof); err != nil {
		if errors.Is(err, services.ErrAuthSessionVersionChanged) {
			return handler.respondSignedOutRefusal(c, handler.refuseSessionRevokedDuring(c, "settings.2fa.disable", "totp_disable"))
		}
		handler.logSecurityError(c, "settings.2fa.disable", totpInternalErrorSpec())
		return handler.respondMappedError(c, totpInternalErrorSpec())
	}
	// Only a disable that committed clears the budgets: a correct password or
	// code whose write was refused (a revocation landed mid-request) proved
	// nothing lasting.
	disableBudget.Reset(attempt)
	handler.totpService.ResetSecondFactorAttempts(handler.secretKey, attempt)

	// DisableTOTP bumped auth_session_version atomically; mirror the bump in
	// memory and refresh this device's cookie so every other session that
	// existed while 2FA was on is invalidated.
	user.AuthSessionVersion = services.NormalizeAuthSessionVersion(user.AuthSessionVersion) + 1
	user.TOTPEnabled = false
	user.TOTPSecret = ""
	panelOutcome, flashSlug := totpPanelDisabled, "two_factor_disabled"
	if proof.RecoveryCodeUsed() {
		user.RecoveryCodeHash = ""
		user.RecoveryCodeRevealedAt = nil
		panelOutcome, flashSlug = totpPanelDisabledRecoveryCodeUsed, "two_factor_disabled_recovery_code_used"
		handler.logSecurityEvent(c, "settings.2fa.disable", "recovery_code_consumed")
	}
	// Logged before the reissue attempt below: DisableTOTP has already
	// committed, so the event is true either way (precedent: "unlinked" before
	// UnlinkOIDCIdentity's reissue).
	handler.logSecurityEvent(c, "settings.2fa.disable", "disabled")
	if _, ok := handler.refreshCurrentSession(c, user, "settings.2fa.disable"); !ok {
		// Same stop-here reason as the enable arm above: the disable already
		// committed, so the caller is told to sign in again rather than that it
		// failed; refreshCurrentSession still logs authSessionCreateErrorSpec
		// internally under this scope.
		//
		// codecov:ignore:start -- owner-only route: only the AEAD seal error is
		// left, and no request-shaped input provokes it.
		return handler.respondSignedOutRefusal(c, totpDisabledSignInAgainErrorSpec())
		// codecov:ignore:end
	}

	if isHTMX(c) {
		return handler.respondTOTPPanel(c, user, panelOutcome)
	}
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	// Same destination and the same slug rule as the enable arm above; fixing
	// one of the two would leave the other rendering nothing. Landing on
	// /settings rather than back here also stops a disable from re-entering the
	// enrollment arm of ShowTOTPSetupPage, which would mint a fresh TOTP seed
	// and a new setup cookie for an owner who just asked for the opposite.
	handler.setFlashCookie(c, FlashPayload{SettingsSuccess: flashSlug})
	if handler.requireTOTP {
		// The account is back at setup, which shows the confirmation itself.
		return c.Redirect().Status(fiber.StatusSeeOther).To(totpSetupPagePath)
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}
