package services

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

type StatsDayReader interface {
	FetchLogsForUser(ctx context.Context, userID uint, from time.Time, to time.Time, location *time.Location) ([]models.DailyLog, error)
	FetchAllLogsForUser(ctx context.Context, userID uint) ([]models.DailyLog, error)
}

type StatsSymptomReader interface {
	CalculateFrequencies(ctx context.Context, userID uint, logs []models.DailyLog) ([]SymptomFrequency, error)
	FetchSymptoms(ctx context.Context, userID uint) ([]models.SymptomType, error)
}

type StatsService struct {
	days     StatsDayReader
	symptoms StatsSymptomReader
}

const statsOverviewWindowYears = 2

const (
	// statsMinimumInsightsCycles is the basic-insights tier: the number of
	// COMPLETED cycles below which the stats page has nothing to compare.
	//
	// It is the dashboard's fertility floor itself, never a second literal of
	// the same number, so the two surfaces never tell the reader different counts.
	statsMinimumInsightsCycles = fertilityMinimumCycles
	// statsReliableTrendCycles is how many TREND POINTS the cycle-length chart
	// needs before HasReliableTrend calls its shape reliable. It is not the
	// pattern minimum: trend points are the trimmed series BuildTrend returns
	// (TrimTrailingCycleTrendLengths caps them at the caller's maximum), while
	// minimumPhaseInsightCycles counts completed cycles. The two are both 3
	// today and answer different questions, so neither is expressed in terms of
	// the other — TestStatsThresholdsAreNamedPerSurface fails if a change makes
	// one of them silently move the other's surface.
	statsReliableTrendCycles = 3
)

type StatsFlags struct {
	HasObservedCycleData bool
	HasTrendData         bool
	HasInsights          bool
	HasReliableTrend     bool
	CycleDataStale       bool
	CompletedCycleCount  int
	// InsightCyclesRequired is the completed-cycle count the insights tier waits
	// for, carried so the empty state's progress bar and its "n / N" line read
	// the threshold the gate itself uses instead of a second literal.
	InsightCyclesRequired int
}

func NewStatsService(days StatsDayReader, symptoms StatsSymptomReader) *StatsService {
	return &StatsService{
		days:     days,
		symptoms: symptoms,
	}
}

func (service *StatsService) BuildCycleStatsForRange(ctx context.Context, user *models.User, from time.Time, to time.Time, now time.Time, location *time.Location) (CycleStats, []models.DailyLog, error) {
	logs, err := service.days.FetchLogsForUser(ctx, user.ID, from, to, location)
	if err != nil {
		return CycleStats{}, nil, err
	}
	return service.BuildCycleStatsFromLogs(user, logs, now, location), logs, nil
}

// BuildCycleStatsFromLogs computes cycle stats from already-fetched logs, for
// callers that have the relevant range in memory and want to avoid a redundant
// daily_logs query.
//
// It is package-level because it consults NO repositories: the whole derivation
// is BuildCycleStats + ApplyUserCycleBaseline + ResolvePregnancyPause over the
// logs it is handed. The repository-free callers — the webhook decision pass and
// the .ics feed — used to say that in a comment and reach it through
// NewStatsService(nil, nil), a service whose two fields exist only to be not
// dereferenced. Here the property is structural: there is no receiver to hold a
// nil store, so a future line that needs one cannot compile into this function
// unnoticed.
//
// The three passes run over ONE timeline, bounded at the owner's today. Only
// BuildCycleStats bounded its own input (cycles.go, filterLogsNotAfter); the
// baseline and the pregnancy pause were handed the raw set, so a day logged
// ahead of today reached two of the three. ResolvePregnancyPause is where that
// cost something: it lifts a pause on ANY cycle boundary later than the
// positive test, and an explicit mark opens one whatever its date, while
// manualCycleStartFutureDays lets an
// owner record a start two days ahead. The surfaces that looked safe were safe
// by accident — the dashboard and the .ics feed pre-bound the set they pass
// (FilterLogsByDateRange, the fetched range), and the webhook notify pass, the
// one surface that speaks to a destination outside the instance, passed the
// whole stored history. So a positive test today plus a permitted start
// tomorrow left the owner paused everywhere they could look and unpaused in the
// payload leaving the instance. Bounding here rather than at each caller is what
// makes "one timeline" a property of the derivation instead of a habit of three
// call sites: suppression is the floor, and a floor one surface stands a day in
// front of is not one.
func BuildCycleStatsFromLogs(user *models.User, logs []models.DailyLog, now time.Time, location *time.Location) CycleStats {
	today := DateAtLocation(now, location)
	logs = filterLogsNotAfter(logs, today)
	boundaryCtx := statsBoundaryContextFor(user, today)
	stats := buildCycleStats(logs, today, boundaryCtx, ownerRunningPeriodRule(user, today))
	stats = ApplyUserCycleBaseline(user, logs, stats, now, location)
	if testDate, paused := ResolvePregnancyPause(logs, boundaryCtx); paused {
		stats.PregnancyPaused = true
		stats.PregnancyTestDate = testDate
	}
	return stats
}

// BuildCycleStatsFromLogs is the method form, kept because the dashboard view
// service depends on this derivation through an interface seam
// (DashboardStatsProvider) that its tests substitute. It adds nothing: the
// method IS the package function, so the two can never disagree about what the
// dashboard's stats are. Regression:
// TestStatsServiceBuildCycleStatsFromLogsIsThePackageFunction.
func (service *StatsService) BuildCycleStatsFromLogs(user *models.User, logs []models.DailyLog, now time.Time, location *time.Location) CycleStats {
	return BuildCycleStatsFromLogs(user, logs, now, location)
}

// StatsOverviewRange is the one history window every surface derives its cycle
// statistics from: the dashboard, the calendar, the stats page, the JSON API, the
// .ics feed and the webhook reminder pass. A surface that read a different span
// would hold different cycle lengths, and with them a different overdue verdict,
// so one of two surfaces could publish a projection the other had withheld.
func StatsOverviewRange(now time.Time) (time.Time, time.Time) {
	return now.AddDate(-statsOverviewWindowYears, 0, 0), now
}

// statsBoundaryContextFor is BoundaryContextFor for logs read over
// StatsOverviewRange.
func statsBoundaryContextFor(user *models.User, today time.Time) BoundaryContext {
	ctx := BoundaryContextFor(user, today)
	ctx.HistoryFrom, _ = StatsOverviewRange(today)
	return ctx
}

// FilterLogsToStatsHistory narrows an unbounded log slice to StatsOverviewRange
// around the owner-local today, for a caller that already holds the whole stored
// history in memory and so cannot ask the repository for the range. Bounds and
// inclusion are FilterLogsByDateRange's, which is the shape the ranged query uses.
func FilterLogsToStatsHistory(logs []models.DailyLog, now time.Time, location *time.Location) []models.DailyLog {
	from, to := StatsOverviewRange(DateAtLocation(now, location))
	return FilterLogsByDateRange(logs, from, to, location)
}

// BuildOverviewStats also returns the logs it fetched, alongside the derived
// stats: PublishedOverviewStats needs them to resolve a confirmed ovulation
// day through the shared BBT detector, and a second fetch here would be a
// second read of the same range this call already bounded.
func (service *StatsService) BuildOverviewStats(ctx context.Context, user *models.User, now time.Time, location *time.Location) (CycleStats, []models.DailyLog, error) {
	from, to := StatsOverviewRange(now)
	stats, logs, err := service.BuildCycleStatsForRange(ctx, user, from, to, now, location)
	if err != nil {
		return CycleStats{}, nil, err
	}
	return stats, logs, nil
}

func TrimTrailingCycleTrendLengths(lengths []int, maxPoints int) []int {
	if maxPoints <= 0 || len(lengths) <= maxPoints {
		return lengths
	}
	return lengths[len(lengths)-maxPoints:]
}

// BuildTrend returns the plotted cycle lengths and their exact average. The
// average is not rounded here: every surface rounds it through
// FormatLocalizedNumber, so the chart caption cannot disagree with the card
// beside it (30.5 against 31).
func (service *StatsService) BuildTrend(user *models.User, logs []models.DailyLog, now time.Time, location *time.Location, maxTrendPoints int) ([]int, float64) {
	lengths := CompletedCycleTrendLengths(logs, now, location, statsBoundaryContextFor(user, DateAtLocation(now, location)))
	lengths = TrimTrailingCycleTrendLengths(lengths, maxTrendPoints)
	if len(lengths) == 0 {
		return lengths, 0
	}
	return lengths, averageInts(lengths)
}

// BuildFlags reads the completed-cycle count off stats.CompletedCycleCount, the
// counter the dashboard's fertility floor reads, so the insights gate, the
// "n / N" progress line and the observed-data flag all count what the dashboard
// counts. Only the trend chart keeps its own series (trendPointCount): that
// series is the chart's points, never a gate.
func (service *StatsService) BuildFlags(user *models.User, stats CycleStats, trendPointCount int) StatsFlags {
	completedCycleCount := stats.CompletedCycleCount

	return StatsFlags{
		HasObservedCycleData:  completedCycleCount > 0,
		HasTrendData:          trendPointCount > 0,
		HasInsights:           completedCycleCount >= statsMinimumInsightsCycles,
		HasReliableTrend:      trendPointCount >= statsReliableTrendCycles,
		CycleDataStale:        dashboardCycleDataStale(user, stats),
		CompletedCycleCount:   completedCycleCount,
		InsightCyclesRequired: statsMinimumInsightsCycles,
	}
}

// FertilityMinimumCycles is the completed-cycle count every threshold sentence
// in the catalogues names. Templates feed it to those sentences through %d, so
// no translation embeds the number.
func FertilityMinimumCycles() int {
	return fertilityMinimumCycles
}

func (service *StatsService) BuildSymptomFrequenciesForUser(ctx context.Context, user *models.User) ([]SymptomFrequency, error) {
	if !IsOwnerUser(user) {
		return []SymptomFrequency{}, nil
	}

	logs, err := service.days.FetchAllLogsForUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}

	return service.symptoms.CalculateFrequencies(ctx, user.ID, logs)
}
