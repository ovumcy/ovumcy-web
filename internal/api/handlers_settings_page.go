package api

import "github.com/gofiber/fiber/v3"

func (handler *Handler) ShowSettings(c fiber.Ctx) error {
	user, handled, err := handler.currentUserOrRedirectToLogin(c)
	if err != nil {
		return err
	}
	if handled {
		return nil
	}

	data, err := handler.buildSettingsPageData(c, user)
	if err != nil {
		return handler.respondMappedError(c, settingsLoadErrorSpec())
	}
	// Same source as the sign-in line: Fiber's trust-aware host, escaped by the template.
	data["InstanceHost"] = c.Host()

	return handler.render(c, "settings", data)
}
