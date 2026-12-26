package api

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) buildSettingsViewData(c fiber.Ctx, user *models.User, flash FlashPayload) (fiber.Map, error) {
	messages := currentMessages(c)
	language := currentLanguage(c)
	location := handler.requestLocation(c)

	// A refusal flashed for the recovery block renders in that block's island,
	// so the banner's input is emptied for it.
	flashError := flash.SettingsError
	recoveryErrorKey := ""
	if flash.SettingsErrorTarget == flashTargetRecoveryCode && flash.SettingsError != "" && flash.SettingsSuccess == "" {
		recoveryErrorKey = recoveryErrorMessageKey(flash.SettingsError)
		flashError = ""
	}

	viewData, err := handler.settingsViewService.BuildSettingsPageViewData(
		c.Context(),
		user,
		language,
		services.SettingsViewInput{
			FlashSuccess: flash.SettingsSuccess,
			FlashError:   flashError,
		},
		handler.clockNow().In(location),
		location,
	)
	if err != nil {
		return nil, err
	}

	*user = viewData.CurrentUser

	// The cycle settings form and the restore carry the rendering account's
	// binding (RefuseSettingsFormFromAnotherAccount guards both routes).
	formAccount, err := handler.dayFormAccountBinding(user)
	if err != nil {
		return nil, err // codecov:ignore -- NewHandler refuses an empty secret and a signed-in user has a non-zero id
	}

	data := fiber.Map{
		"Title":          localizedPageTitle(messages, "meta.title.settings", "Ovumcy | Settings"),
		"CurrentUser":    user,
		"DayFormAccount": formAccount,
		// OIDCEnabled gates the "link an OIDC identity" card (issue #701): the
		// step-up it starts (StartOIDCIdentityLinkStepup) refuses immediately
		// when the provider is disabled, so hiding the control when it can only
		// ever fail is a display decision, not a second copy of that check.
		"OIDCEnabled": handler.oidcService != nil && handler.oidcService.Enabled(),
		// LocalPublicAuthEnabled is the instance mode (false under
		// OIDC_LOGIN_MODE=oidc_only). Recovery codes are consumed only by the
		// public recovery flow and local sign-in, both closed in that mode, so
		// the page neither offers to mint one nor promises them after a local
		// password is set; the password still confirms safety actions and 2FA.
		"LocalPublicAuthEnabled": handler.localPublicAuthEnabled(),
		"ErrorKey":               viewData.ErrorKey,
		"ChangePasswordErrorKey": viewData.ChangePasswordErrorKey,
		"RecoveryErrorKey":       recoveryErrorKey,
		"SuccessKey":             viewData.SuccessKey,
		"CycleLength":            viewData.CycleLength,
		"PeriodLength":           viewData.PeriodLength,
		"AutoPeriodFill":         viewData.AutoPeriodFill,
		"IrregularCycle":         viewData.IrregularCycle,
		"UnpredictableCycle":     viewData.UnpredictableCycle,
		"AgeGroup":               viewData.AgeGroup,
		"UsageGoal":              viewData.UsageGoal,
		"UsageGoalLabelKey":      services.UsageGoalTranslationKey(viewData.UsageGoal),
		"UsageGoalSummaryKey":    services.UsageGoalSummaryTranslationKey(viewData.UsageGoal),
		"ShownPeriodTip":         viewData.ShownPeriodTip,
		"TrackBBT":               viewData.TrackBBT,
		"TemperatureUnit":        viewData.TemperatureUnit,
		"TrackCervicalMucus":     viewData.TrackCervicalMucus,
		"TrackLHTest":            viewData.TrackLHTest,
		"TrackBBTDetails":        viewData.TrackBBTDetails,
		"ShowSexChip":            viewData.ShowSexChip,
		"ShowCycleFactors":       viewData.ShowCycleFactors,
		"ShowNotesField":         viewData.ShowNotesField,
		"ShowHistoricalPhases":   viewData.ShowHistoricalPhases,
		"WeekStartsOn":           viewData.WeekStartsOn,
		"ReminderLeadDays":       viewData.ReminderLeadDays,
		"LastPeriodStart":        viewData.LastPeriodStart,
		"LastPeriodStartStored":  viewData.LastPeriodStartStored,
		"StartDaysShown":         viewData.StartDaysShown,
		"TodayISO":               viewData.TodayISO,
		"CycleStartMinISO":       viewData.CycleStartMinISO,
	}

	// The egress account is projected only past the owner gate, and as ONE key.
	// The six flat keys it replaced were set unconditionally: a session that was
	// not this row's owner received the endpoint's configured flag, its host, and
	// the feed's configured flag as FALSE values rather than as absent ones, and a
	// false value is still an answer to a question that session may not ask.
	// Regression: TestSettingsViewDataNamesNoEgressKeyForANonOwner.
	if viewData.HasOwnerEgressLedger {
		data["Egress"] = buildSettingsEgressView(c, viewData.Egress, location)
	}

	if oidcEnabled, _ := data["OIDCEnabled"].(bool); oidcEnabled {
		linked, err := handler.oidcService.ListLinkedIdentities(c.Context(), user.ID)
		if err != nil {
			return nil, err
		}
		data["LinkedOIDCIdentities"] = buildSettingsLinkedIdentityRows(language, location, linked)
	}

	currentSessionID := ""
	if session, ok := currentAuthSession(c); ok && session != nil {
		currentSessionID = session.SessionID
	}
	sessions, err := handler.authService.ListAuthSessions(c.Context(), user.ID, user.AuthSessionVersion, currentSessionID, handler.clockNow())
	if err != nil {
		return nil, err
	}
	data["AuthSessions"] = buildSettingsAuthSessionRows(language, location, sessions)

	if viewData.HasOwnerExportViewState {
		data["ExportTotalEntries"] = viewData.Export.SummaryTotalEntries
		data["HasExportData"] = viewData.Export.HasData
		data["HasExportSummaryData"] = viewData.Export.SummaryHasData
		data["ExportDateFrom"] = viewData.Export.DefaultDateFrom
		data["ExportDateTo"] = viewData.Export.DefaultDateTo
		data["ExportRangeMin"] = viewData.Export.SelectableDateMin
		data["ExportRangeMax"] = viewData.Export.SelectableDateMax
		data["ExportSummaryDateFrom"] = viewData.Export.SummaryDateFrom
		data["ExportSummaryDateTo"] = viewData.Export.SummaryDateTo
		data["ExportDateFromDisplay"] = viewData.Export.SummaryDateFromDisplay
		data["ExportDateToDisplay"] = viewData.Export.SummaryDateToDisplay
	}

	if viewData.HasOwnerSymptomsView {
		data["ActiveCustomSymptoms"] = buildSettingsSymptomRows(viewData.Symptoms.ActiveCustomSymptoms, settingsSymptomRowState{}, func(source string) string {
			return localizedSettingsSymptomStatus(c, source)
		}, func(source string) string {
			return localizedSettingsSymptomError(c, source)
		})
		data["ArchivedCustomSymptoms"] = buildSettingsSymptomRows(viewData.Symptoms.ArchivedCustomSymptoms, settingsSymptomRowState{}, func(source string) string {
			return localizedSettingsSymptomStatus(c, source)
		}, func(source string) string {
			return localizedSettingsSymptomError(c, source)
		})
		data["HasCustomSymptoms"] = viewData.Symptoms.HasCustomSymptoms
		data["HasArchivedSymptoms"] = viewData.Symptoms.HasArchivedSymptoms
		data["SymptomStatusMessage"] = ""
		data["SymptomErrorMessage"] = ""
		data["SymptomDraftName"] = ""
		data["SymptomDraftIcon"] = defaultSymptomDraftIcon("")
		data["SymptomIconOptions"] = buildSettingsSymptomIconOptions("")
	}

	return data, nil
}

// settingsLinkedIdentityRow is one row of the "linked sign-in identities"
// list: the id the unlink form addresses, the issuer the owner signed in at,
// and when the link was made. The provider subject is deliberately absent — it
// is an opaque key, not something the owner recognises.
type settingsLinkedIdentityRow struct {
	ID           uint
	Issuer       string
	LinkedAtISO  string
	LinkedAtText string
}

// settingsAuthSessionRow is one signed-in device on the settings page. ID is the
// registry hash, which is inert: it names a row and opens no session.
type settingsAuthSessionRow struct {
	ID             string
	CreatedISO     string
	CreatedText    string
	LastSeenISO    string
	LastSeenText   string
	Remembered     bool
	CurrentDevice  bool
	CanBeSignedOut bool
}

func buildSettingsAuthSessionRows(language string, location *time.Location, sessions []services.AuthSessionView) []settingsAuthSessionRow {
	rows := make([]settingsAuthSessionRow, 0, len(sessions))
	for _, session := range sessions {
		created, lastSeen := session.CreatedAt, session.LastSeenAt
		createdISO, createdText := egressTimestampStrings(language, location, &created)
		lastSeenISO, lastSeenText := egressTimestampStrings(language, location, &lastSeen)
		rows = append(rows, settingsAuthSessionRow{
			ID: session.ID, CreatedISO: createdISO, CreatedText: createdText,
			LastSeenISO: lastSeenISO, LastSeenText: lastSeenText,
			Remembered: session.Remembered, CurrentDevice: session.CurrentOnIt,
			CanBeSignedOut: !session.CurrentOnIt,
		})
	}
	return rows
}

func buildSettingsLinkedIdentityRows(language string, location *time.Location, linked []services.LinkedOIDCIdentity) []settingsLinkedIdentityRow {
	rows := make([]settingsLinkedIdentityRow, 0, len(linked))
	for _, identity := range linked {
		linkedAt := identity.LinkedAt
		iso, text := egressTimestampStrings(language, location, &linkedAt)
		rows = append(rows, settingsLinkedIdentityRow{
			ID:           identity.ID,
			Issuer:       identity.Issuer,
			LinkedAtISO:  iso,
			LinkedAtText: text,
		})
	}
	return rows
}
