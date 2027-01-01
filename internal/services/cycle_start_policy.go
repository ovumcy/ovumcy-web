package services

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const manualCycleStartFutureDays = 2
const manualCycleStartSuggestionGapDays = 15

// ManualCycleStartFutureDays is the day-observation bound: how far past today
// a period start or a pregnancy test may be recorded. The refusal copy that
// names the bound takes it through %d.
func ManualCycleStartFutureDays() int {
	return manualCycleStartFutureDays
}

var (
	ErrManualCycleStartDateInvalid        = errors.New("manual cycle start date invalid")
	ErrManualCycleStartReplaceRequired    = errors.New("manual cycle start replace required")
	ErrManualCycleStartConfirmationNeeded = errors.New("manual cycle start confirmation needed")
	// ErrManualCycleStartMarkOnTheDay refuses a future-day mark that would
	// replace the stored start: a cycle start is recorded on its day, and the
	// stored start never moves into the future.
	ErrManualCycleStartMarkOnTheDay = errors.New("manual cycle start mark on the day")
)

// ReplacedCycleStart is one marked day a confirmed replace takes the mark off.
type ReplacedCycleStart struct {
	Date      time.Time
	Uncertain bool
}

// ManualCycleStartPolicy is the verdict on marking one day. The dates in
// Replaces and PreviousStart are calendar dates in the stored form, UTC midnight.
type ManualCycleStartPolicy struct {
	// Replaces is what the owner is asked to agree to, and exactly what the
	// write then clears (cycleStartsReplacedBy). Empty when nothing is asked.
	Replaces []ReplacedCycleStart
	// MarkOnTheDay is set when the mark is on a future day and would replace
	// the stored start; the mark is refused, whatever the options say.
	MarkOnTheDay          bool
	PreviousStart         time.Time
	ShortGapDays          int
	PotentialImplantation bool
	ImplantationGapDays   int
}

func manualCycleStartMaxDate(now time.Time, location *time.Location) time.Time {
	if location == nil {
		location = time.UTC
	}
	today := DateAtLocation(now.In(location), location)
	return AddCalendarDays(today, manualCycleStartFutureDays, location)
}

// requestedCalendarDate is the calendar date an instant (a requested day, now)
// has in location, in the UTC-midnight form of the stored dates. The cycle-start
// policy compares only such dates: a stored date read in a zone names the day
// before west of UTC, and in a zone that skipped it. Never pass a stored date
// here; dateOnly takes those.
func requestedCalendarDate(instant time.Time, location *time.Location) time.Time {
	return dateOnly(DateAtLocation(instant, location))
}

func IsAllowedManualCycleStartDate(day time.Time, now time.Time, location *time.Location) bool {
	if day.IsZero() {
		return false
	}
	if location == nil {
		location = time.UTC
	}

	day = DateAtLocation(day, location)
	return !day.After(manualCycleStartMaxDate(now, location))
}

// ErrDayPeriodDateInvalid refuses a day write that records a period on a day
// past the bound a cycle start may be marked on. It wraps
// ErrManualCycleStartDateInvalid, so every transport answers it with the
// cycle-start refusal and its localized message: a period turned on is the
// start of bleeding, the question that refusal already answers.
var ErrDayPeriodDateInvalid = fmt.Errorf("%w: a period recorded past the cycle-start bound", ErrManualCycleStartDateInvalid)

// ErrDayPregnancyTestDateInvalid refuses a day write that records a
// pregnancy-test result past the same bound. It deliberately does not wrap
// ErrManualCycleStartDateInvalid: the write names no cycle start, so it carries
// a refusal and a message of its own.
var ErrDayPregnancyTestDateInvalid = errors.New("pregnancy test date invalid")

// validateDayObservationDate decides whether a day write may store payload over
// stored on day. A period and a pregnancy-test result are observations, so a
// write that records one is held to the bound a cycle start is
// (IsAllowedManualCycleStartDate: today plus manualCycleStartFutureDays in the
// owner's zone). Only what the write records is held to it: turning the period
// on, or storing a test result the day does not already carry. A write that
// leaves both as stored — a partial write not naming them, a full write
// re-stating them — and one that clears them go through, so an entry stored
// ahead of the bound before it existed stays as stored and stays editable.
//
// The refusal names what the write records: ErrDayPeriodDateInvalid when it
// turns the period on (also when it records a test result beside it), else
// ErrDayPregnancyTestDateInvalid.
//
// It runs inside UpsertDayEntry, against the row the write locked, so every
// writer of a day through it inherits it; the JSON restore writes in batch and
// holds each new day to it in validateNewDayObservations. day is the canonical
// UTC-midnight write key.
func validateDayObservationDate(stored models.DailyLog, payload DayEntryInput, day time.Time, now time.Time, location *time.Location) error {
	recordsPeriod := payload.IsPeriod && !stored.IsPeriod
	recordsTest := payload.PregnancyTest != models.PregnancyTestNone &&
		payload.PregnancyTest != NormalizeDayPregnancyTest(stored.PregnancyTest)
	if !recordsPeriod && !recordsTest {
		return nil
	}
	if IsAllowedManualCycleStartDate(CalendarDay(day, location), now, location) {
		return nil
	}
	if recordsPeriod {
		return ErrDayPeriodDateInvalid
	}
	return ErrDayPregnancyTestDateInvalid
}

func ResolveManualCycleStartPolicy(user *models.User, logs []models.DailyLog, day time.Time, now time.Time, location *time.Location) ManualCycleStartPolicy {
	if location == nil {
		location = time.UTC
	}

	// The refusal reads the RAW input, like IsAllowedManualCycleStartDate
	// above: DateAtLocation has no zero short-circuit, so a projected zero day
	// is an ordinary year-1 calendar day in every zone with a non-zero offset
	// and IsZero() answers false there.
	if day.IsZero() {
		return ManualCycleStartPolicy{}
	}

	targetDay := requestedCalendarDate(day, location)
	policy := ManualCycleStartPolicy{
		Replaces: cycleStartsReplacedBy(logs, targetDay),
	}
	if targetDay.After(requestedCalendarDate(now, location)) {
		policy.MarkOnTheDay = storedStartReplaced(user, policy.Replaces)
	}

	previousStart := LatestCycleStartAnchorBeforeOrOn(user, logs, targetDay.AddDate(0, 0, -1), time.UTC)
	if previousStart.IsZero() {
		return policy
	}

	gapDays := CalendarDaysBetween(previousStart, targetDay)
	if gapDays > 0 && gapDays < manualCycleStartSuggestionGapDays {
		policy.PreviousStart = previousStart
		policy.ShortGapDays = gapDays
	}
	if implantationGapDays, ok := potentialImplantationGapDays(user, logs, targetDay, previousStart); ok {
		policy.PotentialImplantation = true
		policy.ImplantationGapDays = implantationGapDays
	}

	return policy
}

func potentialImplantationGapDays(user *models.User, logs []models.DailyLog, targetDay time.Time, previousStart time.Time) (int, bool) {
	filtered := filterLogsNotAfter(logs, AddCalendarDays(targetDay, -1, targetDay.Location()))
	boundaryCtx := BoundaryContextFor(user, time.Time{})
	stats := BuildCycleStats(filtered, targetDay.Add(-time.Second), boundaryCtx)

	// The hint is read off the closing cycle's PROJECTED ovulation, so it may
	// only be offered where every other surface would still publish that
	// projection on the day being logged: the whole fertility gate, not one of
	// its signals. Unpredictable-cycle mode and a pregnancy pause withhold the
	// ovulation this hint counts from everywhere else; the pause is resolved
	// here because BuildCycleStats alone never sets it. Past the overdue
	// verdict a bleed logged is a late period, not a bleed a week after a known
	// ovulation. Where the median sits above the mean (28/60/60) the projected
	// ovulation is placed from the median, so the gap days 52-58 would still
	// count from it; the gate already answers from day 50 (reference + 1), so
	// the whole gap sits behind it.
	//
	// The fourth signal is the first-cycle floor, and it is the reason the gate
	// runs BEFORE any length is resolved: with fewer than two recorded cycle
	// starts there is no observed length at all, and predictedCycleLength would
	// answer with models.DefaultCycleLength — an ovulation date, and then a
	// "six to twelve days after it" caution, whose only source is the
	// onboarding slider. Where configuration defaults are the only source,
	// suppression is the floor and a qualifier is not enough
	// (docs/SECURITY_INVARIANTS.md -> medical safety). Past this return the
	// length is always the account's own median.
	gateStats := stats
	gateStats.CurrentCycleDay = CalendarDaysBetween(previousStart, targetDay) + 1
	if _, paused := ResolvePregnancyPause(filtered, boundaryCtx); paused {
		gateStats.PregnancyPaused = true
	}
	if FertilityProjectionSuppressed(user, gateStats) {
		return 0, false
	}

	cycleLength := predictedCycleLength(stats.MedianCycleLength, stats.AverageCycleLength)
	// codecov:ignore:start -- unreachable from this caller, kept as a floor for
	// a future statistic that can report "unknown". stats are computed HERE by
	// BuildCycleStats, and the first-cycle floor above has already returned for
	// every history with fewer than two detected cycle starts, so the starts
	// left here are distinct sorted calendar days (every observed length >= 1 ->
	// median > 0). Callers that pass CALLER-BUILT CycleStats can still drive
	// predictedCycleLength to 0 with a fractional average in (0, 0.5) —
	// applyProjectedBaseline is that shape and its guards are live — which is
	// why these two are left in place rather than removed.
	if cycleLength <= 0 {
		cycleLength = DashboardCycleReferenceLength(user, stats)
	}
	if cycleLength <= 0 {
		return 0, false
	}
	// codecov:ignore:end

	// The owner's own luteal length where the history has one, as every other
	// projection uses; BuildCycleStats alone answers the default. The running
	// cycle has no end yet, so its ovulation stays a projection here.
	lutealPhase, _ := InferUserLutealPhase(filtered, targetDay.Location(), boundaryCtx)
	window := PredictCycleWindow(previousStart, cycleLength, lutealPhase)
	if !window.Calculable || window.OvulationDate.IsZero() {
		return 0, false
	}

	gapDays := CalendarDaysBetween(window.OvulationDate, targetDay)
	if gapDays >= 6 && gapDays <= 12 {
		return gapDays, true
	}
	return 0, false
}

func ShouldSuggestManualCycleStart(user *models.User, logs []models.DailyLog, logEntry models.DailyLog, day time.Time, now time.Time, location *time.Location) bool {
	return logEntry.IsPeriod && cycleStartGapSuggestsNewCycle(user, logs, logEntry, day, now, location)
}

// ShouldAskCycleStartQuestion reports whether the day form asks, inline next to
// the period toggle, whether a new cycle begins on this day.
//
// It is the suggestion policy above evaluated on the day as the form is about
// to leave it, which is why the stored IsPeriod flag must not gate it: bleeding
// starting is one event, so the question belongs to the toggle being turned on,
// and on a day marked as a period day for the first time the persisted entry
// still reads IsPeriod=false while the form renders. A day that already carries
// a competing cycle start inside its period cluster is excluded — answering yes
// there would have to replace that start, which is the separate manual control's
// confirmation flow, not a calm one-tap question.
func ShouldAskCycleStartQuestion(user *models.User, logs []models.DailyLog, logEntry models.DailyLog, day time.Time, now time.Time, location *time.Location) bool {
	if location == nil {
		location = time.UTC
	}
	if !cycleStartGapSuggestsNewCycle(user, logs, logEntry, day, now, location) {
		return false
	}
	return len(cycleStartsReplacedBy(logs, requestedCalendarDate(day, location))) == 0
}

// cycleStartGapSuggestsNewCycle is the shared core: this day may be marked as a
// cycle start, is not one already, and sits far enough past the previous anchor
// that a new cycle is plausible.
func cycleStartGapSuggestsNewCycle(user *models.User, logs []models.DailyLog, logEntry models.DailyLog, day time.Time, now time.Time, location *time.Location) bool {
	if logEntry.CycleStart || !IsAllowedManualCycleStartDate(day, now, location) {
		return false
	}

	targetDay := requestedCalendarDate(day, location)
	anchor := LatestCycleStartAnchorBeforeOrOn(user, logs, targetDay.AddDate(0, 0, -1), time.UTC)
	if anchor.IsZero() {
		return false
	}

	gapDays := CalendarDaysBetween(anchor, targetDay)
	return gapDays >= manualCycleStartSuggestionGapDays
}

// storedStartReplaced reports whether the stored start is one of the marked days
// a replace clears: the replace whose stored-start move is gated on today.
func storedStartReplaced(user *models.User, replaces []ReplacedCycleStart) bool {
	if user == nil || user.LastPeriodStart == nil || user.LastPeriodStart.IsZero() {
		return false
	}
	return slices.ContainsFunc(replaces, func(replaced ReplacedCycleStart) bool {
		return sameDay(replaced.Date, dateOnly(*user.LastPeriodStart))
	})
}

// cycleStartsReplacedBy lists, in date order, every other marked day of day's
// period: the starts a mark on day takes the place of. The replace question, the
// owner's consent and the write all read this one list, so none covers a day the
// others do not.
//
// It is empty unless one of them is a mark the boundary rule reads. A mark on a
// non-period, spotting or uncertain day opens no cycle, so on its own it is
// nothing to replace: no question is asked and it stays.
func cycleStartsReplacedBy(logs []models.DailyLog, day time.Time) []ReplacedCycleStart {
	// The bounds count day as a period day, so they always exist; without any,
	// they would be zero dates, which no logged day lies within.
	clusterStart, clusterEnd, _ := manualCycleStartClusterBounds(logs, day)

	competes := false
	var replaced []ReplacedCycleStart
	for _, logEntry := range logs {
		logDay := dateOnly(logEntry.Date)
		if !logEntry.CycleStart || sameDay(logDay, day) || !withinPeriodCluster(logDay, clusterStart, clusterEnd) {
			continue
		}
		competes = competes || (logEntry.IsPeriod && !logEntry.IsUncertain && !isSpottingDay(logEntry))
		replaced = append(replaced, ReplacedCycleStart{Date: logDay, Uncertain: logEntry.IsUncertain})
	}
	if !competes {
		return nil
	}
	slices.SortFunc(replaced, func(a, b ReplacedCycleStart) int { return a.Date.Compare(b.Date) })
	return replaced
}

// CycleStartReplaceDates spells the dates of a replace as the form sends them
// back: calendar dates in date order, separated by commas.
func CycleStartReplaceDates(replaces []ReplacedCycleStart) string {
	keys := make([]string, 0, len(replaces))
	for _, replaced := range replaces {
		keys = append(keys, CalendarDayKey(replaced.Date))
	}
	return strings.Join(keys, ",")
}

// CycleStartReplaceShown fingerprints what the replace question said about the
// starts: their dates and which of them are uncertain.
func CycleStartReplaceShown(replaces []ReplacedCycleStart) string {
	return ShownDigest(replaces)
}

// replaceAgreed reports whether the owner's answer covers replaces. An answer
// that names dates covers those and no others, so a set that changed since the
// question, by a start more or a start less, is not covered. One that names none
// comes from a caller or a page that knows a single conflicting start, and covers
// at most one. An answer that carries the question's fingerprint is also refused
// when a start turned certain or uncertain since.
func replaceAgreed(replaces []ReplacedCycleStart, options ManualCycleStartOptions) bool {
	if !options.ReplaceExisting {
		return len(replaces) == 0
	}
	if !ShownHolds(options.ReplaceShown, CycleStartReplaceShown(replaces)) {
		return false
	}
	if options.ReplaceDates == "" {
		return len(replaces) <= 1
	}
	agreed := strings.Split(options.ReplaceDates, ",")
	for index := range agreed {
		agreed[index] = strings.TrimSpace(agreed[index])
	}
	slices.Sort(agreed)
	return strings.Join(agreed, ",") == CycleStartReplaceDates(replaces)
}

// manualCycleStartClusterBounds is the period day belongs to once it is a period
// day. day is a calendar date, a stored one or requestedCalendarDate's answer. It
// takes no zone, so the replace question and the write behind it cannot read one
// date as two days.
func manualCycleStartClusterBounds(logs []models.DailyLog, day time.Time) (time.Time, time.Time, bool) {
	targetDay := dateOnly(day)
	hypotheticalLogs := logsWithSyntheticPeriodDay(logs, targetDay)
	clusters := buildPeriodClusters(hypotheticalLogs)
	for _, cluster := range clusters {
		if withinPeriodCluster(targetDay, cluster.Start, cluster.End) {
			return cluster.Start, cluster.End, true
		}
	}
	return time.Time{}, time.Time{}, false
}

// withinPeriodCluster reports whether a calendar day falls inside the bounds
// buildPeriodClusters produced. Those bounds are UTC-midnight values (dateOnly),
// so the day is re-anchored to UTC-midnight first: a location midnight compared
// directly is an instant comparison under a non-zero UTC offset, which places a
// day on the edge of its own cluster outside it — ahead of UTC the first day,
// behind UTC the last one (issue #48 class).
func withinPeriodCluster(day time.Time, clusterStart time.Time, clusterEnd time.Time) bool {
	canonicalDay := dateOnly(day)
	return !canonicalDay.Before(clusterStart) && !canonicalDay.After(clusterEnd)
}

func logsWithSyntheticPeriodDay(logs []models.DailyLog, day time.Time) []models.DailyLog {
	syntheticLogs := make([]models.DailyLog, 0, len(logs)+1)
	syntheticLogs = append(syntheticLogs, logs...)

	for _, logEntry := range logs {
		if !sameDay(logEntry.Date, day) {
			continue
		}
		if logEntry.IsPeriod {
			return syntheticLogs
		}
	}

	syntheticLogs = append(syntheticLogs, models.DailyLog{
		Date:     day,
		IsPeriod: true,
	})
	return syntheticLogs
}
