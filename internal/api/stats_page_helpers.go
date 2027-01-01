package api

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const maxStatsTrendPoints = 12

func mapStatsChartData(chart services.StatsChartViewData) fiber.Map {
	payload := fiber.Map{
		"labels": chart.Labels,
		"values": chart.Values,
	}
	if chart.Kind != "" {
		payload["kind"] = chart.Kind
	}
	if chart.HasBaseline {
		payload["baseline"] = chart.Baseline
	}
	return payload
}

func mapStatsBBTChartData(chart services.StatsBBTChartViewData, messages map[string]string) fiber.Map {
	payload := fiber.Map{
		"labels": chart.Labels,
		"values": chart.Values,
	}
	if dates, valueTexts := statsBBTChartPointColumns(chart); len(dates) > 0 {
		payload["dates"] = dates
		payload["valueTexts"] = valueTexts
	}
	if chart.HasExcluded {
		// Per-index reason text, empty for a reading the detector read: the
		// script brackets every non-empty index and the readout names it.
		excluded := make([]string, len(chart.Points))
		for index, point := range chart.Points {
			if point.IsExcluded() {
				excluded[index] = translateMessage(messages, point.ExclusionLabelKey)
			}
		}
		payload["excluded"] = excluded
	}
	if chart.Kind != "" {
		payload["kind"] = chart.Kind
	}
	if chart.HasBaseline {
		payload["baseline"] = chart.Baseline
	}
	if chart.HasPreviousCycle {
		payload["previous"] = chart.PreviousCycleValues
	}
	if chart.HasPreviousExcluded {
		excluded := make([]string, len(chart.Points))
		for index, point := range chart.Points {
			if point.PreviousExclusionLabelKey != "" {
				excluded[index] = translateMessage(messages, point.PreviousExclusionLabelKey)
			}
		}
		payload["previousExcluded"] = excluded
	}
	if chart.HasMarker {
		payload["markerIndex"] = chart.MarkerIndex
		if chart.MarkerLabelKey != "" {
			payload["markerLabel"] = translateMessage(messages, chart.MarkerLabelKey)
			// The rendered label rides along for the chart script, but a test
			// asserting the marker is the ovulation marker must not have to
			// re-type English copy that the catalogue owns and translation can
			// change. The key is the stable half of that pair, exactly as the
			// data-explainer-key attributes do for rendered notices.
			payload["markerLabelKey"] = chart.MarkerLabelKey
		}
	}
	return payload
}

// statsBBTChartPointColumns flattens the point list into the two per-index
// columns the chart script reads for its crosshair: the calendar date the x
// axis has no room for, and the reading already rendered as text. The readout
// prints the server's string instead of re-rounding the float in the browser,
// so it cannot disagree with the table twin printed underneath it. A day with
// no reading carries an empty string and the readout says so.
//
// With no points there are no columns, and the keys stay off the payload
// entirely rather than shipping a row of blanks.
func statsBBTChartPointColumns(chart services.StatsBBTChartViewData) ([]string, []string) {
	if len(chart.Points) == 0 {
		return nil, nil
	}

	dates := make([]string, 0, len(chart.Points))
	valueTexts := make([]string, 0, len(chart.Points))
	for _, point := range chart.Points {
		dates = append(dates, point.Date)
		valueTexts = append(valueTexts, point.ValueText)
	}
	return dates, valueTexts
}

func buildStatsCycleChartSummary(messages map[string]string, language string, viewData services.StatsPageViewData) string {
	if !viewData.Flags.HasTrendData || len(viewData.ChartData.Values) == 0 {
		return translateMessage(messages, "stats.no_cycle_data")
	}

	daysShort := translateMessage(messages, "common.days_short")
	latestCycleLength := viewData.ChartData.Values[len(viewData.ChartData.Values)-1]
	minCycleLength := viewData.ChartData.RangeMin
	maxCycleLength := viewData.ChartData.RangeMax

	// Where the average and the range leave a plotted cycle out, the sentence
	// names the cycles they cover.
	if window := viewData.ChartData.NumbersWindow; window > 0 {
		if minCycleLength == maxCycleLength {
			pattern := i18n.TranslatePlural(messages, language, "stats.cycle_chart_summary_window_uniform", window)
			return fmt.Sprintf(pattern, len(viewData.ChartData.Values), window, maxCycleLength, daysShort)
		}
		pattern := i18n.TranslatePlural(messages, language, "stats.cycle_chart_summary_window", window)
		return fmt.Sprintf(
			pattern,
			len(viewData.ChartData.Values),
			latestCycleLength,
			daysShort,
			window,
			services.FormatLocalizedNumber(language, viewData.ChartBaseline),
			daysShort,
			minCycleLength,
			maxCycleLength,
			daysShort,
		)
	}

	// A series of one length has no range to state, and its latest cycle and
	// its average are that length too: say it once rather than "Range 28 to 28".
	if minCycleLength > 0 && minCycleLength == maxCycleLength {
		pattern, translated := lookupMessage(messages, "stats.cycle_chart_summary_uniform")
		if !translated {
			pattern = "%d completed cycles shown, all %d %s long."
		}
		return fmt.Sprintf(pattern, len(viewData.ChartData.Values), latestCycleLength, daysShort)
	}

	if viewData.ChartBaseline > 0 {
		pattern, translated := lookupMessage(messages, "stats.cycle_chart_summary")
		if !translated {
			pattern = "%d completed cycles shown. Latest cycle %d %s. Average %s %s. Range %d to %d %s."
		}
		return fmt.Sprintf(
			pattern,
			len(viewData.ChartData.Values),
			latestCycleLength,
			daysShort,
			services.FormatLocalizedNumber(language, viewData.ChartBaseline),
			daysShort,
			minCycleLength,
			maxCycleLength,
			daysShort,
		)
	}

	pattern, translated := lookupMessage(messages, "stats.cycle_chart_summary_no_baseline")
	if !translated {
		pattern = "%d completed cycles shown. Latest cycle %d %s. Range %d to %d %s."
	}
	return fmt.Sprintf(
		pattern,
		len(viewData.ChartData.Values),
		latestCycleLength,
		daysShort,
		minCycleLength,
		maxCycleLength,
		daysShort,
	)
}

func buildStatsBBTChartSummary(messages map[string]string, language string, chart services.StatsBBTChartViewData) string {
	readingsCount := 0
	for _, value := range chart.Values {
		if value != nil {
			readingsCount++
		}
	}
	if readingsCount == 0 {
		return translateMessage(messages, "stats.no_cycle_data")
	}

	if chart.ShiftNotAssessed {
		pattern, translated := lookupMessage(messages, "stats.bbt_chart_summary_not_assessed")
		if !translated {
			pattern = "%d readings this cycle. A temperature shift is not assessed for this cycle."
		}
		return fmt.Sprintf(pattern, readingsCount)
	}

	if !chart.HasBaseline {
		pattern, translated := lookupMessage(messages, "stats.bbt_chart_summary_no_shift")
		if !translated {
			pattern = "%d readings this cycle. No temperature shift detected yet."
		}
		return fmt.Sprintf(pattern, readingsCount)
	}

	coverline := services.JoinUnit(chart.BaselineText(language), translateMessage(messages, chart.UnitLabelKey()))
	if chart.HasMarker && chart.MarkerLabelKey != "" {
		pattern, translated := lookupMessage(messages, "stats.bbt_chart_summary_with_marker")
		if !translated {
			pattern = "%d readings this cycle. Coverline %s. Marker: %s, %s."
		}
		return fmt.Sprintf(pattern, readingsCount, coverline, translateMessage(messages, chart.MarkerLabelKey), chart.MarkerDate)
	}

	pattern, translated := lookupMessage(messages, "stats.bbt_chart_summary")
	if !translated {
		pattern = "%d readings this cycle. Coverline %s."
	}
	return fmt.Sprintf(pattern, readingsCount, coverline)
}

// buildStatsBBTExcludedNote explains the brackets on the chart, and only when
// one is drawn: the detection range in the chart's own unit, and the tagged
// days the detector also skips.
func buildStatsBBTExcludedNote(messages map[string]string, language string, chart services.StatsBBTChartViewData) string {
	if !chart.HasExcluded && !chart.HasPreviousExcluded {
		return ""
	}
	low, high := chart.BBTDetectionRangeText(language)
	unit := translateMessage(messages, chart.UnitLabelKey())
	pattern, translated := lookupMessage(messages, "stats.bbt_excluded_note")
	if !translated {
		pattern = "Readings in brackets are left out of the temperature-shift check: values below %s or above %s, days tagged Illness, Sleep disruption or Alcohol, and readings you excluded yourself. They stay in your records."
	}
	return fmt.Sprintf(pattern, services.JoinUnit(low, unit), services.JoinUnit(high, unit))
}

func (handler *Handler) buildStatsPageData(ctx context.Context, user *models.User, language string, messages map[string]string, now time.Time, location *time.Location) (fiber.Map, error) {
	cycleLabelPattern, translated := lookupMessage(messages, "stats.cycle_label")
	if !translated {
		cycleLabelPattern = ""
	}

	viewData, err := handler.statsService.BuildStatsPageViewData(
		ctx,
		user,
		language,
		cycleLabelPattern,
		now,
		location,
		maxStatsTrendPoints,
	)
	if err != nil {
		return nil, err
	}

	cycleChartSummary := buildStatsCycleChartSummary(messages, language, viewData)
	bbtChartSummary := buildStatsBBTChartSummary(messages, language, viewData.CurrentCycleBBTChart)

	data := fiber.Map{
		"Title":                               localizedPageTitle(messages, "meta.title.stats", "Ovumcy | Stats"),
		"CurrentUser":                         user,
		"Stats":                               viewData.Stats,
		"ChartData":                           mapStatsChartData(viewData.ChartData),
		"ChartBaseline":                       viewData.ChartBaseline,
		"HasObservedCycleData":                viewData.Flags.HasObservedCycleData,
		"HasTrendData":                        viewData.Flags.HasTrendData,
		"HasInsights":                         viewData.Flags.HasInsights,
		"HasReliableTrend":                    viewData.Flags.HasReliableTrend,
		"CycleDataStale":                      viewData.Flags.CycleDataStale,
		"CompletedCycleCount":                 viewData.Flags.CompletedCycleCount,
		"InsightCyclesRequired":               viewData.Flags.InsightCyclesRequired,
		"PredictionSampleCount":               viewData.PredictionSampleCount,
		"PredictionSampleUsesRecentWindow":    viewData.PredictionSampleUsesRecentWindow,
		"PredictionReliabilityLabelKey":       viewData.PredictionReliabilityLabelKey,
		"PredictionReliabilityHintKey":        viewData.PredictionReliabilityHintKey,
		"ShowPredictionReliability":           viewData.ShowPredictionReliability,
		"PredictionExplanationPrimaryKey":     viewData.PredictionExplanationPrimaryKey,
		"PredictionExplanationPrimaryCount":   viewData.PredictionExplanationPrimaryCount,
		"PredictionExplanationPrimaryDate":    viewData.PredictionExplanationPrimaryDate,
		"PredictionExplanationSecondaryKey":   viewData.PredictionExplanationSecondaryKey,
		"HasPredictionExplanationPrimary":     viewData.HasPredictionExplanationPrimary,
		"HasPredictionExplanationSecondary":   viewData.HasPredictionExplanationSecondary,
		"LateCycle":                           viewData.LateCycle,
		"CycleStartMissing":                   viewData.CycleStartMissing,
		"RecentCycleFactors":                  viewData.RecentCycleFactors,
		"HasRecentCycleFactors":               viewData.HasRecentCycleFactors,
		"CycleFactorPatternSummaries":         viewData.CycleFactorPatternSummaries,
		"HasCycleFactorPatternSummaries":      viewData.HasCycleFactorPatternSummaries,
		"RecentFactorCycles":                  viewData.RecentFactorCycles,
		"HasRecentFactorCycles":               viewData.HasRecentFactorCycles,
		"PredictionFactorHintKeys":            viewData.PredictionFactorHintKeys,
		"HasPredictionFactorHint":             viewData.HasPredictionFactorHint,
		"CycleFactorWindowDays":               services.StatsCycleFactorContextWindowDays(),
		"LastCycleSymptoms":                   viewData.LastCycleSymptoms,
		"SymptomPatterns":                     viewData.SymptomPatterns,
		"SymptomCounts":                       viewData.SymptomCounts,
		"BBTChartData":                        mapStatsBBTChartData(viewData.CurrentCycleBBTChart, messages),
		"BBTChartPoints":                      viewData.CurrentCycleBBTChart.Points,
		"BBTUnitLabel":                        translateMessage(messages, viewData.CurrentCycleBBTChart.UnitLabelKey()),
		"CycleRibbon":                         viewData.CycleRibbon,
		"CycleHistory":                        viewData.CycleHistory,
		"PhaseMoodInsights":                   viewData.PhaseMoodInsights,
		"PhaseSymptomInsights":                viewData.PhaseSymptomInsights,
		"SexActivityInsight":                  viewData.SexActivityInsight,
		"ShowSexActivityPanel":                viewData.ShowSexActivityPanel,
		"HasSexActivityInsight":               viewData.HasSexActivityInsight,
		"Statements":                          viewData.Statements,
		"HasStatements":                       viewData.HasStatements,
		"HasLastCycleSymptoms":                viewData.HasLastCycleSymptoms,
		"HasSymptomPatterns":                  viewData.HasSymptomPatterns,
		"HasCurrentCycleBBTChart":             viewData.HasCurrentCycleBBTChart,
		"BBTHasBaseline":                      viewData.CurrentCycleBBTChart.HasBaseline,
		"BBTShiftRule":                        viewData.CurrentCycleBBTChart.ShiftRule,
		"BBTShiftRuleKey":                     viewData.CurrentCycleBBTChart.ShiftRuleLabelKey(),
		"BBTHasPreviousCycle":                 viewData.CurrentCycleBBTChart.HasPreviousCycle,
		"BBTValueDecimals":                    viewData.CurrentCycleBBTChart.ValueDecimals(),
		"BBTExcludedNote":                     buildStatsBBTExcludedNote(messages, language, viewData.CurrentCycleBBTChart),
		"BBTReadingCount":                     viewData.CurrentCycleBBTChart.ReadingCount,
		"BBTReadingsRequired":                 viewData.CurrentCycleBBTChart.ReadingsRequired,
		"HasPhaseMoodInsights":                viewData.HasPhaseMoodInsights,
		"HasPhaseSymptomInsights":             viewData.HasPhaseSymptomInsights,
		"ShowIrregularityNotice":              viewData.ShowIrregularityNotice,
		"ShowIrregularInsufficientDataNotice": viewData.ShowIrregularInsufficientDataNotice,
		"ShowShortCycleNotice":                viewData.ShowShortCycleNotice,
		"ShowLongCycleNotice":                 viewData.ShowLongCycleNotice,
		"ShowPerimenopauseHint":               viewData.ShowPerimenopauseHint,
		"PredictionDisabled":                  viewData.PredictionDisabled,
		"ShowPredictionModeCard":              viewData.ShowPredictionModeCard,
		"IsIrregularMode":                     viewData.IsIrregularMode,
		"CycleChartSummary":                   cycleChartSummary,
		"CycleChartWindow":                    viewData.ChartData.NumbersWindow,
		"BBTChartSummary":                     bbtChartSummary,
		"IsOwner":                             viewData.IsOwner,
	}
	return data, nil
}
