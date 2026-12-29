package api

type credentialsInput struct {
	Email           string `json:"email" form:"email"`
	Password        string `json:"password" form:"password"`
	ConfirmPassword string `json:"confirm_password" form:"confirm_password"`
	RememberMe      bool   `json:"remember_me" form:"remember_me"`
	Consent         string `json:"consent" form:"consent"`
	SetupCode       string `json:"setup_code" form:"setup_code"`
}

// dayPayload is the transport shape of a day save. ConfirmCycleStart carries
// the answer to the inline cycle-start question the HTML day form asks beside
// the period toggle; it is read from the form body only and stays out of the
// published v1 JSON body (`json:"-"`), which keeps marking a cycle start over
// JSON the dedicated POST /api/v1/days/:date/cycle-start endpoint's job.
// PeriodFromStoredStart is form-only the same way: the hidden
// period_from_stored_start field a day form posts when its period tick came
// from the stored onboarding start on a date without a row, so un-ticking it
// withdraws that start (services.DayEntryInput.PeriodFromStoredStart).
type dayPayload struct {
	IsPeriod              bool `json:"is_period"`
	ConfirmCycleStart     bool `json:"-"`
	CycleStartAskedOnPage bool `json:"-"`
	PeriodFromStoredStart bool `json:"-"`

	Flow            string   `json:"flow"`
	Mood            int      `json:"mood"`
	SexActivity     string   `json:"sex_activity"`
	BBT             *float64 `json:"bbt"`
	BBTExcluded     bool     `json:"bbt_excluded"`
	BBTTime         string   `json:"bbt_time"`
	BBTTimeMinutes  *int     `json:"-"`
	BBTSite         string   `json:"bbt_site"`
	NewThermometer  bool     `json:"new_thermometer"`
	CervicalMucus   string   `json:"cervical_mucus"`
	MucusSensation  string   `json:"mucus_sensation"`
	MucusAppearance string   `json:"mucus_appearance"`
	PregnancyTest   string   `json:"pregnancy_test"`
	LHTest          string   `json:"lh_test"`
	CycleFactorKeys []string `json:"cycle_factor_keys"`
	SymptomIDs      []uint   `json:"symptom_ids"`
	Notes           string   `json:"notes"`
}

type symptomPayload struct {
	Name  string `json:"name" form:"name"`
	Icon  string `json:"icon" form:"icon"`
	Color string `json:"color" form:"color"`
	// BaseName and BaseIcon are what an edit form showed; absent from a caller
	// that rendered no page (services.SymptomShown). Create ignores them.
	BaseName *string `json:"base_name" form:"base_name"`
	BaseIcon *string `json:"base_icon" form:"base_icon"`
}

type totpChallengeInput struct {
	Code string `json:"code" form:"code"`
}

// totpEnrollmentInput carries, beside the code, the id of the setup page it
// was typed into; a client that does not read the page leaves SetupID empty.
type totpEnrollmentInput struct {
	Code    string `json:"code" form:"code"`
	SetupID string `json:"setup_id" form:"setup_id"`
}

// forgotPasswordInput carries both step-1 (email only) and step-2 (email +
// recovery code + the account's CURRENT password) submissions of
// POST /api/v1/password-resets. Password is the account's existing password,
// never a new one: the recovery code substitutes for the second factor, not for
// the first (docs/SECURITY_INVARIANTS.md → Password recovery).
type forgotPasswordInput struct {
	Email        string `json:"email" form:"email"`
	RecoveryCode string `json:"recovery_code" form:"recovery_code"`
	Password     string `json:"password" form:"password"`
}

type resetPasswordInput struct {
	Password        string `json:"password" form:"password"`
	ConfirmPassword string `json:"confirm_password" form:"confirm_password"`
}

type changePasswordInput struct {
	CurrentPassword string `json:"current_password" form:"current_password"`
	NewPassword     string `json:"new_password" form:"new_password"`
	ConfirmPassword string `json:"confirm_password" form:"confirm_password"`
}

type profileSettingsInput struct {
	DisplayName string `json:"display_name" form:"display_name"`
	// What the caller was shown; optional.
	BaseDisplayName *string `json:"base_display_name"`
}

type interfaceSettingsInput struct {
	Language string `json:"language" form:"language"`
	Theme    string `json:"theme" form:"theme"`
	// What the caller was shown, and the account's language then; optional.
	BaseLanguage       *string `json:"base_language"`
	BaseLanguageStored *string `json:"base_language_stored"`
}

// trackingSettingsInput is the published v1 JSON body of
// PATCH /api/v1/users/current/tracking. The three section toggles keep the
// stored, inverted spelling here because renaming a v1 field is a breaking
// change (CONTRIBUTING "API Stability Contract"); trackingUpdate converts them
// into the positive view model through the services conversion point, so the
// transport layer never performs the negation itself. The bundled HTML form
// posts the positive show_* fields instead — see parseTrackingSettingsInput.
type trackingSettingsInput struct {
	TrackBBT             bool   `json:"track_bbt" form:"track_bbt"`
	TemperatureUnit      string `json:"temperature_unit" form:"temperature_unit"`
	TrackCervicalMucus   bool   `json:"track_cervical_mucus" form:"track_cervical_mucus"`
	TrackLHTest          bool   `json:"track_lh_test" form:"track_lh_test"`
	TrackBBTDetails      bool   `json:"track_bbt_details" form:"track_bbt_details"`
	HideSexChip          bool   `json:"hide_sex_chip" form:"hide_sex_chip"`
	HideCycleFactors     bool   `json:"hide_cycle_factors" form:"hide_cycle_factors"`
	HideNotesField       bool   `json:"hide_notes_field" form:"hide_notes_field"`
	ShowHistoricalPhases bool   `json:"show_historical_phases" form:"show_historical_phases"`
	WeekStartsOn         string `json:"week_starts_on" form:"week_starts_on"`

	// What the caller was shown for each member; all optional.
	BaseTrackBBT             *bool   `json:"base_track_bbt"`
	BaseTemperatureUnit      *string `json:"base_temperature_unit"`
	BaseTrackCervicalMucus   *bool   `json:"base_track_cervical_mucus"`
	BaseTrackLHTest          *bool   `json:"base_track_lh_test"`
	BaseTrackBBTDetails      *bool   `json:"base_track_bbt_details"`
	BaseHideSexChip          *bool   `json:"base_hide_sex_chip"`
	BaseHideCycleFactors     *bool   `json:"base_hide_cycle_factors"`
	BaseHideNotesField       *bool   `json:"base_hide_notes_field"`
	BaseShowHistoricalPhases *bool   `json:"base_show_historical_phases"`
	BaseWeekStartsOn         *string `json:"base_week_starts_on"`
}

// webhookSettingsInput is the transport shape of the webhook-settings form
// (issue #124). URL is WRITE-ONLY: the settings page never renders the stored
// endpoint, so a blank URL means "leave the stored endpoint unchanged". The
// handler forwards these fields to WebhookSettingsService, which owns the
// keep/replace/remove semantics, validation, and encryption — the URL secret is
// never decrypted, re-encrypted, or logged in the transport layer.
type webhookSettingsInput struct {
	Enabled         bool   `json:"webhook_enabled" form:"webhook_enabled"`
	URL             string `json:"webhook_url" form:"webhook_url"`
	NotifyPeriod    bool   `json:"webhook_notify_period" form:"webhook_notify_period"`
	NotifyOvulation bool   `json:"webhook_notify_ovulation" form:"webhook_notify_ovulation"`
	RemoveURL       bool   `json:"webhook_remove_url" form:"webhook_remove_url"`
	// Shown is the fingerprint the rendered form posts back; optional.
	Shown string `json:"shown_webhook" form:"shown_webhook"`
}

type passwordProtectedSettingsInput struct {
	Password string `json:"password" form:"password"`
}

// disableTOTPInput is the 2FA disable confirmation: the account password and a
// second factor, either a current authenticator code or the recovery code.
type disableTOTPInput struct {
	Password string `json:"password" form:"password"`
	Code     string `json:"code" form:"code"`
}

// secondFactorCodeInput is the second factor a recovery-code regeneration
// carries beside its password when the account has 2FA on.
type secondFactorCodeInput struct {
	Code string `json:"code" form:"code"`
}

type timezoneSettingsInput struct {
	Timezone string `json:"timezone" form:"timezone"`
	// BaseTimezone is the stored zone the page was rendered with; absent from a
	// caller that rendered none.
	BaseTimezone *string `json:"base_timezone" form:"base_timezone"`
}

// reminderSettingsInput is the JSON body; the pointer tells an absent member
// from a chosen 0.
type reminderSettingsInput struct {
	ReminderLeadDays *int `json:"reminder_lead_days"`
	// What the caller was shown; optional.
	BaseReminderLeadDays *int `json:"base_reminder_lead_days"`
}
