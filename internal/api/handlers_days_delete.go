package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var dayDeleteMutation = healthMutationKind{action: "health.day_delete", target: "day_entry"}

// DeleteDay handles DELETE /api/v1/days/:date. The optional "source" query
// param ("calendar" or "dashboard") selects which HTMX response shape the
// browser UI expects; programmatic clients can omit it and receive 204.
func (handler *Handler) DeleteDay(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, dayDeleteMutation, unauthorizedErrorSpec())
	}

	location := handler.requestLocation(c)
	day, err := services.ParseDayDate(c.Params("date"), location)
	if err != nil {
		return handler.failDayMutation(c, dayDeleteMutation, invalidDateErrorSpec())
	}
	order, ok := parseDaySaveOrder(c, true)
	if !ok {
		return handler.failDayMutation(c, dayDeleteMutation, invalidPayloadErrorSpec())
	}
	// shown_day is what the page asking for the delete showed, so a day written
	// since is kept; delete_hidden names the hidden data its question warned of.
	// A caller that sends no shown_day deletes unconditionally.
	if err := handler.dayService.DeleteShownDayEntry(services.WithSaveOrder(c.Context(), order), user.ID, day, formBodyValue(c, dayShownField), handler.clockNow().In(location), location, strings.Split(formBodyValue(c, deleteHiddenField), ",")...); err != nil {
		return handler.failDayMutation(c, dayDeleteMutation, mapDayDeleteError(err))
	}

	handler.logMutationSuccess(c, dayDeleteMutation)

	source := dayFormSource(c)
	if isHTMX(c) {
		c.Set("HX-Trigger", "calendar-day-updated")
		switch source {
		case "dashboard":
			c.Set("HX-Redirect", "/dashboard")
			return c.SendStatus(200)
		default:
			return handler.renderDayEditorPartial(c, user, day)
		}
	}

	if source == "dashboard" {
		return redirectOrJSON(c, "/dashboard")
	}
	if source == "calendar" && dayFormNavigation(c) {
		return redirectOrJSON(c, calendarDayPath(day))
	}
	return c.SendStatus(204)
}
