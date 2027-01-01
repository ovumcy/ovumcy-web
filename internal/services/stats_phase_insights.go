package services

import (
	"context"
	"sort"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// minimumPhaseInsightCycles is the PATTERN minimum: the number of completed
// cycles below which a stats surface may not claim a pattern rather than a
// single observation. It is named for the phase insights it was introduced
// for, and it now gates every such surface — the phase mood and symptom
// insights, the symptom-recurrence statements, the irregular-spread reading,
// the reliability label, and the cycle-length trend sentence, whose window is
// counted in completed cycles like the rest.
//
// It is deliberately NOT the same name as statsReliableTrendCycles, which
// counts trend POINTS for the chart's reliability flag. Both are 3 today and a
// reader may collapse them on that basis; they answer different questions, and
// TestStatsThresholdsAreNamedPerSurface fails if one starts moving the other's
// surface.
const minimumPhaseInsightCycles = 3

var phaseInsightOrder = []string{"menstrual", "follicular", "ovulation", "luteal"}

type StatsPhaseMoodInsight struct {
	Phase       string
	AverageMood float64
	Percentage  float64
	EntryCount  int
	HasData     bool
}

type StatsPhaseSymptomInsightItem struct {
	Name       string
	Icon       string
	Count      int
	TotalDays  int
	Percentage float64
}

type StatsPhaseSymptomInsight struct {
	Phase     string
	TotalDays int
	Items     []StatsPhaseSymptomInsightItem
	HasData   bool
}

type phaseSymptomCounter struct {
	totalDays int
	counts    map[uint]int
}

type completedCyclePhaseContext struct {
	Start        time.Time
	NextStart    time.Time
	CycleLength  int
	PeriodLength int
	OvulationDay int
}

// buildCompletedCyclePhaseContexts lays the phases over each completed cycle. The
// ovulation is the one every other surface draws (locatePastCycleOvulation). A
// cycle that locates none has no phases to sort its days into and is left out.
func buildCompletedCyclePhaseContexts(readTemperatures bool, logs []models.DailyLog, location *time.Location, ctx BoundaryContext) []completedCyclePhaseContext {
	// CycleBoundaries, the same rule buildCompletedCycleSpans reads: two readings
	// of the boundaries used to run side by side in a single render — the ribbon
	// reporting one merged cycle where the phase cards counted two.
	starts := CycleBoundaries(logs, ctx)
	if len(starts) < 2 {
		return nil
	}

	sorted := sortDailyLogs(logs)
	cycles := buildCycles(starts, sorted)
	lutealPhase, _ := InferUserLutealPhase(sorted, location, ctx)
	contexts := make([]completedCyclePhaseContext, 0, len(starts)-1)
	for index := 0; index+1 < len(starts) && index < len(cycles); index++ {
		start := CalendarDay(starts[index], location)
		nextStart := CalendarDay(starts[index+1], location)
		cycleLength := CalendarDaysBetween(start, nextStart)
		if cycleLength <= 0 {
			continue
		}

		periodLength := cycles[index].PeriodLength
		if periodLength <= 0 {
			periodLength = models.DefaultPeriodLength
		}

		window := locatePastCycleOvulation(sorted, start, nextStart, lutealPhase, readTemperatures, location).Window
		if !window.Calculable {
			continue
		}

		contexts = append(contexts, completedCyclePhaseContext{
			Start:        start,
			NextStart:    nextStart,
			CycleLength:  cycleLength,
			PeriodLength: periodLength,
			OvulationDay: CalendarDaysBetween(start, window.OvulationDate) + 1,
		})
	}

	return contexts
}

func phaseForCompletedCycleDay(day time.Time, cycle completedCyclePhaseContext, location *time.Location) string {
	localDay := CalendarDay(day, location)
	if localDay.Before(cycle.Start) || !localDay.Before(cycle.NextStart) {
		return ""
	}

	dayNumber := CalendarDaysBetween(cycle.Start, localDay) + 1
	switch {
	case dayNumber <= cycle.PeriodLength:
		return "menstrual"
	case dayNumber == cycle.OvulationDay:
		return "ovulation"
	case dayNumber < cycle.OvulationDay:
		return "follicular"
	default:
		return "luteal"
	}
}

func findCompletedCycleForDay(day time.Time, cycles []completedCyclePhaseContext, location *time.Location) (completedCyclePhaseContext, bool) {
	localDay := CalendarDay(day, location)
	for _, cycle := range cycles {
		if !localDay.Before(cycle.Start) && localDay.Before(cycle.NextStart) {
			return cycle, true
		}
	}
	return completedCyclePhaseContext{}, false
}

func (service *StatsService) BuildPhaseMoodInsights(user *models.User, logs []models.DailyLog, location *time.Location, ctx BoundaryContext) ([]StatsPhaseMoodInsight, bool) {
	if !IsOwnerUser(user) {
		return nil, false
	}

	cycles := buildCompletedCyclePhaseContexts(TrackingVisibilityForUser(user).ShowBBTField, logs, location, ctx)
	if len(cycles) < minimumPhaseInsightCycles {
		return nil, false
	}

	type phaseTotals struct {
		total int
		count int
	}

	totals := map[string]phaseTotals{
		"menstrual":  {},
		"follicular": {},
		"ovulation":  {},
		"luteal":     {},
	}

	for _, logEntry := range logs {
		if logEntry.Mood < MinDayMood || logEntry.Mood > MaxDayMood {
			continue
		}
		cycle, ok := findCompletedCycleForDay(logEntry.Date, cycles, location)
		if !ok {
			continue
		}
		phase := phaseForCompletedCycleDay(logEntry.Date, cycle, location)
		if phase == "" {
			continue
		}
		current := totals[phase]
		current.total += logEntry.Mood
		current.count++
		totals[phase] = current
	}

	insights := make([]StatsPhaseMoodInsight, 0, 4)
	hasData := false
	for _, phase := range phaseInsightOrder {
		current := totals[phase]
		insight := StatsPhaseMoodInsight{Phase: phase, EntryCount: current.count}
		if current.count > 0 {
			insight.HasData = true
			insight.AverageMood = float64(current.total) / float64(current.count)
			insight.Percentage = insight.AverageMood * 20
			hasData = true
		}
		insights = append(insights, insight)
	}

	return insights, hasData
}

func buildPhaseSymptomInsightsWithMap(readTemperatures bool, logs []models.DailyLog, location *time.Location, symptomByID map[uint]models.SymptomType, ctx BoundaryContext) ([]StatsPhaseSymptomInsight, bool) {
	cycles := buildCompletedCyclePhaseContexts(readTemperatures, logs, location, ctx)
	if len(cycles) < minimumPhaseInsightCycles || len(symptomByID) == 0 {
		return nil, false
	}

	counters := buildPhaseSymptomCounters(logs, cycles, location, symptomByID)
	return buildPhaseSymptomInsightResults(counters, symptomByID), hasPhaseSymptomInsightData(counters)
}

func (service *StatsService) phaseInsightSymptomMap(ctx context.Context, userID uint) (map[uint]models.SymptomType, error) {
	symptoms, err := service.symptoms.FetchSymptoms(ctx, userID)
	if err != nil {
		return nil, err
	}

	symptomByID := make(map[uint]models.SymptomType, len(symptoms))
	for _, symptom := range symptoms {
		symptomByID[symptom.ID] = symptom
	}
	return symptomByID, nil
}

func buildPhaseSymptomCounters(logs []models.DailyLog, cycles []completedCyclePhaseContext, location *time.Location, symptomByID map[uint]models.SymptomType) map[string]*phaseSymptomCounter {
	counters := newPhaseSymptomCounters()
	for _, logEntry := range logs {
		phase, ok := phaseForCompletedLogEntry(logEntry.Date, cycles, location)
		if !ok {
			continue
		}
		appendPhaseSymptomCounts(counters[phase], logEntry.SymptomIDs, symptomByID)
		counters[phase].totalDays++
	}
	return counters
}

func newPhaseSymptomCounters() map[string]*phaseSymptomCounter {
	counters := make(map[string]*phaseSymptomCounter, len(phaseInsightOrder))
	for _, phase := range phaseInsightOrder {
		counters[phase] = &phaseSymptomCounter{counts: make(map[uint]int)}
	}
	return counters
}

func phaseForCompletedLogEntry(day time.Time, cycles []completedCyclePhaseContext, location *time.Location) (string, bool) {
	cycle, ok := findCompletedCycleForDay(day, cycles, location)
	if !ok {
		return "", false
	}
	phase := phaseForCompletedCycleDay(day, cycle, location)
	if phase == "" {
		return "", false
	}
	return phase, true
}

func appendPhaseSymptomCounts(counter *phaseSymptomCounter, symptomIDs []uint, symptomByID map[uint]models.SymptomType) {
	for _, symptomID := range uniqueKnownSymptomIDs(symptomIDs, symptomByID) {
		counter.counts[symptomID]++
	}
}

func buildPhaseSymptomInsightResults(counters map[string]*phaseSymptomCounter, symptomByID map[uint]models.SymptomType) []StatsPhaseSymptomInsight {
	insights := make([]StatsPhaseSymptomInsight, 0, len(phaseInsightOrder))
	for _, phase := range phaseInsightOrder {
		current := counters[phase]
		items := phaseSymptomInsightItems(current, symptomByID)
		insights = append(insights, StatsPhaseSymptomInsight{
			Phase:     phase,
			TotalDays: current.totalDays,
			Items:     items,
			HasData:   len(items) > 0,
		})
	}
	return insights
}

func phaseSymptomInsightItems(counter *phaseSymptomCounter, symptomByID map[uint]models.SymptomType) []StatsPhaseSymptomInsightItem {
	if counter == nil || counter.totalDays == 0 || len(counter.counts) == 0 {
		return nil
	}

	items := make([]StatsPhaseSymptomInsightItem, 0, len(counter.counts))
	for symptomID, count := range counter.counts {
		symptom := symptomByID[symptomID]
		items = append(items, StatsPhaseSymptomInsightItem{
			Name:       symptom.Name,
			Icon:       symptom.Icon,
			Count:      count,
			TotalDays:  counter.totalDays,
			Percentage: float64(count) * 100 / float64(counter.totalDays),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count == items[j].Count {
			return items[i].Name < items[j].Name
		}
		return items[i].Count > items[j].Count
	})
	if len(items) > 3 {
		return items[:3]
	}
	return items
}

func hasPhaseSymptomInsightData(counters map[string]*phaseSymptomCounter) bool {
	for _, phase := range phaseInsightOrder {
		current := counters[phase]
		if current != nil && current.totalDays > 0 && len(current.counts) > 0 {
			return true
		}
	}
	return false
}
