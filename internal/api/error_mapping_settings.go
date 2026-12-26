package api

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func settingsValidationErrorSpec(key string) APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, key)
}

func settingsInvalidInputErrorSpec() APIErrorSpec {
	return settingsValidationErrorSpec("invalid settings input")
}

// settingsReminderLeadDaysInvalidErrorSpec refuses a reminder lead-days value
// that is empty, not a number or outside the shared 0–14 bound. It has its own
// key: the generic invalid-input copy is the password-change sentence.
func settingsReminderLeadDaysInvalidErrorSpec() APIErrorSpec {
	return settingsValidationErrorSpec("invalid reminder lead days")
}

func settingsMissingPasswordErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid password")
}

func settingsInvalidPasswordErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "invalid password")
}

// settingsLocalPasswordRequiredErrorSpec is the business-rule refusal for
// removing an account's LAST sign-in method (mapOIDCIdentityUnlinkError,
// below): unlike a re-auth failure, it only fires after the caller has
// already proved the current password, so telling the owner to set one up
// first discloses nothing an authenticated caller does not already know.
// WEB-54 removed every OTHER call site — the ones that answered "the account
// being re-authenticated has no local password" before the password was even
// checked, which was a caller-visible oracle for "wrong password" vs "no
// password". settingsInvalidPasswordErrorSpec (and, on the password-change
// form, SettingsPasswordChangeKeyInvalidCurrent) now stands in for that
// answer instead. Do not add a new re-auth call site here.
func settingsLocalPasswordRequiredErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "local password required")
}

// settingsOIDCReauthRequiredErrorSpec is returned when an OIDC-only user
// attempts to enable a local password via the legacy ChangePassword endpoint
// instead of going through StartLocalPasswordSetupReauth. It signals the UI
// to redirect into the step-up flow.
func settingsOIDCReauthRequiredErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "oidc reauth required")
}

func settingsOIDCReauthStaleErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "oidc reauth stale")
}

// settingsOIDCLinkIdentityChangedErrorSpec refuses a confirm from a page that
// showed another identity than the one now waiting to be linked.
func settingsOIDCLinkIdentityChangedErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "oidc link identity changed")
}

// settingsOIDCReauthAuthTimeMissingErrorSpec is the refusal of a step-up whose
// provider returned no auth_time at all, as distinct from one whose sign-in was
// merely too old. Its own key is what makes the two tellable apart downstream:
// the owner is told that trying again cannot help (the stale sentence asks for
// exactly that, and on such a provider it is a loop with no exit), and the
// audit line carries reason="oidc reauth auth_time missing", so an operator can
// separate a non-conforming provider from a genuinely slow sign-in without
// reading the owner's copy. The status stays 401 alongside the stale spec: both
// are refusals of the caller's proof, which is the side of
// securityEventOutcomeForSpec's split ("denied", never "failure") that they
// share — nothing on this instance failed.
func settingsOIDCReauthAuthTimeMissingErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "oidc reauth auth_time missing")
}

// settingsSessionFaultErrorSpec is the step-up callbacks' answer to a session
// lookup that failed in storage: the browser is back from the identity provider
// and needs a page, so the fault rides the settings flash instead of a 5xx
// envelope, and is not worded as a mismatch the session never had.
func settingsSessionFaultErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "internal_error")
}

func settingsOIDCReauthMismatchErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "oidc reauth identity mismatch")
}

// settingsErasureNeedsAccountPasswordErrorSpec is the callback-side refusal of
// an erasure step-up whose account enrolled a local password while the owner
// was at the provider: the erasure gate moved back to that password, so the
// step-up authorizes nothing. Distinct from the start handler's
// settingsInvalidInputErrorSpec, which refuses the same condition observed
// before the flow begins and answers an API caller rather than the settings
// page.
func settingsErasureNeedsAccountPasswordErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusForbidden, APIErrorCategoryForbidden, "erasure requires the account password")
}

// settingsOIDCIdentityLinkClaimedErrorSpec is returned when the (issuer,
// subject) the step-up exchange resolved to is already linked to a DIFFERENT
// account — ConfirmAndLinkIdentity's cross-user-claim guard. Distinct from the
// reauth-mismatch spec above: that one means "not the same session that
// started the flow"; this one means the identity itself belongs elsewhere.
func settingsOIDCIdentityLinkClaimedErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryValidation, "oidc identity already linked")
}

// mapOIDCIdentityLinkReauthError maps failures of the Settings step-up that
// links a NEW OIDC identity: VerifyIdentityLinkReauth at the callback and
// ConfirmAndLinkIdentity at the owner's confirm. Stale freshness and a
// cross-user claim keep their own specs so the owner learns what to do next;
// everything else collapses into the generic SSO failure so provider state
// never leaks through error granularity.
//
// Every answer targets the settings form: the link is a Settings flow, and an
// auth-form spec on /api/v1/users/current/* skips respondSettingsError — a
// browser got the generic refusal page instead of the /settings flash its
// sibling refusals (stale, claimed) answer with, HTMX a non-2xx fragment
// (WEB-483).
func mapOIDCIdentityLinkReauthError(err error) APIErrorSpec {
	return onSettingsForm(oidcIdentityLinkReauthErrorSpec(err))
}

// onSettingsForm aims an SSO refusal shared with sign-in at the settings form,
// for the Settings routes that raise one (WEB-483, WEB-490).
func onSettingsForm(spec APIErrorSpec) APIErrorSpec {
	if spec.Target == APIErrorTargetAuthForm {
		spec.Target = APIErrorTargetSettingsForm
	}
	return spec
}

// mapSettingsOIDCError is mapAuthOIDCError for a Settings step-up start.
func mapSettingsOIDCError(err error) APIErrorSpec {
	return onSettingsForm(mapAuthOIDCError(err))
}

func settingsOIDCUnavailableErrorSpec() APIErrorSpec {
	return onSettingsForm(authOIDCUnavailableErrorSpec())
}

func settingsOIDCAuthenticationFailedErrorSpec() APIErrorSpec {
	return onSettingsForm(authOIDCAuthenticationFailedErrorSpec())
}

func oidcIdentityLinkReauthErrorSpec(err error) APIErrorSpec {
	switch {
	// Before the stale arm, always: ErrOIDCReauthAuthTimeMissing wraps
	// ErrOIDCReauthStale, so the coarse match below would swallow it and tell
	// the owner to retry something that cannot succeed. Pinned by
	// TestEveryReauthStaleMatchIsPrecededByTheMissingAuthTimeMatch.
	case errors.Is(err, services.ErrOIDCReauthAuthTimeMissing):
		return settingsOIDCReauthAuthTimeMissingErrorSpec()
	case errors.Is(err, services.ErrOIDCReauthStale):
		return settingsOIDCReauthStaleErrorSpec()
	case errors.Is(err, services.ErrOIDCLinkFailed):
		return settingsOIDCIdentityLinkClaimedErrorSpec()
	// A holder sign-in stops short of (services.SignInStop): a refused role, a
	// second factor it cannot check, or a forced reset it cannot issue (no
	// local password). The link says no more
	// than signing in does (WEB-433 H5). The no-local-password case does not reuse
	// sign-in's reset-token key: that is a 500, and this refusal is permanent
	// until `reset-password --full`, so a 4xx is the honest answer (WEB-480).
	case errors.Is(err, services.ErrOIDCAccountUnavailable),
		errors.Is(err, services.ErrAuthSecondFactorUnavailable),
		errors.Is(err, services.ErrPasswordResetTokenInvalidPasswordState):
		return authOIDCAccountUnavailableErrorSpec()
	case errors.Is(err, services.ErrAuthSessionVersionChanged):
		return authSessionCreateErrorSpec()
	case errors.Is(err, services.ErrOIDCDisabled),
		errors.Is(err, services.ErrOIDCUnavailable),
		errors.Is(err, services.ErrOIDCIdentityResolveFailed):
		return authOIDCUnavailableErrorSpec()
	default:
		return authOIDCAuthenticationFailedErrorSpec()
	}
}

// mapOIDCIdentityUnlinkError maps failures of UnlinkIdentity. A foreign,
// zero or missing id share one 404 so the answer is no oracle for other
// owners' identity ids; refusing to remove the last way in reuses the
// "local password required" key, which is what the owner has to set up first.
func mapOIDCIdentityUnlinkError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrOIDCIdentityNotFound):
		return notFoundErrorSpec()
	case errors.Is(err, services.ErrOIDCUnlinkLastSignIn):
		return settingsLocalPasswordRequiredErrorSpec()
	default:
		return settingsOIDCUnavailableErrorSpec()
	}
}

func settingsCycleUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update cycle settings")
}

// mapShownSettingsSaveError answers a failed save of a Settings form that says
// what it showed. A value changed on both sides is a 409: nothing was written,
// and a reload shows what is stored now.
func mapShownSettingsSaveError(err error, fallback APIErrorSpec) APIErrorSpec {
	if errors.Is(err, services.ErrSettingsChangedSinceShown) {
		return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "settings changed elsewhere")
	}
	return ownerSessionRefusalOrSpec(err, fallback)
}

// mapCycleSettingsSaveError answers a failed cycle-settings save. A start that
// moved after the page showed it is a 409: nothing of the form was written, and
// a reload shows the start that is stored now.
func mapCycleSettingsSaveError(err error) APIErrorSpec {
	if errors.Is(err, services.ErrSettingsPeriodStartMoved) {
		return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "period start changed elsewhere")
	}
	if errors.Is(err, services.ErrSettingsStartDaysChanged) {
		return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "period start days changed elsewhere")
	}
	// Two lengths that fit on their own pages may not fit together.
	if errors.Is(err, services.ErrSettingsPeriodLengthIncompatible) {
		return settingsValidationErrorSpec("period length is incompatible with cycle length")
	}
	return mapShownSettingsSaveError(err, settingsCycleUpdateErrorSpec())
}

func settingsTrackingUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update tracking settings")
}

// settingsWebhookInvalidURLErrorSpec is the form-level 400 for a webhook save
// whose URL is missing/unparseable/non-http(s) (services.ErrWebhookURLInvalid).
// The key never carries the offending URL, so the secret cannot leak into the
// response or a log line.
func settingsWebhookInvalidURLErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid webhook url")
}

// settingsWebhookUnreadableURLErrorSpec is the owner-fault spec for a save that
// would have had to invent an endpoint: the stored ciphertext will not open (a
// rotated SECRET_KEY) and the form left the field blank, which means "keep it".
// It is separate from the invalid-URL spec because the owner's next action is
// different -- enter a new endpoint, or withdraw the stored one -- and identical
// copy for two different remedies is how a surface stops being actionable.
func settingsWebhookUnreadableURLErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "webhook url unreadable")
}

func settingsWebhookUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update webhook settings")
}

// mapSettingsWebhookSaveError maps the webhook-settings save outcome to a spec by
// matching the service sentinel directly (per the api rule: errors.Is on service
// sentinels, no classifier indirection). ErrWebhookURLInvalid is the owner's
// fault (bad/empty/non-http(s) URL) → 400; anything else is an internal failure.
func mapSettingsWebhookSaveError(err error) APIErrorSpec {
	if spec, refused := ownerSessionRefusalSpec(err); refused {
		return spec
	}
	if errors.Is(err, services.ErrWebhookURLInvalid) {
		return settingsWebhookInvalidURLErrorSpec()
	}
	if errors.Is(err, services.ErrWebhookURLSchemeNotAllowed) {
		return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "webhook url scheme not allowed")
	}
	if errors.Is(err, services.ErrWebhookURLPortNotAllowed) {
		return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "webhook url port not allowed")
	}
	if errors.Is(err, services.ErrWebhookURLUnreadable) {
		return settingsWebhookUnreadableURLErrorSpec()
	}
	if errors.Is(err, services.ErrWebhookConfigVersionChanged) {
		return settingsWebhookConflictErrorSpec()
	}
	return settingsWebhookUpdateErrorSpec()
}

func webhookTestUnavailableErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "webhook test unavailable")
}

func webhookTestRateLimitedErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusTooManyRequests, APIErrorCategoryRateLimited, "webhook test rate limited")
}

func webhookTestFailedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to send webhook test")
}

// mapWebhookTestError maps a refused test send (WEB-613). Every refusal sent
// nothing.
func mapWebhookTestError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrWebhookTestUnavailable):
		return webhookTestUnavailableErrorSpec()
	case errors.Is(err, services.ErrWebhookTestRateLimited):
		return webhookTestRateLimitedErrorSpec()
	}
	return webhookTestFailedErrorSpec()
}

// settingsWebhookConflictErrorSpec answers a save that lost its pin: another
// device, the CLI or the remove control changed the delivery configuration
// after this form was decided, and nothing was written. The rebuilt card shows
// the state that won.
func settingsWebhookConflictErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "webhook settings changed elsewhere")
}

// mapCycleDayReminderError maps a cycle-day reminder service sentinel (WEB-383)
// to its spec. Another owner's id and a never-existing id are the same
// not-found answer.
// mapCycleDayReminderDeleteError maps a removal, which reads no body: only
// not-found or an internal failure can come back.
func mapCycleDayReminderDeleteError(err error) APIErrorSpec {
	if errors.Is(err, services.ErrCycleDayReminderChanged) {
		return settingsCycleDayReminderConflictErrorSpec()
	}
	if errors.Is(err, services.ErrCycleDayReminderNotFound) {
		return settingsFormErrorSpec(fiber.StatusNotFound, APIErrorCategoryNotFound, "cycle day reminder not found")
	}
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update cycle day reminders")
}

func mapCycleDayReminderError(err error) APIErrorSpec {
	if spec, refused := ownerSessionRefusalSpec(err); refused {
		return spec
	}
	switch {
	case errors.Is(err, services.ErrCycleDayReminderChanged):
		return settingsCycleDayReminderConflictErrorSpec()
	case errors.Is(err, errCycleDayReminderMalformedBody):
		return settingsInvalidInputErrorSpec()
	case errors.Is(err, services.ErrCycleDayReminderInvalidDay):
		return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid cycle day reminder day")
	case errors.Is(err, services.ErrCycleDayReminderInvalidHour):
		return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid cycle day reminder hour")
	case errors.Is(err, services.ErrCycleDayReminderInvalidLabel):
		return settingsFormErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid cycle day reminder label")
	case errors.Is(err, services.ErrCycleDayReminderDuplicate):
		return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "duplicate cycle day reminder")
	case errors.Is(err, services.ErrCycleDayReminderLimit):
		return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "cycle day reminder limit reached")
	case errors.Is(err, services.ErrCycleDayReminderNotFound):
		return settingsFormErrorSpec(fiber.StatusNotFound, APIErrorCategoryNotFound, "cycle day reminder not found")
	}
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update cycle day reminders")
}

// settingsCycleDayReminderConflictErrorSpec refuses a reminder write from a page
// that showed a rule or a label destination changed since.
func settingsCycleDayReminderConflictErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "cycle day reminder changed elsewhere")
}

// settingsCalendarFeedUpdateErrorSpec is the internal-failure spec for the .ics
// feed lifecycle (generate/rotate/revoke). Token generation and persistence are
// server-side concerns — there is no owner-fault input on these endpoints, so
// every failure (ErrCalendarFeedTokenGenerate or ErrCalendarFeedTokenPersist)
// is a generic 500 with no owner-actionable distinction. The key never carries
// the token, so no secret can leak into the response or a log line.
func settingsCalendarFeedUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update calendar feed")
}

// settingsCalendarFeedSwitchedOffErrorSpec refuses a new or rotated link while
// CALENDAR_FEED_ENABLED keeps the feed off on this server.
func settingsCalendarFeedSwitchedOffErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "calendar feed switched off")
}

// settingsCalendarFeedChangedErrorSpec refuses a new or rotated link asked for
// by a page that showed another link than the one stored now.
func settingsCalendarFeedChangedErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "calendar feed changed elsewhere")
}

// settingsInterfaceUpdateErrorSpec is the internal-failure spec for the
// interface save's account-side half (users.interface_language). The save is
// reported as failed rather than silently degraded to a cookie-only change:
// an owner who picked a language in Settings and saw a success flash would
// otherwise find the choice gone on the next device.
func settingsInterfaceUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update interface settings")
}

func settingsTimezoneUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update timezone")
}

func settingsRemindersUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update reminder settings")
}

func settingsClearDataErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to clear data")
}

// settingsDataClearedSignInAgainErrorSpec answers a clear-data whose wipe and
// AuthSessionVersion bump already committed but whose session could not be
// re-issued afterward. Distinct from settingsClearDataErrorSpec, which means
// nothing was erased: here the data is already gone, so telling the owner
// "failed to clear data" would be false, and 401 (not 500) says the right next
// step is signing in again, since the caller has already cleared the cookie.
func settingsDataClearedSignInAgainErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "data cleared sign in again")
}

// settingsDevicesSignedOutSignInAgainErrorSpec answers a sign-out of all other
// devices that committed but whose own session could not be re-issued past the
// version bump: every device is signed out, this one included.
func settingsDevicesSignedOutSignInAgainErrorSpec() APIErrorSpec {
	return settingsFormErrorSpec(fiber.StatusUnauthorized, APIErrorCategoryUnauthorized, "devices signed out sign in again")
}

// settingsSessionChangedErrorSpec answers a request that changed nothing because
// the session it was sent with was replaced or ended while it ran, most often by
// the same browser in another tab. It is a page rather than a redirect: a
// navigation started now could still carry the old cookie.
func settingsSessionChangedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "session changed nothing done")
}

func settingsValidatePasswordErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to validate password")
}

func settingsDeleteAccountErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to delete account")
}

func settingsProfileUpdateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update profile")
}

func mapSettingsProfileNormalizeError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrSettingsDisplayNameTooLong):
		return settingsValidationErrorSpec("display name too long")
	case errors.Is(err, services.ErrSettingsDisplayNameInvalidCharacters):
		return settingsValidationErrorSpec("display name contains invalid characters")
	default:
		return settingsValidationErrorSpec("invalid profile input")
	}
}

// mapSettingsDeleteAccountPasswordError maps VerifyReauthPassword's outcome
// for every settings action gated by validateSettingsActionPassword
// (clear-data validate/apply, delete account, the OIDC identity-link step-up
// start, and OIDC identity unlink). WEB-54: an account
// with no local password and a wrong password on one that has one answer
// IDENTICALLY here — same 401, same key, same target — because both are
// ErrSettingsPasswordInvalid and ErrSettingsLocalPasswordNotSet are the same
// caller-visible refusal now; ValidateCurrentPassword already equalizes their
// bcrypt cost (SEC-L3, WEB-13), so neither status/key nor timing tells the two
// apart. The distinction survives only in the security log, via
// logSecurityError's typed error. Regression:
// TestSettingsReauthMergesNoLocalPasswordIntoInvalidPassword.
func mapSettingsDeleteAccountPasswordError(err error) APIErrorSpec {
	switch {
	// Checked first: an exhausted re-auth budget refuses the request before the
	// password is compared, so it must not be reported as an invalid password.
	case errors.Is(err, services.ErrSettingsReauthRateLimited):
		return settingsRateLimitErrorSpec()
	case errors.Is(err, services.ErrSettingsPasswordMissing):
		return settingsMissingPasswordErrorSpec()
	case errors.Is(err, services.ErrSettingsPasswordInvalid), errors.Is(err, services.ErrSettingsLocalPasswordNotSet):
		return settingsInvalidPasswordErrorSpec()
	default:
		return settingsValidatePasswordErrorSpec()
	}
}

// settingsReauthCauseField recovers, for the server log only, which of the two
// merged conditions actually happened before mapSettingsDeleteAccountPasswordError
// or mapSettingsPasswordChangeError folded it into the caller-visible "invalid
// password" answer (WEB-54): a wrong password against an account that has one,
// or an account with no local password at all. Read from the raw service error
// BEFORE mapping — the mapped APIErrorSpec no longer carries the distinction,
// by design. Every call site that maps a VerifyReauthPassword or
// ValidatePasswordChange error passes this alongside the mapped spec so an
// operator reading the security log can still tell the two apart even though
// the response cannot. Returns the zero SecurityEventField (silently dropped
// by emitSecurityEvent) for any other error, including nil.
func settingsReauthCauseField(err error) SecurityEventField {
	switch {
	case errors.Is(err, services.ErrSettingsLocalPasswordNotSet):
		return securityEventField("reauth_cause", "no_local_password")
	case errors.Is(err, services.ErrSettingsPasswordInvalid),
		errors.Is(err, services.ErrSettingsInvalidCurrentPassword):
		return securityEventField("reauth_cause", "invalid_password")
	default:
		return SecurityEventField{}
	}
}
