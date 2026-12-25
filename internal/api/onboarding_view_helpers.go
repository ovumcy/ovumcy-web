package api

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) buildOnboardingViewData(c fiber.Ctx, user *models.User, now time.Time, location *time.Location) fiber.Map {
	messages := currentMessages(c)
	state := services.BuildOnboardingViewState(user, c.Query("step"), now, location)

	lastPeriodStart := ""
	if state.LastPeriodStart != nil {
		lastPeriodStart = state.LastPeriodStart.Format("2006-01-02")
	}

	weekStart := services.OnboardingWeekStart(user.InterfaceLanguage, handler.onboardingAccountLanguage(c))

	return fiber.Map{
		"Title":           localizedPageTitle(messages, "meta.title.onboarding", "Ovumcy | Onboarding"),
		"CurrentUser":     user,
		"HideNavigation":  true,
		"OnboardingStep":  state.Step,
		"MinDate":         state.MinDate.Format("2006-01-02"),
		"MaxDate":         state.MaxDate.Format("2006-01-02"),
		"WeekStart":       weekStart,
		"WeekdayKeys":     services.WeekdayHeaderKeys(weekStart),
		"MonthNames":      services.LocalizedMonthNames(currentLanguage(c)),
		"LastPeriodStart": lastPeriodStart,
		"ShownStart":      services.OnboardingShownStart(user),
		"CycleLength":     state.CycleLength,
		"PeriodLength":    state.PeriodLength,
		"AutoPeriodFill":  state.AutoPeriodFill,
		"IrregularCycle":  state.IrregularCycle,
		"UsageGoal":       state.UsageGoal,
		// The skip is not stored; the no-JS redirect hands it to this page, which
		// puts it into the step-2 form. A start the account holds outranks it.
		"SkippedLastPeriod": state.Step == 2 && lastPeriodStart == "" && services.ParseBoolLike(c.Query(onboardingSkipFieldName)),
	}
}
