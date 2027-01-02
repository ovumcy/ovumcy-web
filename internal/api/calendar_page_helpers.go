package api

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) buildCalendarViewData(ctx context.Context, user *models.User, language string, messages map[string]string, now time.Time, monthStart time.Time, selectedDate string, bounds services.CalendarMonthBounds, location *time.Location) (fiber.Map, error) {
	viewData, err := handler.calendarViewService.BuildCalendarPageViewData(ctx, user, language, now, monthStart, selectedDate, bounds, location)
	if err != nil {
		return nil, err
	}

	days := handler.buildCalendarDays(viewData.DayStates)
	formAccount, err := handler.dayFormAccountBinding(user)
	if err != nil {
		return nil, err // codecov:ignore -- NewHandler refuses an empty secret and a signed-in user has a non-zero id
	}

	data := fiber.Map{
		"Title":                             localizedPageTitle(messages, "meta.title.calendar", "Ovumcy | Calendar") + " | " + viewData.MonthLabel,
		"CurrentUser":                       user,
		"MonthLabel":                        viewData.MonthLabel,
		"MonthValue":                        viewData.MonthValue,
		"PrevMonth":                         viewData.PrevMonth,
		"NextMonth":                         viewData.NextMonth,
		"SelectedDate":                      viewData.SelectedDate,
		"CalendarDays":                      days,
		"WeekdayKeys":                       viewData.WeekdayKeys,
		"Today":                             viewData.TodayISO,
		"Stats":                             viewData.Stats,
		"PredictionExplanationPrimaryKey":   viewData.PredictionExplanationPrimaryKey,
		"PredictionExplanationPrimaryCount": viewData.PredictionExplanationPrimaryCount,
		"PredictionExplanationPrimaryDate":  viewData.PredictionExplanationPrimaryDate,
		"PredictionExplanationSecondaryKey": viewData.PredictionExplanationSecondaryKey,
		"HasPredictionExplanationPrimary":   viewData.HasPredictionExplanationPrimary,
		"HasPredictionExplanationSecondary": viewData.HasPredictionExplanationSecondary,
		"LateCycle":                         viewData.LateCycle,
		"CycleStartMissing":                 viewData.CycleStartMissing,
		"IsOwner":                           viewData.IsOwner,
		"CalendarLegend":                    viewData.Legend,
		"DayFormAccount":                    formAccount,
	}
	return data, nil
}
