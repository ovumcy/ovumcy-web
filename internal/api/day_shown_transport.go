package api

import (
	"errors"
	"strconv"
	"strings"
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
	// symptomShownField names, once per symptom the form offers, the name it was
	// shown under: "<id>.<services.SymptomNameShown>".
	symptomShownField = "shown_symptom"
	// symptomsRenamedHeader names the symptoms a save was refused for
	// (services.ErrDaySymptomRenamed), comma separated ids. The page cannot tell
	// them by reading the day again: a symptom missing there may only be archived.
	symptomsRenamedHeader = "X-Ovumcy-Symptoms-Renamed"
	// deleteHiddenField lists the kinds of hidden data the delete question named
	// (services.HiddenDayKinds), comma separated.
	deleteHiddenField = "delete_hidden"
)

// parseShownSymptoms reads the names a page showed its symptoms under, nil when
// the request carries none. A damaged value names nothing, so a write that
// changes its symptom is refused rather than let through.
func parseShownSymptoms(c fiber.Ctx) map[uint]string {
	values := formBodyValues(c, symptomShownField)
	if len(values) == 0 {
		return nil
	}
	shown := make(map[uint]string, len(values))
	for _, value := range values {
		id, name, _ := strings.Cut(value, ".")
		if parsed, err := parseRequestUint(id); err == nil {
			shown[parsed] = name
		}
	}
	return shown
}

// setDayShownHeader sends nothing when the page keeps the fingerprint it has.
func setDayShownHeader(c fiber.Ctx, shown *services.PageDayShown) {
	if shown != nil && shown.Next != "" {
		c.Set(dayShownHeader, shown.Next)
	}
}

// setRefusedDayWriteHeaders prepares the answer to a refused day write. A
// refused un-tick carries the question the toggle asks now and the fingerprint
// that answers it, so the open form can ask it instead of repeating the old one.
// A save refused for renamed symptoms names them.
func (handler *Handler) setRefusedDayWriteHeaders(c fiber.Ctx, request upsertDayRequest, err error) {
	if !isHTMX(c) {
		return
	}
	switch {
	case errors.Is(err, services.ErrDayPeriodOffChanged):
		handler.setCurrentPeriodOffHeaders(c, request.user, request.day, request.location)
		setDayShownHeader(c, request.shown)
	case errors.Is(err, services.ErrDaySymptomRenamed):
		c.Set(symptomsRenamedHeader, joinSymptomIDs(request.shown.Renamed))
	}
}

func joinSymptomIDs(ids []uint) string {
	parts := make([]string, len(ids))
	for index, id := range ids {
		parts[index] = strconv.FormatUint(uint64(id), 10)
	}
	return strings.Join(parts, ",")
}

// setCurrentPeriodOffHeaders sends the question the day's period toggle asks
// now. Only the un-tick of a ticked day is refused this way, and the stored
// start can tick a day that has no row, so the day is not read again. When the
// effect cannot be resolved no header goes out, and the form keeps the question
// it has.
func (handler *Handler) setCurrentPeriodOffHeaders(c fiber.Ctx, user *models.User, day time.Time, location *time.Location) {
	ticked := models.DailyLog{IsPeriod: true}
	if effect, err := handler.dayService.ResolvePeriodOff(c.Context(), user, ticked, day, handler.clockNow().In(location), location); err == nil {
		handler.setPeriodOffConfirmHeader(c, effect)
	}
}
