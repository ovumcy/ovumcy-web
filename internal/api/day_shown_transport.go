package api

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// dayShownField is the optional form field a rendered day form posts back: what
// the form was shown (services.DayShown). dayShownHeader answers an accepted
// HTMX save with the fingerprint the page holds from then on, since both day
// forms stay open after a save.
const (
	dayShownField  = "shown_day"
	dayShownHeader = "X-Ovumcy-Day-Shown"
)

// setDayShownHeader sends nothing when the page keeps the fingerprint it has.
func setDayShownHeader(c fiber.Ctx, shown *services.PageDayShown) {
	if shown != nil && shown.Next != "" {
		c.Set(dayShownHeader, shown.Next)
	}
}

// setRefusedDayWriteHeaders prepares the answer to a refused day write. A
// refused un-tick carries the question the toggle asks now and the fingerprint
// that answers it, so the open form can ask it instead of repeating the old one.
func (handler *Handler) setRefusedDayWriteHeaders(c fiber.Ctx, request upsertDayRequest, err error) {
	if isHTMX(c) && errors.Is(err, services.ErrDayPeriodOffChanged) {
		handler.setCurrentPeriodOffHeaders(c, request.user, request.day, request.location)
		setDayShownHeader(c, request.shown)
	}
}

// setCurrentPeriodOffHeaders sends the question the stored day's period toggle
// asks now. When it cannot be read no header goes out, and the form keeps the
// question it has.
func (handler *Handler) setCurrentPeriodOffHeaders(c fiber.Ctx, user *models.User, day time.Time, location *time.Location) {
	entry, err := handler.dayService.FetchLogByDate(c.Context(), user.ID, day, location)
	if err != nil {
		return // codecov:ignore -- the refused write read this row a moment ago
	}
	if effect, err := handler.dayService.ResolvePeriodOff(c.Context(), user, entry, day, handler.clockNow().In(location), location); err == nil {
		handler.setPeriodOffConfirmHeader(c, effect)
	}
}
