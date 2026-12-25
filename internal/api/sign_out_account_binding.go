package api

import "github.com/gofiber/fiber/v3"

// signOutOtherAccountErrorSpec refuses a sign-out sent by a page that was
// rendered for another account than the one now signed in: the session cookie
// is browser-wide, so that page would otherwise end every session of an account
// it never showed.
func signOutOtherAccountErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "sign out form account changed")
}

// signOutNamesAnotherAccount reports whether a sign-out carries an account
// binding that is not the signed-in account's. A sign-out carrying none passes
// whatever sent it: unlike a write, refusing it would leave a session open that
// someone asked to end.
func (handler *Handler) signOutNamesAnotherAccount(c fiber.Ctx) bool {
	user, ok := currentUser(c)
	return ok && dayFormBindingRefused(handler.dayFormBinder(), user, presentedDayFormAccountBindings(c), false)
}

// respondSignOutOfAnotherAccount answers that refusal. A browser gets a page
// that says nobody was signed out and carries a sign-out of the account signed
// in now, so a shared device can still be left signed out from where it is.
func (handler *Handler) respondSignOutOfAnotherAccount(c fiber.Ctx, spec APIErrorSpec) error {
	if acceptsJSON(c) || isHTMX(c) || !acceptsHTMLPage(c) {
		return handler.respondMappedError(c, spec)
	}
	handler.ensureRequestMessages(c)
	return handler.sendRefusalPage(c, spec, "/settings", true)
}
