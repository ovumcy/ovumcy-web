package api

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func (handler *Handler) buildDashboardViewData(ctx context.Context, user *models.User, language string, messages map[string]string, now time.Time, location *time.Location) (fiber.Map, error) {
	viewData, err := handler.dashboardViewService.BuildDashboardViewData(ctx, user, language, now, location)
	if err != nil {
		return nil, err
	}
	bbtView := buildBBTFieldViewData(messages, language, user.TemperatureUnit)
	formAccount, err := handler.dayFormAccountBinding(user)
	if err != nil {
		return nil, err // codecov:ignore -- NewHandler refuses an empty secret and a signed-in user has a non-zero id
	}

	data := fiber.Map{
		"Title":                                 localizedPageTitle(messages, "meta.title.dashboard", "Ovumcy | Dashboard"),
		"CurrentUser":                           user,
		"OnceTips":                              services.PendingOnceTipsFor(user),
		"Stats":                                 viewData.Stats,
		"CycleHero":                             viewData.CycleHero,
		"CycleDayReference":                     viewData.CycleContext.CycleDayReference,
		"CycleDayWarning":                       viewData.CycleContext.CycleDayWarning,
		"LateCycle":                             viewData.CycleContext.LateCycle,
		"CycleStartMissing":                     viewData.CycleContext.CycleStartMissing,
		"CycleDataStale":                        viewData.CycleContext.CycleDataStale,
		"PredictionDisabled":                    viewData.CycleContext.PredictionDisabled,
		"DisplayNextPeriodStart":                viewData.CycleContext.DisplayNextPeriodStart,
		"DisplayNextPeriodEnd":                  viewData.CycleContext.DisplayNextPeriodEnd,
		"DisplayNextPeriodRangeStart":           viewData.CycleContext.DisplayNextPeriodRangeStart,
		"DisplayNextPeriodRangeEnd":             viewData.CycleContext.DisplayNextPeriodRangeEnd,
		"DisplayNextPeriodUseRange":             viewData.CycleContext.DisplayNextPeriodUseRange,
		"DisplayNextPeriodPrompt":               viewData.CycleContext.DisplayNextPeriodPrompt,
		"DisplayNextPeriodNeedsData":            viewData.CycleContext.DisplayNextPeriodNeedsData,
		"DisplayOvulationDate":                  viewData.CycleContext.DisplayOvulationDate,
		"DisplayOvulationRangeStart":            viewData.CycleContext.DisplayOvulationRangeStart,
		"DisplayOvulationRangeEnd":              viewData.CycleContext.DisplayOvulationRangeEnd,
		"DisplayOvulationUseRange":              viewData.CycleContext.DisplayOvulationUseRange,
		"DisplayOvulationNeedsData":             viewData.CycleContext.DisplayOvulationNeedsData,
		"DisplayOvulationConfirmed":             viewData.CycleContext.DisplayOvulationConfirmed,
		"DisplayOvulationExact":                 viewData.CycleContext.DisplayOvulationExact,
		"DisplayOvulationImpossible":            viewData.CycleContext.DisplayOvulationImpossible,
		"NextPeriodEstimatePaused":              viewData.CycleContext.NextPeriodEstimatePaused,
		"NextPeriodInPast":                      viewData.CycleContext.NextPeriodInPast,
		"OvulationInPast":                       viewData.CycleContext.OvulationInPast,
		"ShowReminderBanner":                    viewData.ReminderBanner.Show,
		"ReminderBannerTitleKey":                viewData.ReminderBanner.TitleKey,
		"ReminderBannerDaysUntil":               viewData.ReminderBanner.DaysUntil,
		"ReminderBannerCountable":               viewData.ReminderBanner.Countable,
		"ReminderBannerApproximate":             viewData.ReminderBanner.Approximate,
		"TemperatureShiftBanner":                viewData.TemperatureShiftBanner,
		"Today":                                 viewData.Today.Format("2006-01-02"),
		"TodayDateRaw":                          viewData.Today,
		"Yesterday":                             viewData.Yesterday.Format("2006-01-02"),
		"YesterdayMonth":                        viewData.YesterdayMonth,
		"FormattedDate":                         viewData.FormattedDate,
		"TodayEntry":                            viewData.TodayEntry,
		"TodayPeriodFromStoredStart":            viewData.TodayPeriodFromStoredStart,
		"TodayLog":                              viewData.TodayLog,
		"TodayHasData":                          viewData.TodayHasData,
		"TodayEntryExists":                      viewData.TodayEntryExists,
		"Symptoms":                              viewData.Symptoms,
		"PrimarySymptoms":                       viewData.PrimarySymptoms,
		"ExtraSymptoms":                         viewData.ExtraSymptoms,
		"HasExtraSymptoms":                      viewData.HasExtraSymptoms,
		"SelectedSymptomID":                     viewData.SelectedSymptomID,
		"CycleFactorKeys":                       services.SupportedDayCycleFactorKeys(),
		"SelectedCycleFactorKey":                services.DayCycleFactorKeySet(viewData.TodayLog.CycleFactorKeys),
		"ShowYesterdayJump":                     viewData.ShowYesterdayJump,
		"ShowSexChip":                           viewData.ShowSexChip,
		"ShowBBTField":                          viewData.ShowBBTField,
		"ShowCycleFactors":                      viewData.ShowCycleFactors,
		"ShowNotesField":                        viewData.ShowNotesField,
		"MoreFieldsOpen":                        viewData.MoreFieldsOpen,
		"ShowOvulationEstimate":                 viewData.ShowOvulationEstimate,
		"ShowFirstCycleBridge":                  viewData.ShowFirstCycleBridge,
		"ShowMoreCyclesBridge":                  viewData.ShowMoreCyclesBridge,
		"ShowFertilityStatus":                   viewData.ShowFertilityStatus,
		"ShowBBTInVisibleTier":                  viewData.ShowBBTInVisibleTier,
		"TemperatureUnit":                       bbtView.Unit,
		"TemperatureUnitSymbol":                 bbtView.Symbol,
		"TemperatureInputMin":                   bbtView.Min,
		"TemperatureInputMax":                   bbtView.Max,
		"TemperatureRangeHint":                  bbtView.RangeHint,
		"TemperatureRangeError":                 bbtView.RangeError,
		"ShowCervicalMucus":                     viewData.ShowCervicalMucus,
		"ShowLHTest":                            viewData.ShowLHTest,
		"ShowBBTDetails":                        viewData.ShowBBTDetails,
		"AllowManualCycleStart":                 viewData.AllowManualCycleStart,
		"ManualCycleStartConflictDate":          viewData.ManualCycleStartPolicy.ConflictDate,
		"ManualCycleStartConflict":              !viewData.ManualCycleStartPolicy.ConflictDate.IsZero(),
		"ManualCycleStartMarkOnTheDay":          viewData.ManualCycleStartPolicy.MarkOnTheDay,
		"ManualCycleStartConflictISO":           viewData.ManualCycleStartPolicy.ConflictDate.Format("2006-01-02"),
		"ManualCycleStartPreviousDate":          viewData.ManualCycleStartPolicy.PreviousStart,
		"ManualCycleStartShortGap":              viewData.ManualCycleStartPolicy.ShortGapDays,
		"ManualCycleStartPreviousISO":           viewData.ManualCycleStartPolicy.PreviousStart.Format("2006-01-02"),
		"ManualCycleStartPotentialImplantation": viewData.ManualCycleStartPolicy.PotentialImplantation,
		"ShowHighFertilityBadge":                viewData.ShowHighFertilityBadge,
		"ShowMissedDaysLink":                    viewData.ShowMissedDaysLink,
		"MissedDay":                             viewData.MissedDay.Format("2006-01-02"),
		"MissedDayMonth":                        viewData.MissedDay.Format("2006-01"),
		"ShowCycleStartSuggestion":              viewData.ShowCycleStartSuggestion,
		"ShowCycleStartQuestion":                viewData.ShowCycleStartQuestion,
		"TodayPeriodOff":                        viewData.TodayPeriodOff,
		"ShowSpottingCycleWarning":              viewData.ShowSpottingCycleWarning,
		"PredictionExplanationPrimaryKey":       viewData.PredictionExplanationPrimaryKey,
		"PredictionExplanationPrimaryCount":     viewData.PredictionExplanationPrimaryCount,
		"PredictionExplanationPrimaryDate":      viewData.PredictionExplanationPrimaryDate,
		"HighFertilityBadgeObserved":            viewData.HighFertilityBadgeObserved,
		"HighFertilityBadgeVariant":             viewData.HighFertilityBadgeVariant,
		"PredictionExplanationSecondaryKey":     viewData.PredictionExplanationSecondaryKey,
		"HasPredictionExplanationPrimary":       viewData.HasPredictionExplanationPrimary,
		"HasPredictionExplanationSecondary":     viewData.HasPredictionExplanationSecondary,
		"PredictionFactorHintKeys":              viewData.PredictionFactorHintKeys,
		"HasPredictionFactorHint":               viewData.HasPredictionFactorHint,
		"UsageGoalLabelKey":                     services.UsageGoalTranslationKey(user.UsageGoal),
		"UsageGoalSummaryKey":                   services.UsageGoalSummaryTranslationKey(user.UsageGoal),
		"UsageGoalAlternatives":                 services.AlternativeUsageGoals(user.UsageGoal),
		"IsOwner":                               viewData.IsOwner,
		"DayFormAccount":                        formAccount,
	}
	return data, nil
}

func (handler *Handler) buildDayEditorPartialData(ctx context.Context, user *models.User, language string, messages map[string]string, day time.Time, now time.Time, location *time.Location, editMode bool) (fiber.Map, error) {
	viewData, err := handler.dashboardViewService.BuildDayEditorViewData(ctx, user, language, day, now, location)
	if err != nil {
		return nil, err
	}
	bbtView := buildBBTFieldViewData(messages, language, user.TemperatureUnit)
	formAccount, err := handler.dayFormAccountBinding(user)
	if err != nil {
		return nil, err // codecov:ignore -- NewHandler refuses an empty secret and a signed-in user has a non-zero id
	}

	payload := fiber.Map{
		"Date":                                  viewData.Date,
		"DateString":                            viewData.DateString,
		"DateLabel":                             viewData.DateLabel,
		"IsFutureDate":                          viewData.IsFutureDate,
		"NoDataLabel":                           translateMessage(messages, "common.not_available"),
		"OnceTips":                              services.PendingOnceTipsFor(user),
		"Log":                                   viewData.Log,
		"PeriodFromStoredStart":                 viewData.PeriodFromStoredStart,
		"Symptoms":                              viewData.Symptoms,
		"PrimarySymptoms":                       viewData.PrimarySymptoms,
		"ExtraSymptoms":                         viewData.ExtraSymptoms,
		"HasExtraSymptoms":                      viewData.HasExtraSymptoms,
		"SelectedSymptomID":                     viewData.SelectedSymptomID,
		"LoggedSymptoms":                        viewData.LoggedSymptoms,
		"CycleFactorKeys":                       services.SupportedDayCycleFactorKeys(),
		"SelectedCycleFactorKey":                services.DayCycleFactorKeySet(viewData.Log.CycleFactorKeys),
		"HasDayData":                            viewData.HasDayData,
		"ShowSexChip":                           viewData.ShowSexChip,
		"ShowBBTField":                          viewData.ShowBBTField,
		"ShowCycleFactors":                      viewData.ShowCycleFactors,
		"ShowNotesField":                        viewData.ShowNotesField,
		"TemperatureUnit":                       bbtView.Unit,
		"TemperatureUnitSymbol":                 bbtView.Symbol,
		"TemperatureInputMin":                   bbtView.Min,
		"TemperatureInputMax":                   bbtView.Max,
		"TemperatureRangeHint":                  bbtView.RangeHint,
		"TemperatureRangeError":                 bbtView.RangeError,
		"ShowCervicalMucus":                     viewData.ShowCervicalMucus,
		"ShowLHTest":                            viewData.ShowLHTest,
		"ShowBBTDetails":                        viewData.ShowBBTDetails,
		"AllowManualCycleStart":                 viewData.AllowManualCycleStart,
		"ManualCycleStartConflictDate":          viewData.ManualCycleStartPolicy.ConflictDate,
		"ManualCycleStartConflict":              !viewData.ManualCycleStartPolicy.ConflictDate.IsZero(),
		"ManualCycleStartMarkOnTheDay":          viewData.ManualCycleStartPolicy.MarkOnTheDay,
		"ManualCycleStartConflictISO":           viewData.ManualCycleStartPolicy.ConflictDate.Format("2006-01-02"),
		"ManualCycleStartPreviousDate":          viewData.ManualCycleStartPolicy.PreviousStart,
		"ManualCycleStartShortGap":              viewData.ManualCycleStartPolicy.ShortGapDays,
		"ManualCycleStartPreviousISO":           viewData.ManualCycleStartPolicy.PreviousStart.Format("2006-01-02"),
		"ManualCycleStartPotentialImplantation": viewData.ManualCycleStartPolicy.PotentialImplantation,
		"ShowFutureCycleStartNotice":            viewData.ShowFutureCycleStartNotice,
		"ShowCycleStartSuggestion":              viewData.ShowCycleStartSuggestion,
		"ShowCycleStartQuestion":                viewData.ShowCycleStartQuestion,
		"PeriodOff":                             viewData.PeriodOff,
		"ShowSpottingCycleWarning":              viewData.ShowSpottingCycleWarning,
		"EditMode":                              editMode,
		"IsOwner":                               viewData.IsOwner,
		"DayFormAccount":                        formAccount,
	}
	return payload, nil
}

type bbtFieldViewData struct {
	Unit       string
	Symbol     string
	Min        string
	Max        string
	RangeHint  string
	RangeError string
}

func buildBBTFieldViewData(messages map[string]string, language string, unit string) bbtFieldViewData {
	resolvedUnit := services.NormalizeTemperatureUnit(unit)
	min, max := services.TemperatureUnitRange(resolvedUnit)
	symbol := services.TemperatureUnitSymbol(resolvedUnit)
	minLabel := fmt.Sprintf("%.2f", min)
	maxLabel := fmt.Sprintf("%.2f", max)
	// The input attributes stay machine-readable at two decimals; the copy the
	// owner reads is the shared number format (34-43 °C, 93,2-109,4 °F in de).
	minText := services.FormatLocalizedNumber(language, min)
	maxText := services.FormatLocalizedNumber(language, max)

	return bbtFieldViewData{
		Unit:       resolvedUnit,
		Symbol:     symbol,
		Min:        minLabel,
		Max:        maxLabel,
		RangeHint:  formatBBTLocalizedMessage(messages, "dashboard.bbt_range_hint", "Allowed range: %s-%s %s.", minText, maxText, symbol),
		RangeError: formatBBTLocalizedMessage(messages, "dashboard.bbt_range_error", "Enter a value between %s and %s %s.", minText, maxText, symbol),
	}
}

func formatBBTLocalizedMessage(messages map[string]string, key string, fallback string, min string, max string, symbol string) string {
	pattern, translated := lookupMessage(messages, key)
	if !translated {
		pattern = fallback
	}
	return fmt.Sprintf(pattern, min, max, symbol)
}
