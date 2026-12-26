package api

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// mapDayRangeError maps day-range parsing errors. Only the two per-field
// sentinels narrow the message; ErrDayRangeInvalid and an unknown error share
// the default, so the range verdict never depends on which of them arrived.
func mapDayRangeError(err error) APIErrorSpec {
	switch {
	case errors.Is(err, services.ErrDayRangeFromInvalid):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid from date")
	case errors.Is(err, services.ErrDayRangeToInvalid):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid to date")
	default:
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid range")
	}
}

// ownerSessionRefusalSpec answers a write the owner-session check refused (a
// clear-data or another revocation committed since the request authenticated)
// with the 401 AuthRequired gives a revoked session on an API path; a browser
// is sent to the sign-in page.
func ownerSessionRefusalSpec(err error) (APIErrorSpec, bool) {
	spec, refused := dayWriteOwnerSessionRefusalSpec(err)
	spec.signsOut = refused
	return spec, refused
}

// dayWriteOwnerSessionRefusalSpec is ownerSessionRefusalSpec for a day write:
// HTMX keeps the 401 fragment the day editor answers with a sign-in link in a
// new tab, so the entry being typed is not navigated away.
func dayWriteOwnerSessionRefusalSpec(err error) (APIErrorSpec, bool) {
	if errors.Is(err, services.ErrAuthSessionVersionChanged) {
		spec := unauthorizedErrorSpec()
		spec.sessionRevoked = true
		return spec, true
	}
	return APIErrorSpec{}, false
}

// ownerSessionRefusalOrSpec is ownerSessionRefusalSpec for a write whose every
// other failure has the one answer fallback.
func ownerSessionRefusalOrSpec(err error, fallback APIErrorSpec) APIErrorSpec {
	if spec, refused := ownerSessionRefusalSpec(err); refused {
		return spec
	}
	return fallback
}

func mapDayUpsertError(err error) APIErrorSpec {
	if spec, refused := dayWriteOwnerSessionRefusalSpec(err); refused {
		return spec
	}
	switch {
	case errors.Is(err, services.ErrManualCycleStartDateInvalid):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid cycle start day")
	case errors.Is(err, services.ErrDayPregnancyTestDateInvalid):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid pregnancy test day")
	case errors.Is(err, services.ErrManualCycleStartMarkOnTheDay):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "cycle start mark on the day")
	case errors.Is(err, services.ErrManualCycleStartReplaceRequired):
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "cycle start replace required")
	case errors.Is(err, services.ErrManualCycleStartConfirmationNeeded):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "cycle start confirmation required")
	case errors.Is(err, services.ErrDayEntryConflict):
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day changed elsewhere")
	case errors.Is(err, services.ErrDayFieldHidden):
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day field hidden")
	case errors.Is(err, services.ErrDaySymptomRenamed):
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day symptom renamed")
	case errors.Is(err, services.ErrCycleStartAnswerOutdated):
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "cycle start answer outdated")
	case errors.Is(err, services.ErrDaySaveReplaced):
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day save replaced")
	case errors.Is(err, services.ErrDayPeriodOffChanged):
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day period change needs review")
	case errors.Is(err, services.ErrStoredDayLimit):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "stored day limit reached")
	case errors.Is(err, services.ErrInvalidDayFlow):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid flow value")
	case errors.Is(err, services.ErrInvalidDayMood):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid mood value")
	case errors.Is(err, services.ErrInvalidDaySexActivity):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid sex activity value")
	case errors.Is(err, services.ErrInvalidDayBBT):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid bbt value")
	case errors.Is(err, services.ErrInvalidDayCervicalMucus):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid cervical mucus value")
	case errors.Is(err, services.ErrInvalidDayPregnancyTest):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid pregnancy test value")
	case errors.Is(err, services.ErrInvalidDayBBTTime):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid bbt time value")
	case errors.Is(err, services.ErrInvalidDayBBTSite):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid bbt site value")
	case errors.Is(err, services.ErrInvalidDayLHTest):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid lh test value")
	case errors.Is(err, services.ErrInvalidDayCycleFactors):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid cycle factor values")
	case errors.Is(err, services.ErrDayAutoFillLoadFailed),
		errors.Is(err, services.ErrDayAutoFillCheckFailed),
		errors.Is(err, services.ErrDayEntryLoadFailed):
		return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to load day")
	case errors.Is(err, services.ErrDayEntryCreateFailed):
		return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to create day")
	// The write failures (auto-fill apply, entry update) and an unrecognized
	// error share the default: the upsert is the last step either way, so the
	// owner is told the day could not be saved without the mapper claiming to
	// know which write failed.
	default:
		return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to update day")
	}
}

// mapDayDeleteError: apart from the owner-session refusal and the refusal of a
// delete from an outdated page, services.ErrDeleteDayFailed is the only failure
// the delete path reports, and an unrecognized error is answered the same way
// rather than by status granularity a client cannot use.
func mapDayDeleteError(err error) APIErrorSpec {
	if spec, refused := dayWriteOwnerSessionRefusalSpec(err); refused {
		return spec
	}
	if errors.Is(err, services.ErrDayDeleteChanged) {
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day changed before delete")
	}
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to delete day")
}

func invalidDateErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid date")
}

func invalidPayloadErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid payload")
}

func invalidSymptomIDsErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid symptom ids")
}

func invalidSymptomIDErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid symptom id")
}

func dayLogsFetchErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to fetch logs")
}

func dayFetchErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to fetch day")
}
