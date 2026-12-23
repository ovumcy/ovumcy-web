package api

import (
	"encoding/json"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) GetDays(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.respondMappedError(c, unauthorizedErrorSpec())
	}

	location := handler.requestLocation(c)
	from, to, err := services.ParseDayRange(c.Query("from"), c.Query("to"), location)
	if err != nil {
		return handler.respondMappedError(c, mapDayRangeError(err))
	}
	days, err := handler.viewerService.OpenDaysForViewer(c.Context(), user, from, to, location)
	if err != nil {
		return handler.respondMappedError(c, dayLogsFetchErrorSpec())
	}
	if err := handler.sendInParts(c, user.ID, days.Count(), jsonArrayParts(jsonArray{}, days.Next, encodeDay), func(error) {}); err != nil {
		return handler.respondMappedError(c, unsentAnswerSpec(err, dayLogsFetchErrorSpec()))
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSONCharsetUTF8)
	return nil
}

func encodeDay(entry models.DailyLog) ([]byte, error) {
	return json.Marshal(newDayResponse(entry))
}

func (handler *Handler) GetDay(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.respondMappedError(c, unauthorizedErrorSpec())
	}

	location := handler.requestLocation(c)
	day, err := services.ParseDayDate(c.Params("date"), location)
	if err != nil {
		return handler.respondMappedError(c, invalidDateErrorSpec())
	}
	logEntry, err := handler.viewerService.FetchLogByDateForViewer(c.Context(), user, day, location)
	if err != nil {
		return handler.respondMappedError(c, dayFetchErrorSpec())
	}

	return c.JSON(newDayResponse(logEntry))
}

func (handler *Handler) CheckDayExists(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.respondMappedError(c, unauthorizedErrorSpec())
	}

	location := handler.requestLocation(c)
	day, err := services.ParseDayDate(c.Params("date"), location)
	if err != nil {
		return handler.respondMappedError(c, invalidDateErrorSpec())
	}
	exists, err := handler.dayService.DayHasDataForDate(c.Context(), user.ID, day, location)
	if err != nil {
		return handler.respondMappedError(c, dayFetchErrorSpec())
	}

	if !exists {
		return c.SendStatus(fiber.StatusNotFound)
	}
	return c.SendStatus(fiber.StatusOK)
}
