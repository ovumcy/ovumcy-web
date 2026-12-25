package api

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// mapOnboardingStep1SaveError answers a failed step-1 write. A stored start
// that changed after the page showed it is a 409: nothing was written, and a
// reload shows the start that is stored now.
func mapOnboardingStep1SaveError(err error) APIErrorSpec {
	if errors.Is(err, services.ErrOnboardingStartChanged) {
		return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "onboarding start changed elsewhere")
	}
	return ownerSessionRefusalOrSpec(err, onboardingSaveStepErrorSpec())
}

func onboardingValidationErrorSpec(key string) APIErrorSpec {
	return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, key)
}

func onboardingSaveStepErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to save onboarding step")
}

func onboardingStepsRequiredErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusBadRequest, APIErrorCategoryValidation, "complete onboarding steps first")
}

func onboardingFinishErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusInternalServerError, APIErrorCategoryInternal, "failed to finish onboarding")
}
