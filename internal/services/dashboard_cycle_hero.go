package services

import (
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// dashboardCycleHeroMaxAxisDays bounds the day cells the ribbon renders. The
// axis normally ends at the reference cycle length, but an irregular account's
// predicted start window runs to MaxCycleLength, and a cycle merged by a missed
// period log makes that number arbitrarily large. Past this bound the window is
// drawn as far as the axis reaches — the status line still states its exact
// dates — rather than growing the DOM without limit.
const dashboardCycleHeroMaxAxisDays = 60

// dashboardCycleHeroRefusalPeriodDays is the longest period the projected
// ribbon's refusal (ovulation inside or right after the period) is measured
// with. With 12 to 14 days measured in full, an ordinary 27- to 29-day cycle
// would lose its ribbon; there the menstrual card is cut instead.
const dashboardCycleHeroRefusalPeriodDays = 11

// phaseBeyondProjectedCycle labels the axis days past the projected cycle
// length: they carry no phase (the projection ended) and exist only because the
// predicted start window reaches them.
const phaseBeyondProjectedCycle = "beyond"

// phaseFertilityWithheld labels the axis days a suppressed tier still HAS —
// the cycle is running — but whose phase is defined in terms of the ovulation
// day the shared fertility gate withholds. It is deliberately not
// phaseBeyondProjectedCycle: "beyond" means the projection ENDED and the
// ribbon paints nothing there, so letting these days fall through to it told a
// mid-cycle owner that tracking had stopped rather than that the fertile
// details were held back.
const phaseFertilityWithheld = "withheld"

type DashboardCycleHero struct {
	Visible     bool
	Approximate bool
	CurrentDay  int
	CycleLength int
	AxisDays    int
	// AxisTruncated reports that the cycle (or its predicted start window) runs
	// past dashboardCycleHeroMaxAxisDays, so the ribbon stops at the cap and
	// today's cell may not be on it.
	AxisTruncated bool
	CurrentPhase  string
	PhaseCards    []DashboardCycleHeroPhaseCard
	// Days is the ribbon itself: one cell per day of the axis, in order, each
	// carrying every encoding that day is under. The presentation is a row of
	// equal-width cells rather than SVG geometry so that no coordinate is
	// computed twice and no inline style is needed (strict CSP).
	Days []DashboardCycleHeroDay
	// Legend restates the drawn cells in words — the visible key and the
	// screen-reader summary both read it. It is derived from Days after they
	// are built, so it can name nothing the ribbon does not draw: a withheld
	// tier, whose cells name no phase past menstrual, gets no such entry.
	Legend DashboardCycleHeroLegend
	// TodayMarkerAlign anchors the "today" label to its cell's start or end
	// near the ribbon's edges, where a centred label would overflow the card.
	TodayMarkerAlign string
	// Ring is the at-a-glance form of Days (dashboard_cycle_hero_ring.go).
	Ring DashboardCycleHeroRing
}

// DashboardCycleHeroLegend lists what the ribbon draws, in axis order for the
// phases. A range is the span of cells carrying that flag, clipped to the axis.
type DashboardCycleHeroLegend struct {
	Phases        []string
	Fertile       DashboardCycleHeroDayRange
	PredictedFlow DashboardCycleHeroDayRange
	StartWindow   DashboardCycleHeroDayRange
	// StartWindowPhases are the distinct phases under the window's cells, in
	// axis order. The window's shading darkens whatever it lands on (and lightens
	// a 'beyond' cell in the dark theme), so the key draws one swatch per base
	// or it would explain a colour the ribbon does not show.
	StartWindowPhases []string
	Logged            bool
	// LoggedRuns are the contiguous runs of logged days, in axis order. Unlike
	// the spans above they keep their gaps: a first-to-last span would claim the
	// unlogged days between two entries.
	LoggedRuns []DashboardCycleHeroDayRange
	// Past maxSpokenLoggedRuns runs the screen-reader summary names the count
	// of logged days and their outer span instead of every run: scattered
	// entries would otherwise outgrow the rest of the summary. The count keeps
	// the span from claiming the unlogged days inside it.
	LoggedRunsCondensed bool
	LoggedDays          int
	LoggedSpan          DashboardCycleHeroDayRange
}

const maxSpokenLoggedRuns = 3

// DashboardCycleHeroDayRange is a closed run of cycle days; zero is absent.
type DashboardCycleHeroDayRange struct {
	StartDay int
	EndDay   int
}

func (r DashboardCycleHeroDayRange) Present() bool { return r.StartDay > 0 }

func (r DashboardCycleHeroDayRange) SingleDay() bool { return r.StartDay > 0 && r.StartDay == r.EndDay }

func (r DashboardCycleHeroDayRange) extend(day int) DashboardCycleHeroDayRange {
	if r.StartDay == 0 {
		r.StartDay = day
	}
	r.EndDay = day
	return r
}

type DashboardCycleHeroPhaseCard struct {
	Phase     string
	StartDay  int
	EndDay    int
	IsCurrent bool
}

// DashboardCycleHeroDay is one day column of the ribbon. Phase and fertility
// are two orthogonal axes (#416), so a day carries both independently, and the
// recorded/projected distinction is a third: it is what separates a fact from
// an estimate on a surface that shows them side by side.
type DashboardCycleHeroDay struct {
	Day             int
	Phase           string
	IsToday         bool
	IsProjected     bool
	IsLogged        bool
	IsFertile       bool
	IsFertilePeak   bool
	IsStartWindow   bool
	IsPredictedFlow bool
	// ScaleLabel prints the day number under the cell: day 1, today and the
	// last axis day, minus an end label too close to today's to share the row.
	ScaleLabel bool
}

// dashboardCycleHeroInput is everything the ribbon needs beyond the cycle
// context: the account's own logs decide which days carry a recorded entry, and
// the location resolves them to calendar days.
type dashboardCycleHeroInput struct {
	Logs     []models.DailyLog
	Today    time.Time
	Location *time.Location
}

func BuildDashboardCycleHero(user *models.User, stats CycleStats, cycleContext DashboardCycleContext, input dashboardCycleHeroInput) DashboardCycleHero {
	cycleLength := DashboardCycleReferenceLength(user, stats)
	if !canRenderDashboardCycleHero(cycleLength, stats, cycleContext) {
		return DashboardCycleHero{}
	}

	periodLength := predictedPeriodLength(stats.AveragePeriodLength)
	if periodLength >= cycleLength {
		return DashboardCycleHero{}
	}
	refusalPeriodLength := min(periodLength, dashboardCycleHeroRefusalPeriodDays)

	location := input.Location
	if location == nil {
		location = time.UTC
	}
	// A zero start (an account that skipped the onboarding date) has no cycle
	// to anchor the hero on; do not rely on the upstream gate alone.
	if stats.LastPeriodStart.IsZero() {
		return DashboardCycleHero{}
	}
	cycleStart := CalendarDay(stats.LastPeriodStart, location)

	// FertilitySuppressed is FertilityProjectionSuppressed(user, stats) resolved
	// once on the context — the same predicate the fertile-span peak below
	// already deferred to (dashboardCycleHeroFertileSpan) and the one
	// PublishedStats clears the fertility fields against. It, not
	// AwaitingFirstCycle alone, is the gate here: AwaitingFirstCycle is only ONE
	// of the reasons this predicate suppresses (unpredictable-cycle mode and a
	// pregnancy pause are the others), and the hero is built from
	// confirmedStats — the pre-publication copy — so it must defer to the same
	// floor PublishedStats applies rather than a narrower one of its own.
	fertilitySuppressed := cycleContext.FertilitySuppressed

	ovulationDay, confirmedAnchor := dashboardCycleHeroOvulationDay(stats, cycleContext, cycleLength, cycleStart, location)
	// A window running past the published ovulation (the range mode's) makes
	// that day the band's left edge for the header (ovulationTimingUndetermined),
	// so the cards take it too; the average-based projection would open the band
	// on another day and the cells would answer differently from the header.
	undeterminedEnd := dashboardCycleHeroUndeterminedEnd(stats, cycleStart, location, fertilitySuppressed)
	if undeterminedEnd > 0 && !confirmedAnchor {
		ovulationDay = CalendarDaysBetween(cycleStart, CalendarDay(stats.OvulationDate, location)) + 1
	}
	// The header phase and the fertile peak both read the running cycle's
	// published ovulation (median-first), while CalcOvulationDay above runs on
	// the average-first reference length: on a skewed history the two sit a day
	// apart, and the "today" marker stood on an ovulation cell beside a header
	// saying "luteal" (WEB-500). The published day anchors the cards whenever it
	// fits the same geometry the projected branch requires; otherwise the
	// projection stays, so this never hides a ribbon that rendered before.
	// Range mode keeps the projection: its published day is a range's anchor,
	// not the point estimate the header names.
	if !confirmedAnchor && undeterminedEnd == 0 && !fertilitySuppressed && !cycleContext.DisplayOvulationUseRange && !stats.OvulationImpossible && !stats.OvulationDate.IsZero() && !cycleStart.IsZero() {
		published := CalendarDaysBetween(cycleStart, CalendarDay(stats.OvulationDate, location)) + 1
		if published > refusalPeriodLength+1 && published <= cycleLength {
			ovulationDay = published
		}
	}
	if confirmedAnchor {
		// A confirmed day is an OBSERVATION; the projected periodLength above it
		// is a projection of the average. When they disagree the observation
		// narrows the menstrual/follicular split (and every card and cell that
		// reads periodLength below), rather than the projection hiding the whole
		// ribbon out from under the cohort that tracks its temperatures most
		// closely. The only refusal left here is geometric impossibility —
		// see the comment on dashboardCycleHeroOvulationDay for why the confirmed
		// branch drops the periodLength+1 floor the projected branch still needs.
		if ovulationDay < 2 || ovulationDay > cycleLength {
			return DashboardCycleHero{}
		}
		periodLength = min(periodLength, ovulationDay-1)
	} else if ovulationDay <= refusalPeriodLength+1 || ovulationDay > cycleLength {
		return DashboardCycleHero{}
	} else if !fertilitySuppressed {
		// The menstrual card gives way to the ovulation day, as the calendar's band
		// and resolveCyclePhase do. A suppressed tier keeps the whole period: a card
		// cut there would end one day before the day it withholds.
		periodLength = min(periodLength, ovulationDay-1)
	}

	currentDay := stats.CurrentCycleDay
	// The ribbon geometry (axis, day cells, the "today" marker) stays visible
	// under FERTILITY suppression — the owner rejected hiding the whole hero for
	// that tier; the overdue gate is refused earlier, in
	// canRenderDashboardCycleHero, for the reason stated there — but the parts
	// that NAME the ovulation day go quiet: the current-phase
	// label and the phase-card breakdown both stop revealing anything past the
	// menstrual card, which is read off recorded bleeding rather than the
	// suppressed ovulation projection.
	currentPhase := dashboardCycleHeroCurrentPhase(stats.CurrentPhase, currentDay, periodLength, ovulationDay, cycleLength, fertilitySuppressed)
	// The fallback above resolves "unknown" off the ribbon's own geometry, so a
	// day resolveCyclePhase left unnamed because the window still calls it
	// fertile past the published ovulation day would come back "luteal" here —
	// on the header the dashboard prints in place of the published phase. The
	// same rule decides it on both. It overrides only what that fallback
	// invented: a phase resolveCyclePhase named is already its answer, and a
	// bleeding day logged inside the band is "menstrual" there before the rule
	// is asked. A suppressed tier keeps its own answer.
	if !fertilitySuppressed && stats.CurrentPhase == "unknown" && ovulationTimingUndetermined(stats, input.Today) {
		currentPhase = "unknown"
	}
	// Once the ovulation has rolled, the header names the phase the JSON overview
	// reads against the rolled window, not one off this ribbon's running-cycle
	// geometry: the two disagreed on exactly the days the window moved. The cards
	// are built from that header phase, so the card flagged IsCurrent follows it,
	// while the ribbon cells keep the running cycle's geometry (a cell takes its
	// phase from the card whose day range holds it), so today's cell can sit in a
	// card other than the flagged one, or in none flagged: the accepted split.
	// IsCurrent has no production reader today — no template renders PhaseCards
	// and the cell mapping reads only the day ranges — so the flag is data the
	// hero carries, not a highlight any page draws; only tests read it.
	if cycleContext.MovedWindow.Reconciled {
		currentPhase = cycleContext.MovedWindow.CurrentPhase
	}
	phaseCards := dashboardCycleHeroPhaseCards(currentPhase, periodLength, ovulationDay, cycleLength, fertilitySuppressed, undeterminedEnd)

	startWindow := dashboardCycleHeroStartWindow(cycleContext, cycleStart)
	axisDays := dashboardCycleHeroAxisDays(cycleLength, startWindow)
	days := dashboardCycleHeroDays(
		axisDays,
		currentDay,
		phaseCards,
		startWindow,
		dashboardCycleHeroFertileSpan(stats, cycleContext, cycleStart, location),
		dashboardCycleHeroLoggedDays(input.Logs, cycleStart, input.Today, location),
		periodLength,
	)
	dashboardCycleHeroMarkScale(days, currentDay)

	return DashboardCycleHero{
		Visible:          true,
		Approximate:      dashboardCycleHeroApproximate(cycleContext, startWindow),
		CurrentDay:       currentDay,
		CycleLength:      cycleLength,
		AxisDays:         axisDays,
		AxisTruncated:    dashboardCycleHeroUncappedAxisDays(cycleLength, startWindow) > dashboardCycleHeroMaxAxisDays,
		CurrentPhase:     currentPhase,
		PhaseCards:       phaseCards,
		Days:             days,
		Legend:           dashboardCycleHeroLegendFor(days),
		TodayMarkerAlign: dashboardCycleHeroTodayMarkerAlign(currentDay, axisDays),
		Ring:             dashboardCycleHeroRingFor(days, cycleLength, currentDay),
	}
}

// dashboardCycleHeroScaleGap is how many cells apart two scale labels must sit
// to stay legible at phone width, where a cell is a few pixels wide.
const dashboardCycleHeroScaleGap = 3

func dashboardCycleHeroMarkScale(days []DashboardCycleHeroDay, currentDay int) {
	if len(days) == 0 {
		return
	}
	last := len(days)
	for index := range days {
		day := days[index].Day
		switch day {
		case currentDay:
			days[index].ScaleLabel = true
		case 1, last:
			todayOnAxis := currentDay >= 1 && currentDay <= last
			days[index].ScaleLabel = !todayOnAxis || absInt(day-currentDay) >= dashboardCycleHeroScaleGap
		}
	}
}

func dashboardCycleHeroTodayMarkerAlign(currentDay int, axisDays int) string {
	switch {
	case currentDay <= dashboardCycleHeroScaleGap:
		return "start"
	case currentDay > axisDays-dashboardCycleHeroScaleGap:
		return "end"
	default:
		return "center"
	}
}

func dashboardCycleHeroLegendFor(days []DashboardCycleHeroDay) DashboardCycleHeroLegend {
	legend := DashboardCycleHeroLegend{}
	seen := map[string]bool{}
	for _, day := range days {
		if day.Phase != phaseBeyondProjectedCycle && !seen[day.Phase] {
			seen[day.Phase] = true
			legend.Phases = append(legend.Phases, day.Phase)
		}
		if day.IsFertile {
			legend.Fertile = legend.Fertile.extend(day.Day)
		}
		if day.IsPredictedFlow {
			legend.PredictedFlow = legend.PredictedFlow.extend(day.Day)
		}
		if day.IsStartWindow {
			if count := len(legend.StartWindowPhases); count == 0 || legend.StartWindowPhases[count-1] != day.Phase {
				legend.StartWindowPhases = append(legend.StartWindowPhases, day.Phase)
			}
			legend.StartWindow = legend.StartWindow.extend(day.Day)
		}
		legend.Logged = legend.Logged || day.IsLogged
		if day.IsLogged {
			if count := len(legend.LoggedRuns); count > 0 && legend.LoggedRuns[count-1].EndDay == day.Day-1 {
				legend.LoggedRuns[count-1].EndDay = day.Day
			} else {
				legend.LoggedRuns = append(legend.LoggedRuns, DashboardCycleHeroDayRange{StartDay: day.Day, EndDay: day.Day})
			}
			legend.LoggedDays++
			legend.LoggedSpan = legend.LoggedSpan.extend(day.Day)
		}
	}
	legend.LoggedRunsCondensed = len(legend.LoggedRuns) > maxSpokenLoggedRuns
	return legend
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// dashboardCycleHeroOvulationDay anchors the phase-card geometry — and so the
// "ovulation" card and dashboardCycleHeroCurrentPhase's own fallback — on the
// same day dashboardCycleHeroFertileSpan already peaks on: the confirmed
// OvulationDate, read as a cycle day off the same cycleStart, rather than a
// second, independent CalcOvulationDay projection. Left unconditional, this
// anchor also fires for an account with no confirmed shift, whose
// stats.OvulationDate is a MEDIAN-driven projection (DashboardProjectionCycleLength)
// while the ribbon's own geometry — cycleLength here — is the AVERAGE
// (DashboardCycleReferenceLength); a median well above the average lands that
// date's cycle day outside the ribbon and the bounds check below silently
// hides the hero for an owner who never recorded a thermal shift. So the
// confirmed date is only trusted when cycleContext.DisplayOvulationConfirmed
// says a resolver actually substituted it; otherwise this falls back to the
// same CalcOvulationDay(cycleLength, LutealPhase) projection used before
// confirmed-shift anchoring existed.
//
// The two callers apply two DIFFERENT bounds, because the two returned days
// carry different guarantees. The projected branch's caller still requires
// ovulationDay > periodLength+1: CalcOvulationDay is itself a projection
// built from the SAME AveragePeriodLength periodLength projects, so a day it
// places inside or one after the projected period is that projection
// disagreeing with itself, not a real cycle — a legitimate refusal to render.
// The confirmed branch's caller drops that floor to the geometric minimum
// (ovulationDay >= 2): the day is an OBSERVATION the detector read off
// recorded temperatures, periodLength is still a projection of the average,
// and when an observation lands inside or before the projected period the
// observation narrows periodLength instead — the projection has no standing
// to hide a ribbon an observation can place. Only ovulationDay > cycleLength
// stays a refusal on both branches: that is a day past the ribbon's own axis,
// which no clamp on periodLength can fix.
// A suppressed tier never trusts the confirmed anchor: ResolveConfirmedCycleStats
// and PublishedStats already withhold the confirmed OvulationDate for exactly
// this cohort, and letting the hero substitute it anyway — even only to narrow
// periodLength below — would place the observation's day one past the
// menstrual card the ribbon still draws, naming it by construction.
func dashboardCycleHeroOvulationDay(stats CycleStats, cycleContext DashboardCycleContext, cycleLength int, cycleStart time.Time, location *time.Location) (int, bool) {
	if !cycleContext.FertilitySuppressed && cycleContext.DisplayOvulationConfirmed && !stats.OvulationDate.IsZero() && !cycleStart.IsZero() {
		return CalendarDaysBetween(cycleStart, CalendarDay(stats.OvulationDate, location)) + 1, true
	}
	projected, _ := CalcOvulationDay(cycleLength, stats.LutealPhase)
	return projected, false
}

// canRenderDashboardCycleHero decides whether the ribbon may be drawn at all.
//
// NextPeriodEstimatePaused is the decision the cycle context already resolved,
// read rather than re-derived, and it is not the day-inside-the-length test above
// it: cycleLength here is the average-first reference, which a merged cycle
// inflates, while the gate is measured against the shorter length. Cycle day
// 61 sat inside a 96-day reference, so the ribbon drew a 96-day projected cycle
// map — projected days and a projected ovulation day among them — beside a header
// saying the estimate is paused. A projected window the gate withheld may not be
// drawn by any surface, this one included: a suppressed cycle map is not a cycle
// map that stays honest.
//
// This is a stricter refusal than the fertility tier's, and deliberately so. That
// tier keeps the ribbon and quiets only the parts that NAME the ovulation day
// (see the comment on currentPhase in BuildDashboardCycleHero), because the axis
// itself is still a length the account can be shown to be inside. Past the
// overdue gate nothing on the ribbon survives that test: the axis length is the
// inflated reference, the start window is a withheld date, and the "today" marker
// sits outside the projection that produced them. Pinned from the outside by
// TestLongCycleGateSuppressesEverySurfaceWhenAMergedCycleInflatesTheAverage.
func canRenderDashboardCycleHero(cycleLength int, stats CycleStats, cycleContext DashboardCycleContext) bool {
	return cycleLength > 0 &&
		stats.CurrentCycleDay > 0 &&
		stats.CurrentCycleDay <= cycleLength &&
		!cycleContext.NextPeriodEstimatePaused &&
		!cycleContext.PredictionDisabled &&
		!cycleContext.CycleDataStale &&
		!cycleContext.DisplayNextPeriodPrompt &&
		!cycleContext.DisplayNextPeriodNeedsData &&
		!cycleContext.DisplayOvulationNeedsData &&
		!cycleContext.DisplayOvulationImpossible
}

// The next-period half is approximate only through the window the ribbon
// actually draws: a header range the ribbon leaves out (it belongs to the next
// cycle) has nothing on the ribbon to qualify.
func dashboardCycleHeroApproximate(cycleContext DashboardCycleContext, startWindow dashboardCycleHeroDaySpan) bool {
	return startWindow.Present ||
		cycleContext.DisplayOvulationUseRange ||
		!cycleContext.DisplayOvulationExact
}

// dashboardCycleHeroPhaseCards splits the cycle into cards for the ribbon's
// phase breakdown. The menstrual card is the only NAMED phase that survives
// suppression: it is read off recorded bleeding (periodLength), never off the
// ovulation day, so it carries nothing the shared fertility gate withholds.
// The follicular, ovulation and luteal cards all have a boundary defined IN
// TERMS OF ovulationDay — cutting any one of them in would still spell the day
// out through its StartDay/EndDay, so all three drop together rather than only
// the "ovulation" card whose name is the obvious tell. What replaces them is
// one card carrying no boundary of its own, so that the days keep a status
// instead of falling through to "beyond".
//
// undeterminedEnd > ovulationDay inserts an "unknown" card over
// (ovulationDay, undeterminedEnd] and starts luteal after it: the cells say
// what the header says on those days (ovulationTimingUndetermined).
func dashboardCycleHeroPhaseCards(currentPhase string, periodLength int, ovulationDay int, cycleLength int, fertilitySuppressed bool, undeterminedEnd int) []DashboardCycleHeroPhaseCard {
	cards := []DashboardCycleHeroPhaseCard{
		{
			Phase:     "menstrual",
			StartDay:  1,
			EndDay:    periodLength,
			IsCurrent: currentPhase == "menstrual",
		},
	}
	if fertilitySuppressed {
		// periodLength < cycleLength is the caller's invariant, not a case to
		// re-test: BuildDashboardCycleHero returns an empty hero above when the
		// projected period fills the cycle, and the confirmed branch only ever
		// lowers periodLength. The three unsuppressed cards below rest on the
		// same guarantee, and guarding only this one would have bought a test
		// that exercises a state the ribbon cannot be built in.
		cards = append(cards, DashboardCycleHeroPhaseCard{
			Phase:     phaseFertilityWithheld,
			StartDay:  periodLength + 1,
			EndDay:    cycleLength,
			IsCurrent: currentPhase == phaseFertilityWithheld,
		})
		return cards
	}
	cards = append(cards,
		DashboardCycleHeroPhaseCard{
			Phase:     "follicular",
			StartDay:  periodLength + 1,
			EndDay:    ovulationDay - 1,
			IsCurrent: currentPhase == "follicular",
		},
		DashboardCycleHeroPhaseCard{
			Phase:     "ovulation",
			StartDay:  ovulationDay,
			EndDay:    ovulationDay,
			IsCurrent: currentPhase == "ovulation",
		},
	)
	lutealStart := ovulationDay + 1
	if undeterminedEnd > ovulationDay {
		cards = append(cards, DashboardCycleHeroPhaseCard{
			Phase:     "unknown",
			StartDay:  ovulationDay + 1,
			EndDay:    min(undeterminedEnd, cycleLength),
			IsCurrent: currentPhase == "unknown",
		})
		lutealStart = undeterminedEnd + 1
	}
	return append(cards, DashboardCycleHeroPhaseCard{
		Phase:     "luteal",
		StartDay:  lutealStart,
		EndDay:    cycleLength,
		IsCurrent: currentPhase == "luteal",
	})
}

// dashboardCycleHeroUndeterminedEnd is the cycle day the fertile window ends on
// when it runs past the published ovulation day — only the irregular range
// mode's widened window does — and 0 otherwise, so every other ribbon keeps
// its cards. A non-zero answer also moves the ribbon's projected ovulation card
// onto the published day (BuildDashboardCycleHero). The suppressed tier never
// gets one: its cards name no ovulation day at all.
func dashboardCycleHeroUndeterminedEnd(stats CycleStats, cycleStart time.Time, location *time.Location, fertilitySuppressed bool) int {
	if fertilitySuppressed || cycleStart.IsZero() || stats.OvulationImpossible || stats.OvulationDate.IsZero() || stats.FertilityWindowEnd.IsZero() {
		return 0
	}
	windowEnd := CalendarDay(stats.FertilityWindowEnd, location)
	if !windowEnd.After(CalendarDay(stats.OvulationDate, location)) {
		return 0
	}
	return CalendarDaysBetween(cycleStart, windowEnd) + 1
}

// dashboardCycleHeroDaySpan is a closed [StartDay, EndDay] run of cycle days,
// 1-based like the cycle day itself. A zero-value span covers nothing.
type dashboardCycleHeroDaySpan struct {
	StartDay int
	EndDay   int
	PeakDay  int
	Present  bool
}

func (span dashboardCycleHeroDaySpan) covers(day int) bool {
	return span.Present && day >= span.StartDay && day <= span.EndDay
}

// dashboardCycleHeroStartWindow is the run of days the NEXT period may start
// on: the window the header prints, read from the context that resolved it
// (ResolveProjectionRanges on the projection, plus the header's own
// withholding), never a second derivation. That projection is the period that
// closes the cycle opened at cycleStart (DashboardUpcomingPredictions keeps it
// there until the overdue gate), so the window is always this ribbon's own.
func dashboardCycleHeroStartWindow(cycleContext DashboardCycleContext, cycleStart time.Time) dashboardCycleHeroDaySpan {
	if cycleStart.IsZero() || !cycleContext.DisplayNextPeriodUseRange {
		return dashboardCycleHeroDaySpan{}
	}
	windowStart, windowEnd := cycleContext.DisplayNextPeriodRangeStart, cycleContext.DisplayNextPeriodRangeEnd
	return dashboardCycleHeroSpanFromDates(cycleStart, windowStart, windowEnd, time.Time{})
}

// dashboardCycleHeroFertileSpan is the fertile window as the calendar shades
// it, with the ovulation day as its peak. It gates on FertilitySuppressed —
// FertilityProjectionSuppressed(user, stats) resolved once on the context —
// rather than AwaitingFirstCycle alone: the first-cycle floor is only ONE of
// the reasons that predicate withholds the fertile half (unpredictable-cycle
// mode and a pregnancy pause are the other two), and this span must defer to
// the same floor every other fertility surface — the calendar grid, the .ics
// feed, the published stats copy — already defers to, or an account
// suppressed for one of those other two reasons would still see the peak here.
func dashboardCycleHeroFertileSpan(stats CycleStats, cycleContext DashboardCycleContext, cycleStart time.Time, location *time.Location) dashboardCycleHeroDaySpan {
	if cycleContext.FertilitySuppressed || cycleStart.IsZero() {
		return dashboardCycleHeroDaySpan{}
	}
	return dashboardCycleHeroSpanFromDates(
		cycleStart,
		CalendarDay(stats.FertilityWindowStart, location),
		CalendarDay(stats.FertilityWindowEnd, location),
		CalendarDay(stats.OvulationDate, location),
	)
}

func dashboardCycleHeroSpanFromDates(cycleStart time.Time, start time.Time, end time.Time, peak time.Time) dashboardCycleHeroDaySpan {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return dashboardCycleHeroDaySpan{}
	}

	startDay := CalendarDaysBetween(cycleStart, start) + 1
	endDay := CalendarDaysBetween(cycleStart, end) + 1
	if endDay < 1 {
		return dashboardCycleHeroDaySpan{}
	}
	if startDay < 1 {
		startDay = 1
	}

	span := dashboardCycleHeroDaySpan{StartDay: startDay, EndDay: endDay, Present: true}
	if !peak.IsZero() {
		span.PeakDay = CalendarDaysBetween(cycleStart, peak) + 1
	}
	return span
}

// dashboardCycleHeroLoggedDays reports which cycle days carry a recorded entry.
// Only days up to today can: a future day has nothing to record, and marking one
// would put a fact on the estimate side of the ribbon.
func dashboardCycleHeroLoggedDays(logs []models.DailyLog, cycleStart time.Time, today time.Time, location *time.Location) map[int]bool {
	if cycleStart.IsZero() {
		return nil
	}

	logged := make(map[int]bool, len(logs))
	for _, logEntry := range logs {
		if !DayHasData(logEntry) {
			continue
		}

		localDay := CalendarDay(logEntry.Date, location)
		if localDay.Before(cycleStart) || (!today.IsZero() && localDay.After(today)) {
			continue
		}

		dayNumber := CalendarDaysBetween(cycleStart, localDay) + 1
		if dayNumber >= 1 {
			logged[dayNumber] = true
		}
	}
	return logged
}

func dashboardCycleHeroUncappedAxisDays(cycleLength int, startWindow dashboardCycleHeroDaySpan) int {
	axisDays := cycleLength
	if startWindow.Present && startWindow.EndDay > axisDays {
		axisDays = startWindow.EndDay
	}
	return axisDays
}

func dashboardCycleHeroAxisDays(cycleLength int, startWindow dashboardCycleHeroDaySpan) int {
	axisDays := dashboardCycleHeroUncappedAxisDays(cycleLength, startWindow)
	if axisDays > dashboardCycleHeroMaxAxisDays {
		axisDays = dashboardCycleHeroMaxAxisDays
	}
	return axisDays
}

func dashboardCycleHeroDays(
	axisDays int,
	currentDay int,
	phaseCards []DashboardCycleHeroPhaseCard,
	startWindow dashboardCycleHeroDaySpan,
	fertile dashboardCycleHeroDaySpan,
	logged map[int]bool,
	periodLength int,
) []DashboardCycleHeroDay {
	days := make([]DashboardCycleHeroDay, 0, axisDays)
	for day := 1; day <= axisDays; day++ {
		days = append(days, DashboardCycleHeroDay{
			Day:         day,
			Phase:       dashboardCycleHeroPhaseForDay(day, phaseCards),
			IsToday:     day == currentDay,
			IsProjected: day > currentDay,
			IsLogged:    logged[day],
			// A recorded day is never repainted as an estimate: the fertile
			// shading and the projected-flow texture belong to what is still
			// ahead, and the fertile window keeps its shading in the past
			// because it is where the recorded temperatures were taken.
			IsFertile:       fertile.covers(day),
			IsFertilePeak:   fertile.Present && fertile.PeakDay == day,
			IsStartWindow:   startWindow.covers(day),
			IsPredictedFlow: day > currentDay && day <= periodLength,
		})
	}
	return days
}

func dashboardCycleHeroPhaseForDay(day int, phaseCards []DashboardCycleHeroPhaseCard) string {
	for _, card := range phaseCards {
		if day >= card.StartDay && day <= card.EndDay {
			return card.Phase
		}
	}
	return phaseBeyondProjectedCycle
}

// dashboardCycleHeroCurrentPhase names today's phase. The resolution below is
// unchanged from before suppression was a concern; fertilitySuppressed only
// filters the RESULT, because "menstrual" is read off recorded bleeding
// (periodLength) while every other branch is defined in terms of
// ovulationDay — the follicular/ovulation/luteal split the fertility gate
// withholds. A suppressed tier keeps "menstrual" and answers "withheld" for
// anything else, rather than resolving a phase whose boundary names the day.
// The status line and the ribbon cells below it are one widget answering about
// one cycle, so the header says the same word the cells do; a second spelling
// for the same suppression is a second answer.
func dashboardCycleHeroCurrentPhase(currentPhase string, currentDay int, periodLength int, ovulationDay int, cycleLength int, fertilitySuppressed bool) string {
	resolved := currentPhase
	switch currentPhase {
	case "menstrual", "ovulation", "luteal", "follicular":
		// Trust the caller's own classification as-is.
	default:
		switch {
		case currentDay >= 1 && currentDay <= periodLength:
			resolved = "menstrual"
		case currentDay == ovulationDay:
			resolved = "ovulation"
		case currentDay > ovulationDay && currentDay <= cycleLength:
			resolved = "luteal"
		default:
			resolved = "follicular"
		}
	}

	if fertilitySuppressed && resolved != "menstrual" {
		// The menstrual card is not cut at the ovulation day on this tier, so a
		// "withheld" inside it would single that day out.
		if currentDay >= 1 && currentDay <= periodLength {
			return "menstrual"
		}
		return phaseFertilityWithheld
	}
	return resolved
}
