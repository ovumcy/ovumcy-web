package api

import "github.com/gofiber/fiber/v3"

type APIErrorCategory string

const (
	APIErrorCategoryValidation   APIErrorCategory = "validation"
	APIErrorCategoryNotFound     APIErrorCategory = "not_found"
	APIErrorCategoryConflict     APIErrorCategory = "conflict"
	APIErrorCategoryUnauthorized APIErrorCategory = "unauthorized"
	APIErrorCategoryForbidden    APIErrorCategory = "forbidden"
	APIErrorCategoryRateLimited  APIErrorCategory = "rate_limited"
	APIErrorCategoryTooLarge     APIErrorCategory = "too_large"
	APIErrorCategoryInternal     APIErrorCategory = "internal"
)

type APIErrorTarget string

const (
	APIErrorTargetGlobal       APIErrorTarget = "global"
	APIErrorTargetAuthForm     APIErrorTarget = "auth_form"
	APIErrorTargetSettingsForm APIErrorTarget = "settings_form"
)

type APIErrorSpec struct {
	Category APIErrorCategory
	Status   int
	Key      string
	Target   APIErrorTarget
	// sessionRevoked marks the owner-session refusal: a revocation committed
	// after the request authenticated. Its cookies are left alone: a response
	// that lands after a session re-issued in the same browser would retract the
	// fresh one, and the next request with the stale cookie clears it
	// (authenticateRequest). Not serialized: the envelope stays the plain 401.
	sessionRevoked bool
	// signsOut sends a revoked browser to the sign-in page
	// (respondSignedOutRefusal). Day writes leave it unset: their 401 fragment
	// keeps the unsaved entry on the page and offers sign-in in a new tab.
	signsOut bool
}

func globalErrorSpec(status int, category APIErrorCategory, key string) APIErrorSpec {
	return APIErrorSpec{
		Category: category,
		Status:   status,
		Key:      key,
		Target:   APIErrorTargetGlobal,
	}
}

func authFormErrorSpec(status int, category APIErrorCategory, key string) APIErrorSpec {
	return APIErrorSpec{
		Category: category,
		Status:   status,
		Key:      key,
		Target:   APIErrorTargetAuthForm,
	}
}

func settingsFormErrorSpec(status int, category APIErrorCategory, key string) APIErrorSpec {
	return APIErrorSpec{
		Category: category,
		Status:   status,
		Key:      key,
		Target:   APIErrorTargetSettingsForm,
	}
}

func (handler *Handler) respondGlobalMappedError(c fiber.Ctx, spec APIErrorSpec) error {
	return handler.apiError(c, spec)
}

func (handler *Handler) respondMappedError(c fiber.Ctx, spec APIErrorSpec) error {
	if spec.signsOut {
		// The spec its mapper built, not a fresh unauthorizedErrorSpec(): the
		// 401 stays reachable only from the owner-session mappers, which the
		// OpenAPI reachability walk reads per route.
		spec.signsOut = false
		// Only a page navigation can follow a redirect to /login. A script's
		// fetch names no text/html, follows the 303 to a 200 and would read the
		// refused write as saved, so it keeps the 401 envelope.
		if !isHTMX(c) && !acceptsHTMLPage(c) {
			return handler.apiError(c, spec)
		}
		return handler.respondSignedOutRefusal(c, spec)
	}
	switch spec.Target {
	case APIErrorTargetAuthForm:
		return handler.respondAuthError(c, spec)
	case APIErrorTargetSettingsForm:
		return handler.respondSettingsError(c, spec)
	default:
		return handler.apiError(c, spec)
	}
}
