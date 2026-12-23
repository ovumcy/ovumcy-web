package api

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// mapImportError maps ImportService domain errors to transport specs. A restore
// either succeeds or fails as a whole, so every case is a global (not
// form-field-scoped) error. Stable keys are consumed by the settings JS to pick
// a localized message; they must not carry PII (the payload is the owner's own
// health data and is never echoed back).
func mapImportError(err error) APIErrorSpec {
	if spec, refused := ownerSessionRefusalSpec(err); refused {
		return spec
	}
	switch {
	case errors.Is(err, services.ErrImportMalformed):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "invalid import file")
	case errors.Is(err, services.ErrImportTooLarge):
		return globalErrorSpec(fiber.StatusRequestEntityTooLarge, APIErrorCategoryValidation, "import file too large")
	case errors.Is(err, services.ErrImportFutureObservation):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "import file records a future day")
	case errors.Is(err, services.ErrImportTooManyCustomSymptoms):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "import file names too many new symptoms")
	case errors.Is(err, services.ErrImportTooManyDays):
		return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "import file exceeds the day limit")
	default:
		return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to import data")
	}
}
