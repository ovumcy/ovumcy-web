package services

import (
	"fmt"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/i18n"
)

var authErrorTranslationKeys = map[string]string{ // #nosec G101 -- false positive: the "password"/"credentials" substrings the scanner keys on ("weak password", "invalid credentials", "password mismatch", ...) are English error-spec strings mapped to i18n message keys, never a credential value.
	"invalid input":                  "auth.error.invalid_input",
	"consent required":               "auth.error.consent_required",
	"registration disabled":          "auth.error.registration_disabled",
	"setup code invalid":             "auth.error.setup_code_invalid",
	"invalid credentials":            "auth.error.invalid_credentials",
	"too many requests":              "common.error.too_many_requests",
	"common.error.too_many_requests": "common.error.too_many_requests",

	// Transport-level rejections. These specs are produced from the HTTP status
	// alone (internal/api/error_mapping_transport.go), by the top-level error
	// handler answering a *fiber.Error that no domain ever saw, so they have no
	// sentinel to map from and would otherwise render their machine key as the
	// visible message in every language.
	//
	// The list must cover EVERY key internal/api's transport table can produce,
	// including the two class fallbacks and request_timeout, which is the one
	// transport spec deliberately kept out of that table (503 already carries
	// service_unavailable). A key reaching this map is what turns the machine
	// key into copy; a key missing from it renders raw, which is how
	// request_timeout shipped as the literal text "request_timeout" in all six
	// languages. Regression:
	// api.TestEveryTransportErrorKeyRendersLocalizedCopyInEveryLocale.
	//
	// Two of them point at copy that already existed rather than at new strings:
	// 413 and 404 keep the wording their own surfaces already show —
	// not_found.title is exactly what respondNotFoundMappedError renders for an
	// HTMX 404, so one status keeps one phrasing whichever layer produced it.
	"bad_request":               "common.error.bad_request",
	"unauthorized":              "common.error.unauthorized",
	"forbidden":                 "common.error.forbidden",
	"csrf_refused":              "common.error.csrf_refused",
	"not found":                 "not_found.title",
	"method_not_allowed":        "common.error.method_not_allowed",
	"request_too_large":         "common.error.request_too_large",
	"unsupported_media_type":    "common.error.unsupported_media_type",
	"request_headers_too_large": "common.error.request_headers_too_large",
	"request_rejected":          "common.error.request_rejected",
	"internal_error":            "common.error.internal_error",
	"service_unavailable":       "common.error.service_unavailable",
	"request_timeout":           "common.error.request_timeout",

	"email already exists":        "auth.error.email_exists",
	"register pickup unavailable": "auth.error.post_register_signin",
	"weak password":               "auth.error.weak_password",
	// One spec key serves both transports and both layers: the auth forms and
	// the settings change-password form emit the same string
	// (SettingsPasswordChangeKeyPasswordTooLong), so the HTML render and the
	// JSON payload cannot drift apart.
	"password too long":     "auth.error.password_too_long",
	"password too common":   "auth.error.password_too_common",
	"password mismatch":     "auth.error.password_mismatch",
	"invalid recovery code": "auth.error.invalid_recovery_code",
	// The break v2.0.0 declares on POST /api/v1/password-resets: a JSON body
	// carrying no password member at all is a client written against the v1
	// contract, answered by name rather than as a bad recovery code.
	"recovery reset requires the account password": "auth.error.recovery_reset_requires_password",
	"too many recovery attempts":                   "auth.error.too_many_recovery_attempts",
	// The 2FA challenge's locale entries live under the flat error.totp_* namespace
	// (present in all six locales), unlike the auth.error.* keys around them. Kept
	// under their own names rather than renamed: the translations are correct and
	// the defect was that nothing mapped the spec keys onto them, so a wrong 2FA
	// code rendered the raw English "totp invalid code" in every language.
	"totp invalid code":      "error.totp_invalid_code",
	"totp session expired":   "error.totp_session_expired",
	"totp already enabled":   "error.totp_already_enabled",
	"totp setup replaced":    "error.totp_setup_replaced",
	"totp internal error":    "error.totp_internal_error",
	"totp too many attempts": "error.totp_too_many_attempts",

	// The five edge-limiter keys below (too_many_*) are set by the composition
	// root's limiter config and reach the mapper with no services sentinel behind
	// them, which is how the logout and register pair stayed unmapped while their
	// three siblings were mapped: an unmapped key renders itself as the visible
	// message in every language.
	"sso temporarily unavailable":       "auth.error.sso_temporarily_unavailable",
	"sso authentication failed":         "auth.error.sso_authentication_failed",
	"sso sign-in unavailable":           "auth.error.sso_sign_in_unavailable",
	"web sign-in unavailable":           "auth.error.web_sign_in_unavailable",
	"local sign-in unavailable":         "auth.error.local_sign_in_unavailable",
	"two-factor unavailable":            "auth.error.two_factor_unavailable",
	"local recovery unavailable":        "auth.error.local_recovery_unavailable",
	"too_many_sso_attempts":             "auth.error.too_many_sso_attempts",
	"too many sso attempts":             "auth.error.too_many_sso_attempts",
	"too_many_login_attempts":           "auth.error.too_many_login_attempts",
	"too many login attempts":           "auth.error.too_many_login_attempts",
	"too_many_forgot_password_attempts": "auth.error.too_many_forgot_password_attempts",
	"too many forgot password attempts": "auth.error.too_many_forgot_password_attempts",
	"too_many_logout_attempts":          "auth.error.too_many_logout_attempts",
	"too many logout attempts":          "auth.error.too_many_logout_attempts",
	"too_many_register_attempts":        "auth.error.too_many_register_attempts",
	"too many register attempts":        "auth.error.too_many_register_attempts",
	// WEB-70: the 2FA challenge and password-reset redeem edge limiters, added
	// alongside the five above rather than folded into the pre-existing
	// error.totp_too_many_attempts (the SERVICE-level TOTP attempt budget's own
	// key) — the two limiters are a different layer with a different scope.
	"too_many_totp_challenge_attempts":                "auth.error.too_many_totp_challenge_attempts",
	"too_many_password_reset_redeem_attempts":         "auth.error.too_many_password_reset_redeem_attempts",
	"invalid reset token":                             "auth.error.invalid_reset_token",
	"invalid current password":                        "settings.error.invalid_current_password",
	"new password must differ":                        "settings.error.password_unchanged",
	"invalid settings input":                          "settings.error.invalid_input",
	"invalid reminder lead days":                      "settings.error.invalid_reminder_lead_days",
	"invalid profile input":                           "settings.error.invalid_profile_input",
	"display name too long":                           "settings.error.display_name_too_long",
	"display name contains invalid characters":        "settings.error.display_name_invalid_characters",
	"invalid cycle start date":                        "settings.error.invalid_last_period_start",
	"invalid cycle start day":                         "dashboard.error.invalid_cycle_start_date",
	"cycle start mark on the day":                     "cycle start mark on the day",
	"invalid pregnancy test day":                      "dashboard.error.invalid_pregnancy_test_date",
	"invalid password":                                "settings.error.invalid_password",
	"local password required":                         "settings.error.local_password_required",
	"two-factor setup required":                       "settings.2fa.required_notice",
	"recovery code unavailable":                       "settings.error.recovery_code_unavailable",
	"invalid webhook url":                             "settings.error.invalid_webhook_url",
	"webhook url scheme not allowed":                  "settings.error.webhook_url_scheme_not_allowed",
	"webhook url port not allowed":                    "settings.error.webhook_url_port_not_allowed",
	"webhook url unreadable":                          "settings.error.webhook_url_unreadable",
	"webhook settings changed elsewhere":              "settings.error.webhook_save_conflict",
	"cycle day reminder changed elsewhere":            "settings.error.cycle_day_reminder_changed",
	"period start changed elsewhere":                  "settings.error.period_start_changed",
	"period start days changed elsewhere":             "settings.error.period_start_days_changed",
	"settings changed elsewhere":                      "settings.error.settings_changed",
	"failed to update webhook settings":               "settings.error.webhook_update_failed",
	"webhook test unavailable":                        "settings.error.webhook_test_unavailable",
	"webhook test rate limited":                       "settings.error.webhook_test_rate_limited",
	"webhook test not delivered":                      "settings.error.webhook_test_not_delivered",
	"failed to send webhook test":                     "settings.error.webhook_test_failed",
	"failed to update calendar feed":                  "settings.error.calendar_feed_update_failed",
	"calendar feed switched off":                      "settings.error.calendar_feed_switched_off",
	"calendar feed changed elsewhere":                 "settings.error.calendar_feed_changed",
	"invalid cycle day reminder day":                  "settings.error.cycle_day_reminder_invalid_day",
	"invalid cycle day reminder hour":                 "settings.error.cycle_day_reminder_invalid_hour",
	"invalid cycle day reminder label":                "settings.error.cycle_day_reminder_invalid_label",
	"duplicate cycle day reminder":                    "settings.error.cycle_day_reminder_duplicate",
	"cycle day reminder limit reached":                "settings.error.cycle_day_reminder_limit",
	"cycle day reminder not found":                    "settings.error.cycle_day_reminder_not_found",
	"failed to update cycle day reminders":            "settings.error.cycle_day_reminder_update_failed",
	"invalid symptom name":                            "settings.symptoms.error.name_required",
	"symptom name is required":                        "settings.symptoms.error.name_required",
	"symptom name is too long":                        "settings.symptoms.error.name_too_long",
	"symptom name contains invalid characters":        "settings.symptoms.error.invalid_characters",
	"invalid symptom color":                           "settings.symptoms.error.invalid_color",
	"symptom name already exists":                     "settings.symptoms.error.duplicate_name",
	"symptom changed elsewhere":                       "settings.symptoms.error.changed_elsewhere",
	"custom symptom limit reached":                    "settings.symptoms.error.limit",
	"symptom not found":                               "settings.symptoms.error.not_found",
	"built-in symptom cannot be edited":               "settings.symptoms.error.builtin_edit_forbidden",
	"built-in symptom cannot be hidden":               "settings.symptoms.error.builtin_hide_forbidden",
	"built-in symptom cannot be restored":             "settings.symptoms.error.builtin_restore_forbidden",
	"failed to create symptom":                        "settings.symptoms.error.create_failed",
	"failed to update symptom":                        "settings.symptoms.error.update_failed",
	"failed to hide symptom":                          "settings.symptoms.error.hide_failed",
	"failed to restore symptom":                       "settings.symptoms.error.restore_failed",
	"invalid mood value":                              "dashboard.error.invalid_mood",
	"invalid sex activity value":                      "dashboard.error.invalid_sex_activity",
	"invalid bbt value":                               "dashboard.error.invalid_bbt",
	"invalid cervical mucus value":                    "dashboard.error.invalid_cervical_mucus",
	"invalid pregnancy test value":                    "dashboard.error.invalid_pregnancy_test",
	"invalid lh test value":                           "dashboard.error.invalid_lh_test",
	"invalid bbt time value":                          "dashboard.error.invalid_bbt_time",
	"invalid bbt site value":                          "dashboard.error.invalid_bbt_site",
	"invalid date":                                    "dashboard.error.invalid_day_entry",
	"invalid payload":                                 "dashboard.error.invalid_day_entry",
	"invalid symptom ids":                             "dashboard.error.invalid_day_entry",
	"invalid flow value":                              "dashboard.error.invalid_day_entry",
	"invalid cycle factor values":                     "dashboard.error.invalid_day_entry",
	"day form account changed":                        "daylog.save_account_changed",
	"day form page account changed":                   "daylog.open_account_changed",
	"day form grid account changed":                   "daylog.grid_account_changed",
	"settings form account changed":                   "settings.error.account_changed",
	"export account changed":                          "settings.export_account_changed",
	"sign out form account changed":                   "auth.error.sign_out_account_changed",
	"oidc link identity changed":                      "settings.error.oidc_link_identity_changed",
	"day changed elsewhere":                           "daylog.save_conflict",
	"day field hidden":                                "daylog.save_field_hidden",
	"day symptom renamed":                             "daylog.save_symptom_renamed",
	"day changed before delete":                       "daylog.delete_changed",
	"day period change needs review":                  "daylog.period_off_changed",
	"cycle start answer outdated":                     "daylog.cycle_start_answer_outdated",
	"stored day limit reached":                        "dashboard.error.day_limit",
	"failed to load day":                              "common.error.internal_error",
	"failed to create day":                            "common.error.internal_error",
	"failed to update day":                            "common.error.internal_error",
	"failed to delete day":                            "common.error.internal_error",
	"failed to update cycle settings":                 "common.error.internal_error",
	"day save replaced":                               "daylog.save_replaced",
	"date is required":                                "onboarding.error.date_required",
	"invalid last period start":                       "onboarding.error.invalid_last_period_start",
	"last period start must be within last 60 days":   "onboarding.error.last_period_range",
	"cycle length must be between 15 and 90":          "onboarding.error.cycle_length_range",
	"period length must be between 1 and 14":          "onboarding.error.period_length_range",
	"period length is incompatible with cycle length": "settings.cycle.error_incompatible",
	"complete onboarding steps first":                 "onboarding.error.incomplete",
	"failed to save onboarding step":                  "onboarding.error.generic",
	"onboarding start changed elsewhere":              "onboarding.error.start_changed",
	"failed to finish onboarding":                     "onboarding.error.generic",
	"onboarding does not accept an age group":         "onboarding.error.age_group_removed",

	// The settings step-ups (local-password enrollment, erasure, OIDC identity
	// linking) finish on /auth/oidc/callback and flash their refusal across a
	// redirect to /settings, where it is resolved through THIS map — the settings
	// page keeps no second table of its own. The six keys below are the ones only
	// those callbacks produce, so until they were listed here each rendered an
	// empty banner: the owner saw an unchanged settings page and could not tell a
	// refused step-up from a completed one. Regression:
	// api.TestEverySettingsStepupRefusalKeyMapsToLocalizedCopy.
	"oidc reauth identity mismatch": "settings.error.oidc_reauth_mismatch",
	"oidc reauth stale":             "settings.error.oidc_reauth_stale",
	// Separate from the stale sentence above, and not a wording preference: on
	// a provider that never sends auth_time the stale copy's "try again" is a
	// loop with no exit, so this one says the retry cannot help and names what
	// has to change instead.
	"oidc reauth auth_time missing":         "settings.error.oidc_reauth_auth_time_missing",
	"oidc identity already linked":          "settings.error.oidc_identity_already_linked",
	"erasure requires the account password": "settings.error.erasure_requires_password",
	"failed to clear data":                  "settings.error.clear_data_failed",
	"failed to delete account":              "settings.error.delete_account_failed",
	// Reuses the transport catalogue's generic internal-error copy rather than
	// adding a seventh sentence: the spec is raised by an AEAD seal failure while
	// re-issuing this device's session, which describes nothing the owner can act
	// on. The auth pages flash the same key and showed the same blank.
	"failed to create session": "common.error.internal_error",
	// Same reasoning, one surface over. This spec is raised when a freshly
	// minted recovery code cannot be sealed for its one-time display, which is
	// an AEAD failure: nothing the owner supplied and nothing she can correct.
	// The generic copy is deliberate rather than a sentence per raiser — the
	// four that raise it (local-password enrollment, recovery-code
	// regeneration, the reset redeem, the register pickup) differ in what they
	// do next, and none of that difference is hers to act on.
	"failed to persist recovery code": "common.error.internal_error",
	// The two internal outcomes of mapSettingsPasswordChangeError. They reach the
	// settings page from BOTH password surfaces — the change-password form, which
	// showed the raw English key in its HTMX fragment, and the local-password
	// enrollment step-up, whose callback flashes them across the redirect to
	// /settings. Each says the credential was not written and nothing changed, so
	// unlike "failed to create session" above they describe something the owner
	// can act on: submit the pair again.
	"failed to secure password": "settings.error.password_secure_failed",
	"failed to update password": "settings.error.password_update_failed",
	// Both keys below are the opposite case from "failed to create session"
	// above: that spec means the write never landed, while these two mean it
	// did — an OIDC identity link/unlink or a clear-data wipe already committed
	// and bumped AuthSessionVersion, but the session could not be carried
	// forward past it (a revocation raced the reload, or the re-mint itself
	// failed). Their own sentence says the change went through and asks the
	// owner to sign in again, rather than the generic internal-error copy that
	// would leave them guessing whether anything happened. Regression:
	// api.TestOIDCIdentityLinkStepupReissueFailureIsReportedAsARefusal,
	// api.TestOIDCIdentityUnlinkReissueFailureIsReportedAsARefusal,
	// api.TestApplyClearDataReportsARefusedSessionReissueToItsCaller.
	"identity change applied sign in again": "auth.error.identity_change_applied_sign_in_again",
	"data cleared sign in again":            "settings.error.data_cleared_sign_in_again",
	"devices signed out sign in again":      "settings.error.devices_signed_out_sign_in_again",
	"session changed nothing done":          "settings.error.session_changed_nothing_done",
	// The password-change and TOTP enable/disable counterparts of the two keys
	// above (WEB-85): a password change or a TOTP toggle bumped
	// AuthSessionVersion and committed, but the follow-up re-mint of this
	// device's session failed. A revocation that raced the write is refused by
	// the write itself, commits nothing, and keeps "failed to create session".
	// Same reasoning as above: "failed to create session" would be
	// false here, since the change already landed. The TOTP pair rides the flat
	// error.totp_* namespace rather than settings.error.*, matching the other
	// TOTP-route specs (totp_invalid_code, totp_session_expired,
	// totp_internal_error) they answer alongside.
	"password changed sign in again":    "settings.error.password_changed_sign_in_again",
	"two factor enabled sign in again":  "error.totp_enabled_sign_in_again",
	"two factor disabled sign in again": "error.totp_disabled_sign_in_again",
}

var settingsStatusTranslationKeys = map[string]string{
	"password_changed":           "settings.success.password_changed",
	"local_password_set":         "settings.success.local_password_set",
	"cycle_updated":              "settings.success.cycle_updated",
	"reminders_updated":          "settings.success.reminders_updated",
	"interface_updated":          "settings.success.interface_updated",
	"tracking_updated":           "settings.success.tracking_updated",
	"webhook_updated":            "settings.success.webhook_updated",
	"webhook_removed":            "settings.success.webhook_removed",
	"webhook_updated_labels_off": "settings.success.webhook_updated_labels_off",
	"webhook_removed_labels_off": "settings.success.webhook_removed_labels_off",
	"webhook_test_delivered":     "settings.success.webhook_test_delivered",
	"calendar_feed_generated":    "settings.success.calendar_feed_generated",
	"calendar_feed_rotated":      "settings.success.calendar_feed_rotated",
	"calendar_feed_revoked":      "settings.success.calendar_feed_revoked",
	"cycle_day_reminder_added":   "settings.success.cycle_day_reminder_added",
	"cycle_day_reminder_saved":   "settings.success.cycle_day_reminder_saved",
	"cycle_day_reminder_removed": "settings.success.cycle_day_reminder_removed",
	"profile_updated":            "settings.success.profile_updated",
	"profile_name_cleared":       "settings.success.profile_name_cleared",
	"data_cleared":               "settings.success.data_cleared",
	"session_revoked":            "settings.success.session_revoked",
	"sessions_revoked":           "settings.success.sessions_revoked",
	"oidc_identity_linked":       "settings.success.oidc_identity_linked",
	"oidc_link_cancelled":        "settings.success.oidc_link_cancelled",
	"oidc_identity_unlinked":     "settings.success.oidc_identity_unlinked",
	"symptom_created":            "settings.symptoms.success.created",
	"symptom_updated":            "settings.symptoms.success.updated",
	"symptom_hidden":             "settings.symptoms.success.hidden",
	"symptom_restored":           "settings.symptoms.success.restored",
	// The two 2FA verdicts point at copy that already existed rather than at a
	// new pair of settings.success.* strings: settings.2fa.enabled_status and
	// settings.2fa.disabled_status are exactly what the HTMX arms of
	// VerifyTOTP2FAEnrollment and DisableTOTP2FA render inline, so both
	// transports say the same sentence in all six languages. What they could
	// NOT do is ride the flash as themselves — a page that pops the flash
	// resolves it through SettingsStatusTranslationKey, which answers "" for
	// anything that is not a status slug, and an empty answer renders an empty
	// banner. Regression:
	// api.TestTOTPEnrollmentConfirmationRendersOnTheRedirectTarget.
	"two_factor_enabled":  "settings.2fa.enabled_status",
	"two_factor_disabled": "settings.2fa.disabled_status",
	// A disable confirmed with the recovery code spent that code; the copy
	// says so on both transports, as the pair above does.
	"two_factor_disabled_recovery_code_used": "settings.2fa.disabled_recovery_code_used_status",
}

func AuthErrorTranslationKey(message string) string {
	key, ok := authErrorTranslationKeys[strings.ToLower(strings.TrimSpace(message))]
	if !ok {
		return ""
	}
	return key
}

func SettingsStatusTranslationKey(status string) string {
	key, ok := settingsStatusTranslationKeys[strings.ToLower(strings.TrimSpace(status))]
	if !ok {
		return ""
	}
	return key
}

func LocalizedSymptomFrequencySummary(language string, count int, days int) string {
	lang := strings.ToLower(strings.TrimSpace(language))
	if lang == "ru" {
		return fmt.Sprintf("%d %s (за %d %s)",
			count,
			russianPluralForm(count, "раз", "раза", "раз"),
			days,
			russianPluralForm(days, "день", "дня", "дней"),
		)
	}
	if lang == "es" {
		countWord := "veces"
		if count == 1 {
			countWord = "vez"
		}
		dayWord := "días"
		if days == 1 {
			dayWord = "día"
		}
		return fmt.Sprintf("%d %s (en %d %s)", count, countWord, days, dayWord)
	}
	if lang == "de" {
		dayWord := "Tagen"
		if days == 1 {
			dayWord = "Tag"
		}
		return fmt.Sprintf("%d Mal (an %d %s)", count, days, dayWord)
	}
	if lang == "fr" {
		// "fois" is invariant in French — the same word for one and many — so
		// there is no singular form to select here, unlike the es/it/en arms.
		countWord := "fois"
		dayWord := "jours"
		if days == 1 {
			dayWord = "jour"
		}
		return fmt.Sprintf("%d %s (en %d %s)", count, countWord, days, dayWord)
	}

	if lang == "da" {
		countWord := "gange"
		if count == 1 {
			countWord = "gang"
		}
		dayWord := "dage"
		if days == 1 {
			dayWord = "dag"
		}
		return fmt.Sprintf("%d %s (på %d %s)", count, countWord, days, dayWord)
	}

	if lang == "it" {
		countWord := "volte"
		if count == 1 {
			countWord = "volta"
		}
		dayWord := "giorni"
		if days == 1 {
			dayWord = "giorno"
		}
		return fmt.Sprintf("%d %s (in %d %s)", count, countWord, days, dayWord)
	}

	if lang == "ms" {
		// Malay does not inflect a noun for number — "kali" and "hari" are the
		// same word after one and after many — so there is no singular form to
		// select here, unlike the es/it/en arms above.
		return fmt.Sprintf("%d kali (dalam %d hari)", count, days)
	}

	countWord := "times"
	if count == 1 {
		countWord = "time"
	}
	dayWord := "days"
	if days == 1 {
		dayWord = "day"
	}
	return fmt.Sprintf("%d %s (in %d %s)", count, countWord, days, dayWord)
}

// russianPluralForm picks the Russian one/few/many wording for value. The CLDR
// rule itself lives once, in i18n.PluralCategory — this is only the mapping
// from a category to the caller's three literals, so a correction to Russian
// pluralization has a single home and cannot be made on one copy alone.
func russianPluralForm(value int, one string, few string, many string) string {
	switch i18n.PluralCategory(i18n.LangRU, value) {
	case "one":
		return one
	case "few":
		return few
	default:
		return many
	}
}
