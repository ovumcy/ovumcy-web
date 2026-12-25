package api

import (
	"maps"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) buildSettingsSymptomsSectionData(c fiber.Ctx, user *models.User, state settingsSymptomSectionState) (fiber.Map, error) {
	viewData, err := handler.settingsViewService.BuildSettingsSymptomsViewData(c.Context(), user)
	if err != nil {
		return nil, err
	}

	statusLocalizer := func(source string) string {
		return localizedSettingsSymptomStatus(c, source)
	}
	errorLocalizer := func(source string) string {
		return localizedSettingsSymptomError(c, source)
	}

	activeRows := buildSettingsSymptomRows(viewData.ActiveCustomSymptoms, state.Row, statusLocalizer, errorLocalizer)
	archivedRows := buildSettingsSymptomRows(viewData.ArchivedCustomSymptoms, state.Row, statusLocalizer, errorLocalizer)

	// A refusal for an id the card has no row for (another owner's, one that
	// never existed, a built-in) would otherwise render nowhere. The slot shows
	// only the localized refusal, never the id, so another owner's id reads the
	// same as one that never existed.
	refusalMessage := ""
	if state.Row.SymptomID != 0 && !settingsSymptomRowsInclude(activeRows, state.Row.SymptomID) && !settingsSymptomRowsInclude(archivedRows, state.Row.SymptomID) {
		refusalMessage = errorLocalizer(state.Row.ErrorMessage)
	}

	return fiber.Map{
		"ActiveCustomSymptoms":   activeRows,
		"ArchivedCustomSymptoms": archivedRows,
		"HasCustomSymptoms":      viewData.HasCustomSymptoms,
		"HasArchivedSymptoms":    viewData.HasArchivedSymptoms,
		"SymptomStatusMessage":   statusLocalizer(state.SuccessStatus),
		"SymptomErrorMessage":    errorLocalizer(state.ErrorMessage),
		"SymptomRefusalMessage":  refusalMessage,
		"SymptomDraftName":       sanitizeDraftName(state.Draft.Name),
		"SymptomDraftIcon":       defaultSymptomDraftIcon(state.Draft.Icon),
		"SymptomIconOptions":     buildSettingsSymptomIconOptions(state.Draft.Icon),
	}, nil
}

func (handler *Handler) respondSymptomMutationError(c fiber.Ctx, user *models.User, spec APIErrorSpec, state settingsSymptomSectionState) error {
	if spec.sessionRevoked {
		// The catalogue cannot render for a session that no longer exists.
		return handler.respondMappedError(c, spec)
	}
	if isHTMX(c) {
		handler.logValidationRefusal(c, spec)
		if state.Row.SymptomID != 0 {
			state.Row.ErrorMessage = spec.Key
		} else {
			state.ErrorMessage = spec.Key
			if spec.Key == "symptom name is too long" {
				state.Draft.Name = ""
			}
		}
		data, err := handler.buildSettingsSymptomsSectionData(c, user, state)
		if err != nil {
			return handler.respondMappedError(c, settingsLoadErrorSpec())
		}
		c.Status(fiber.StatusOK)
		return handler.renderPartial(c, "settings_symptoms_section", data)
	}

	if !acceptsJSON(c) {
		handler.logValidationRefusal(c, spec)
		handler.setFlashCookie(c, FlashPayload{SettingsError: spec.Key})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}
	return handler.respondMappedError(c, spec)
}

// renderSettingsWithRefusedSymptom answers with the whole settings page, under
// the refusal's status, its symptom card carrying the refused row.
func (handler *Handler) renderSettingsWithRefusedSymptom(c fiber.Ctx, user *models.User, spec APIErrorSpec, state settingsSymptomSectionState) error {
	handler.logValidationRefusal(c, spec)
	data, err := handler.buildSettingsPageData(c, user)
	if err != nil { // codecov:ignore -- storage failing between the refused write and this read
		return handler.respondMappedError(c, settingsLoadErrorSpec()) // codecov:ignore
	}
	state.Row.ErrorMessage = spec.Key
	section, err := handler.buildSettingsSymptomsSectionData(c, user, state)
	if err != nil { // codecov:ignore -- storage failing between the refused write and this read
		return handler.respondMappedError(c, settingsLoadErrorSpec()) // codecov:ignore
	}
	maps.Copy(data, section)
	data["InstanceHost"] = c.Host()
	// Not the request's own path, an API route: the privacy link leads back to it.
	data["CurrentPath"] = "/settings"
	c.Status(spec.Status)
	return handler.render(c, "settings", data)
}

func (handler *Handler) respondSymptomMutationSuccess(c fiber.Ctx, user *models.User, statusCode int, successStatus string, state settingsSymptomSectionState) error {
	if isHTMX(c) {
		if state.Row.SymptomID != 0 {
			state.Row.SuccessStatus = successStatus
		} else {
			state.SuccessStatus = successStatus
		}
		data, err := handler.buildSettingsSymptomsSectionData(c, user, settingsSymptomSectionState{
			SuccessStatus: state.SuccessStatus,
			Row:           state.Row,
		})
		if err != nil {
			return handler.respondMappedError(c, settingsLoadErrorSpec())
		}
		c.Status(fiber.StatusOK)
		return handler.renderPartial(c, "settings_symptoms_section", data)
	}

	if !acceptsJSON(c) {
		handler.setFlashCookie(c, FlashPayload{SettingsSuccess: successStatus})
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}

	return c.SendStatus(statusCode)
}

func localizedSettingsSymptomError(c fiber.Ctx, source string) string {
	source = strings.TrimSpace(source)
	if source == "" {
		return ""
	}

	messages := currentMessages(c)
	if key := services.AuthErrorTranslationKey(source); key != "" {
		if localized, translated := lookupMessage(messages, key); translated {
			return localized
		}
	}
	return source
}

func localizedSettingsSymptomStatus(c fiber.Ctx, status string) string {
	status = strings.TrimSpace(status)
	if status == "" {
		return ""
	}

	messages := currentMessages(c)
	if key := services.SettingsStatusTranslationKey(status); key != "" {
		if localized, translated := lookupMessage(messages, key); translated {
			return localized
		}
	}
	return status
}

func defaultSymptomDraftIcon(raw string) string {
	icon := strings.TrimSpace(raw)
	if icon == "" {
		return "✨"
	}
	return icon
}
