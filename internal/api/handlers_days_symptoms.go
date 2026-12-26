package api

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) GetSymptoms(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.respondMappedError(c, unauthorizedErrorSpec())
	}
	symptoms, err := handler.symptomService.FetchSymptoms(c.Context(), user.ID)
	if err != nil {
		return handler.respondMappedError(c, symptomsFetchErrorSpec())
	}
	return c.JSON(newSymptomResponses(symptoms))
}

var (
	symptomCreateMutation  = healthMutationKind{action: "health.symptom_create", target: "symptom"}
	symptomUpdateMutation  = healthMutationKind{action: "health.symptom_update", target: "symptom"}
	symptomRestoreMutation = healthMutationKind{action: "health.symptom_restore", target: "symptom"}
	symptomArchiveMutation = healthMutationKind{action: "health.symptom_archive", target: "symptom"}
)

func (handler *Handler) CreateSymptom(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, symptomCreateMutation, unauthorizedErrorSpec())
	}

	payload := symptomPayload{}
	if err := c.Bind().Body(&payload); err != nil {
		spec := settingsInvalidInputErrorSpec()
		handler.logMutationError(c, symptomCreateMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{
			Draft: payload,
		})
	}

	symptom, err := handler.symptomService.CreateSymptomForUser(c.Context(), user.ID, payload.Name, payload.Icon, payload.Color)
	if err != nil {
		spec := mapSymptomCreateError(err)
		handler.logMutationError(c, symptomCreateMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{
			Draft: payload,
		})
	}

	handler.logMutationSuccess(c, symptomCreateMutation)

	if acceptsJSON(c) {
		return c.Status(fiber.StatusCreated).JSON(newSymptomResponse(symptom))
	}
	return handler.respondSymptomMutationSuccess(c, user, fiber.StatusCreated, "symptom_created", settingsSymptomSectionState{})
}

func (handler *Handler) UpdateSymptom(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, symptomUpdateMutation, unauthorizedErrorSpec())
	}

	id, err := parseRequestUint(c.Params("id"))
	if err != nil {
		spec := invalidSymptomIDErrorSpec()
		handler.logMutationError(c, symptomUpdateMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{})
	}

	payload := symptomPayload{}
	if err := c.Bind().Body(&payload); err != nil {
		spec := settingsInvalidInputErrorSpec()
		handler.logMutationError(c, symptomUpdateMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{
			Row: settingsSymptomRowState{
				SymptomID:      id,
				Draft:          payload,
				UseDraftValues: true,
			},
		})
	}

	symptom, err := handler.symptomService.UpdateSymptomFromPage(c.Context(), user.ID, id, payload.Name, payload.Icon, payload.Color,
		services.SymptomShown{Name: payload.BaseName, Icon: payload.BaseIcon})
	if err != nil {
		useDraftValues := true
		spec := mapSymptomUpdateError(err)
		if spec.Key == "symptom name is too long" {
			useDraftValues = false
		}
		handler.logMutationError(c, symptomUpdateMutation, spec)
		state := settingsSymptomSectionState{
			Row: settingsSymptomRowState{
				SymptomID:        id,
				Draft:            payload,
				UseDraftValues:   useDraftValues,
				ChangedElsewhere: errors.Is(err, services.ErrSymptomChangedElsewhere),
			},
		}
		// A form sent without JavaScript gets the page back in this answer, so
		// what was typed stays on screen beside the current values.
		if state.Row.ChangedElsewhere && !isHTMX(c) && !acceptsJSON(c) {
			return handler.renderSettingsWithRefusedSymptom(c, user, spec, state)
		}
		return handler.respondSymptomMutationError(c, user, spec, state)
	}

	handler.logMutationSuccess(c, symptomUpdateMutation)

	if acceptsJSON(c) {
		return c.JSON(newSymptomResponse(symptom))
	}
	return handler.respondSymptomMutationSuccess(c, user, fiber.StatusOK, "symptom_updated", settingsSymptomSectionState{
		Row: settingsSymptomRowState{SymptomID: id},
	})
}

// DeleteSymptom intentionally archives instead of erasing: the symptom is
// restorable from settings and its name persists until clear-data or
// account deletion (documented in docs/gdpr.md under Rectification).
func (handler *Handler) DeleteSymptom(c fiber.Ctx) error {
	return handler.archiveSymptom(c)
}

func (handler *Handler) RestoreSymptom(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, symptomRestoreMutation, unauthorizedErrorSpec())
	}

	id, err := parseRequestUint(c.Params("id"))
	if err != nil {
		spec := invalidSymptomIDErrorSpec()
		handler.logMutationError(c, symptomRestoreMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{})
	}
	if err := handler.symptomService.RestoreSymptomFromPage(c.Context(), user.ID, id, optionalFormBodyValue(c, "base_name")); err != nil {
		spec := mapSymptomRestoreError(err)
		handler.logMutationError(c, symptomRestoreMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{
			Row: settingsSymptomRowState{SymptomID: id},
		})
	}

	handler.logMutationSuccess(c, symptomRestoreMutation)

	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	return handler.respondSymptomMutationSuccess(c, user, fiber.StatusOK, "symptom_restored", settingsSymptomSectionState{
		Row: settingsSymptomRowState{SymptomID: id},
	})
}

func (handler *Handler) archiveSymptom(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, symptomArchiveMutation, unauthorizedErrorSpec())
	}

	id, err := parseRequestUint(c.Params("id"))
	if err != nil {
		spec := invalidSymptomIDErrorSpec()
		handler.logMutationError(c, symptomArchiveMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{})
	}
	if err := handler.symptomService.ArchiveSymptomFromPage(c.Context(), user.ID, id, optionalFormBodyValue(c, "base_name"), time.Now()); err != nil {
		spec := mapSymptomArchiveError(err)
		handler.logMutationError(c, symptomArchiveMutation, spec)
		return handler.respondSymptomMutationError(c, user, spec, settingsSymptomSectionState{
			Row: settingsSymptomRowState{SymptomID: id},
		})
	}

	handler.logMutationSuccess(c, symptomArchiveMutation)

	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}
	return handler.respondSymptomMutationSuccess(c, user, fiber.StatusOK, "symptom_hidden", settingsSymptomSectionState{
		Row: settingsSymptomRowState{SymptomID: id},
	})
}
