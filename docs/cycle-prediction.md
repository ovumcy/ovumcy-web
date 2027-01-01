# Cycle prediction — how the math works

This document describes, in full, how ovumcy estimates ovulation, the fertile
window, and the next period. It exists so that anyone — users, contributors,
auditors — can read exactly what the app computes and verify it against the
code. It covers what is computed; whether a given estimate is *shown* is a
separate gate, and the one that withholds the whole fertility half until the
account completes three cycles is described under "Early cycles" below.
The worked examples below are mirrored 1:1 by automated reference tests
(`internal/services/cycles_reference_test.go`), so the documentation and the
implementation cannot silently drift apart.

> [!IMPORTANT]
> **This is a calendar-based estimate, not medical advice and not a method of
> contraception.** Predictions are statistical guesses derived from cycle
> dates. They cannot detect ovulation, do not account for illness, stress,
> medication, or hormonal conditions, and are unreliable for irregular cycles.
> Do not rely on them to avoid or achieve pregnancy. Consult a qualified
> healthcare professional for medical decisions.

## Inputs

| Input | Meaning | Source |
|-------|---------|--------|
| `periodStart` | First day of the current menstrual period (cycle day 1) | Where a cycle starts, by the rule below |
| `cycleLength` | Length of the cycle in days | Median of observed cycles, or the user's configured value |
| `lutealPhase` | Days that **follow** ovulation, up to and including the day before the next period | **14-day** default, refined toward the owner's own value from logged BBT / cervical-mucus signals when enough cycles carry them |

## Where a cycle starts

One rule decides it, and every surface reads the same answer: the count of
completed cycles, their lengths, the last period start, the dashboard's cycle
day, the calendar's "recorded" day, the stats insights and the luteal-phase
inference. Two screens cannot disagree about the same history.

Period days that sit fewer than five clear days apart form one bleeding
episode. An episode opens a cycle when it has any of:

- two or more consecutive non-spotting period days;
- a non-spotting day the owner marked as a cycle start (and did not mark as
  uncertain);
- a lone non-spotting period day dated today or yesterday — the period may still
  be running. It stops counting once a later day passes without a second period
  day.

The cycle starts on the earliest qualifying day of the episode, and an explicit
mark wins over the run. Spotting never opens a cycle, even when marked: a day
whose flow is spotting, or whose only bleeding signal is the Spotting symptom
with no flow chosen. A lone bleeding day that qualifies under none of the above
starts no cycle and does not split the cycle around it. A start marked as
uncertain ("Mark anyway" after the short-gap warning) counts as no mark: the
episode opens a cycle, or not, by the unmarked rules above. A history that records each
period as a single unmarked day older than yesterday therefore holds no cycles
for those periods; marking each such day as a cycle start restores them.

The start date stored at onboarding (the last period start) is a boundary of its
own. It joins the grouping as a marked, non-spotting day, so a logged episode it
falls inside or adjoins yields one start, not two. A start dated in the future is
ignored. The statistics read the last two years of entries and the calendar the
months around its page; a stored start whose period ended before the first day
read counts there only while no later start is known, because the days between
were not read and the span is not one cycle. Finishing setup logs the start date as a period day carrying the
cycle-start mark (alone when auto-fill is off, as the first day of the fill when
it is on); an account set up before that keeps a start with no logged day, which
the rest of this paragraph describes. Un-ticking the period on the start date, or deleting that day, clears
the stored start. A start day with no entry shows its period ticked in the day
editor and in the dashboard's Today form, and each form posts a hidden field
saying the tick came from the stored start; saving either form unticked clears
the start too. Saving it with the box still ticked, adding a mood or a symptom
to a non-period entry there, or a JSON write of that date without the period
(which never showed the tick) leaves it in place. Moving the start in Settings
writes the new start's days as onboarding would, through the period's last day
or the owner's local today, whichever comes first. When auto-fill is on in the
stored settings and the move corrects the old date — the old start still opens
the newest cycle and the new one is earlier, or less than a shortest cycle (15
days) later — it also removes the days the old start's fill wrote: the run from
the old start that one fill write produced, stopping at the first day that is
missing, carries anything the owner entered, or was written by another save.
Only a fill written as one cohort of at least two days is removed: unless the
old start and the day after it share one write, nothing goes. So a period day
ticked by hand is never removed, a period length of 1 is never cleared, an
onboarding completed on its own start day wrote that one day only, and an
install onboarded before this release (whose fill carries a stamp per day)
keeps its old fill days on a move, as it did before. Otherwise the old fill would
remain a boundary of its own and leave a phantom short cycle. A later move keeps
the old days as history. The Settings page sends which of these days it showed,
and a correction that would take other ones, such as a day restored since, is
refused and writes nothing.
With auto-fill on, a day ticked as a new period start fills the days after it.
The fill passes over days already in the period and stops at the first day that
holds other data. Taking a tick back starts those days from scratch: an empty
day un-ticked earlier is filled again when a day before it is ticked.
A move that corrects the old date, with auto-fill on or off, also takes the
logged cycle-start mark (and the uncertain flag) off the old start's day; a day
left with nothing else (a period day with no flow beyond the default and no
symptom, note, mood, BBT, mucus, test, sex activity or cycle factor) is deleted,
a day carrying other data keeps it. The new start is written as a period day
carrying the cycle-start mark, as onboarding writes it, and a start after the
owner's today writes no day. Marking a different day as the cycle start in the
same period replaces the competing mark; when the replaced mark sat on the
stored start, the stored start moves to the newly marked day in the same
transaction, so the grouping sees one start. Replacing any other mark leaves the
stored start alone.
An export over a requested range omits the stored start when
it lies outside that range.

Recorded deviation from the redesign mockups: onboarding's auto-fill switch
starts off, where the mockup draws it on. Decided: keep off (privacy: no
unrequested prefill) / why: a prefilled run of period days is health data the
owner never entered / reversible by: changing the default in onboarding's form
state, with the recorded decision revisited.

The pregnancy pause reads the same rule without the today-or-yesterday
allowance: a positive test pauses predictions until a boundary falls on a later
calendar day, so a marked start or an unmarked two-day bleed lifts it, while a
single bleeding day (even one dated today or marked as an uncertain start) or a
spotting day does not.

## The model

The model rests on one physiological assumption: **the luteal phase (the days
after ovulation, up to the next period) is relatively stable per person** —
modelled at ~14 days by default, and refined toward the owner's own value when
logged signals allow — while the follicular phase (period → ovulation) absorbs
the variation in cycle length. So ovulation is counted *backwards* from the next
expected period.

**Known bias of the default.** The 14-day default follows the classic textbook
figure (Lenton 1984: about 14.1 ± 1.4 days). The largest real-world dataset
(Bull et al., *npj Digit Med* 2019, 612,613 cycles) finds a mean luteal phase of
12.4 ± 2.4 days, so for an owner whose luteal phase has not been refined from
their own signals the estimated ovulation and the end of the fertile window sit
about 1.6 days earlier than that average, and the real ovulation more often falls
after the window than inside it. This is a deliberate, owner-approved choice: the
copy never says "not fertile" (the API reports a day outside the window as
`outside_estimated_window`), the not-medical-advice and not-contraception disclaimer is
on every prediction surface, and logged BBT or cervical-mucus signals replace the
default as soon as they allow.

### Constants

| Constant | Value | Role |
|----------|-------|------|
| `defaultLutealPhaseDays` | 14 | Default luteal phase, used when it is not refined from logged signals |
| `minLutealPhaseDays` | 10 | Lower clamp for the luteal phase (engineering heuristic, not a clinical boundary) |
| `minOvulationCycleDay` | 5 | Ovulation may not fall before cycle day 5 (engineering heuristic, no clinical source) |
| (min cycle for a prediction) | 15 | `minLutealPhaseDays + minOvulationCycleDay` |

### Step 1 — resolve the luteal phase

```
luteal ≤ 0          → 14   (default)
0 < luteal < 10     → 10   (minimum)
luteal ≥ 10         → luteal
```

### Step 2 — ovulation day (1-based, within the cycle)

```
if cycleLength < 15:                      no prediction
maxSupportedLuteal = cycleLength − 5
if resolvedLuteal > maxSupportedLuteal:   resolvedLuteal = maxSupportedLuteal   (prediction marked non-exact)
ovulationDay = cycleLength − resolvedLuteal
if ovulationDay < 5:                      no prediction
```

`periodStart` is cycle day 1, so the ovulation **date** is
`periodStart + (ovulationDay − 1)` days.

### Step 2a — the same arithmetic, run backwards

Personalization travels this arithmetic in the other direction: an ovulation
*observed* from logged signals is turned back into the `lutealPhase` the step
above consumes. That is Step 2 solved for the luteal phase, and nothing more:

```
observedLuteal = cycleLength − observedOvulationDay
```

Both directions have to use one indexing, or an observation trains a value that
predicts a different day than the one observed. What using one buys:

> An ovulation observed on cycle day **N** predicts cycle day **N** again on a
> next cycle of the same length — unless the luteal phase that observation
> implies no longer fits the cycle, in which case Step 2's clamp applies and the
> prediction is marked non-exact.

The exception is not hypothetical, so the table below carries a row for it: on a
15-day cycle an ovulation observed on day 4 implies an 11-day luteal phase, which
is physiologically ordinary and still more than that cycle can hold, and the
reserve clamp is what stops the estimate from landing before cycle day 5. The
table is asserted row for row by
`TestLutealPhaseRoundTrip_ReferenceVectors`. The invariant itself is a claim
about the *observation* path, so it is pinned where that path runs, by
`TestInferredLutealPhaseRoundTripsThroughPrediction` and
`TestInferredLutealPhaseReachesTheOwnerSurfacesThroughTheBaseline`: those read an
ovulation out of logged temperature or mucus entries and follow it all the way to
a rendered date. A test of the two formulas alone could never have caught the
drift, and not by oversight: they are exact inverses by construction, so the pair
always agrees. What drifted was a third thing — the step that read an ovulation
out of the logs and worked out which argument to hand them.

| cycleLength | observed ovulation | → lutealPhase | → predicted ovulation |
|-------------|--------------------|---------------|-----------------------|
| 28 | day 14 | 14 (the model default) | day 14 |
| 28 | day 15 | 13 | day 15 |
| 21 | day 8  | 13 | day 8  |
| 35 | day 21 | 14 | day 21 |
| 40 | day 26 | 14 | day 26 |
| 30 | day 20 | 10 (equal to the floor, not clamped to it) | day 20 |
| 15 | day 4  | 11, clamped to 10 by Step 2 | day 5 (non-exact) |

The parameter counts the days that *follow* ovulation, so it is one day shorter
than the calendar span from the ovulation date to the next period start — that
span counts the ovulation day itself. Measuring that span and feeding it back in
as the parameter moved every personalized prediction one day early, the
ovulation date and both fertile-window edges alike.

### Step 3 — fertile window

The fertile window is the **6-day range ending on ovulation day**, reflecting
that sperm can survive several days and the egg is viable for about a day:

```
fertilityEnd   = ovulationDate
fertilityStart = ovulationDate − 5 days
if fertilityStart < periodStart:  fertilityStart = periodStart   (short-cycle clamp)
```

On short cycles the window may overlap menstruation; it is never allowed to
start before the period.

**Irregular range mode — the current cycle only.** An account with
irregular-cycle mode on and at least three completed cycles is shown a range of
possible ovulation days, so its current cycle's window is widened to cover that
range: it runs from the shortest recent cycle's window start to the longest
recent cycle's ovulation day, each placed by the same arithmetic as above.

```
fertilityStart = window(minCycleLength).fertilityStart   (clamp included; periodStart
                                                          when no ovulation fits)
fertilityEnd   = window(maxCycleLength).ovulationDate
```

The published ovulation date stays the median one, so it can sit in the middle
of this window. On the days after it, up to the window's last day, no phase is
named (the phase is `unknown`): the ovulation may still be ahead, and "luteal"
would say it is behind. A day with bleeding logged on it stays `menstrual` —
a recorded fact outranks the rule. The window can run past the projected next period;
it is not cut there, and the calendar marks those days as both. The cycles
chained after the current one carry no fertility at all in this mode: they have
no range of their own, and a median window there would be a projection of a
projection drawn as if it were measured.

### Fertility horizon

The fertile window and the ovulation day are shown on the running cycle and the
cycle after it (N+1) only — in irregular range mode on the running cycle only.
Each chained cycle adds the per-cycle spread (SD about 2–3 days) to the one
before it, so by N+3 the error is wider than the window itself: a projection
past its own reference range, which is suppressed, not qualified. The predicted
periods keep the full calendar horizon. The `.ics` feed follows the same rule:
no ovulation event past N+1, none past the running cycle in range mode.

### Step 4 — next period

```
nextPeriodStart = periodStart + cycleLength days
```

A prediction is only returned when the ovulation date falls strictly before the
next period start.

How many days that period is shown for comes from the recorded ones. The length of
a recorded period is the unbroken run of period days from the cycle's start, up to
**14** days, the longest period length the settings accept: a longer run counts as
14, and a day without a period entry ends the count. The predicted length is the
rounded average over the last six cycles. The current cycle joins that average once
as many days as the configured period length have passed since its start; before the
first completed cycle the predicted length is the configured value itself. The limit
is an engineering choice, not a clinical boundary, and no stored day changes because
of it.

In a cycle of ordinary length, a period of 12 to 14 days can reach the predicted
ovulation day. For the running cycle, the predicted period then ends the day before
the ovulation, in the calendar and on the dashboard's cycle ring; a logged day stays
logged.

## Worked examples

These are the exact cases asserted by the reference tests.

| periodStart | cycleLength | lutealPhase | → ovulation | fertile window | next period | exact? |
|-------------|-------------|-------------|-------------|----------------|-------------|--------|
| 2026-03-10 | 28 | 14 | 2026-03-23 | 2026-03-18 … 2026-03-23 | 2026-04-07 | yes |
| 2026-06-01 | 30 | 0 (→14) | 2026-06-16 | 2026-06-11 … 2026-06-16 | 2026-07-01 | yes |
| 2026-01-01 | 21 | 14 | 2026-01-07 | 2026-01-02 … 2026-01-07 | 2026-01-22 | yes |
| 2026-02-01 | 15 | 14 (→10) | 2026-02-05 | 2026-02-01 … 2026-02-05 | 2026-02-16 | no (luteal clamped, window clamped to period start) |
| 2026-02-20 | 25 | 11 (personalised) | 2026-03-05 | 2026-02-28 … 2026-03-05 | 2026-03-17 | yes |
| 2026-07-15 | 32 | 16 (personalised) | 2026-07-30 | 2026-07-25 … 2026-07-30 | 2026-08-16 | yes |
| any | 14 | any | — | — | — | no prediction (cycle too short) |

## How cycle length and luteal phase are chosen

- **Cycle length** is the median of the owner's recent observed cycles (a cycle
  being the gap between two detected period starts). The median is used rather
  than the mean, so a single missed-log gap that merges two cycles cannot skew
  the estimate. When there is not enough history, the owner's configured value
  is used — for the next-period estimate only; see "Early cycles" below.
- **Luteal phase** defaults to the fixed 14-day model value, but is refined for
  the owner when their logs carry enough signal: when basal body temperature or
  cervical-mucus entries place the ovulation inside past cycles, each of those
  observations becomes a luteal length by Step 2a and the average of them
  replaces the default. A cycle whose inferred luteal length falls outside a
  10–20 day window is **discarded** from that average rather than pulled to the
  nearest edge of it, and the refinement needs at least two surviving cycles, so
  a single odd reading cannot move the estimate on its own. That window is an
  engineering outlier filter over *inferred* lengths, not a clinical boundary:
  luteal phases at or below its floor occur and are ordinary — a TTC cohort
  anchored on ovulation tests put 18 % of cycles at 11 days or fewer counting
  the ovulation day itself, which is 10 or fewer on the count this document
  uses, which excludes it — so a discarded sample is one this inference declines
  to average, never a measurement shown to be wrong and never a statement about
  the owner's body. The cervical-mucus signal estimates ovulation as the day
  after the last peak-type mucus day of the cycle. Mucus is recorded as two
  observations, the sensation (nothing felt, dry, moist, wet / slippery) and
  the appearance (nothing seen, thick / creamy / sticky, clear / stretchy), and
  a day is peak-type when the more fertile of the two is: a wet or slippery
  sensation, or clear, stretchy mucus. Days recorded before the split
  (`eggwhite`) read as clear / stretchy, so their estimate is unchanged
  (regression: `TestMucusOvulationEstimateReadsAWetSensationAsThePeak`,
  `TestLegacyCervicalMucusRoundTripsThroughThePair`). Self-observed
  peak days can differ from reference ovulation by a day or more, which is
  another reason the inferred luteal length stays an estimate. A completed cycle
  whose temperatures were recorded densely enough to answer — at least 9
  readings the shift check uses, on at least two thirds of the cycle's days —
  and in which the check finds **no** shift contributes no sample at all: the
  mucus fallback is not consulted for it, since it would name an ovulation the
  cycle's own temperature record does not show. The stats page's cycle stack
  labels such a cycle "no shift" and draws only its recorded days, and the
  calendar shades no estimated window or ovulation for it. The stats page's
  cycle history table states the same verdict per completed cycle (shift
  confirmed and by which rule, no shift, or not assessable), with the luteal
  length of a confirmed cycle counted from that cycle's estimated ovulation,
  marked as an estimate and withheld while predictions are suppressed. It
  describes past cycles only: no window, no projection, no cross-cycle
  summary. Both
  thresholds are an engineering heuristic, not a clinical criterion, and the
  label describes the readings, never the owner's body. With little or no
  such data, or with fewer than two surviving samples, the fixed 14-day default
  stands — it is the model's constant, not a value observed from this owner, and
  no surface may present it as evidence of a personalised luteal phase.
  Individual luteal phases vary (commonly 11–17 days), which is one reason
  predictions remain estimates.
- **The ovulation drawn on a completed cycle** ("Show fertile windows on past
  cycles") has one rule for the calendar and the cycle stack
  (`locatePastCycleOvulation`): the day before the first elevated temperature
  where the cycle's own readings confirm a shift, as the history table counts it;
  nothing where they answer "no shift"; otherwise the estimate of Step 2 with the
  luteal phase above, and nothing where that luteal phase does not fit the cycle.
  While temperatures are not tracked only the estimate applies. Mood and symptoms
  by phase sort their days around the same ovulation, and leave out a cycle that
  locates none (regression: `TestPhaseInsightsSortDaysByTheSameOvulation`,
  `TestPastOvulationIsTheDayTheTemperaturesNamedOnEverySurface`,
  `TestPastOvulationThatDoesNotFitTheCycleIsNotDrawn`).
- For irregular cycles the app widens the prediction into a range rather than a
  single date. The range and variability statistics (shortest/longest cycle and
  the sample standard deviation) are computed over the same recent-cycle window
  as the median, so an old outlier cycle stops affecting them once it ages out
  of the window. The ovulation range runs from the ovulation date the model
  places in the shortest of those cycles to the one it places in the longest —
  the same arithmetic as a single projected date, applied once per end — so it
  agrees with the calendar, the feed and the reminders for the same cycle
  length. When the shortest observed cycle is under 15 days — too short for the
  model to place an ovulation — the range starts at the earliest ovulation the
  model ever names (cycle day 5). Earlier versions derived the range by shifting
  the next-period range back by the luteal phase, which put that start before
  cycle day 1 for such a history.

### How a BBT temperature shift is detected (the "3-over-6" coverline rule)

Basal body temperature rises ~0.2–0.5 °C after ovulation (progesterone from the
corpus luteum is thermogenic), so a sustained rise *confirms ovulation
retrospectively*. One shared detector drives every surface that names an
ovulation day: the luteal-phase inference, the calendar's ovulation markers
(a dashed circle around the day's number; while BBT tracking is on and no shift is
confirmed, the current cycle's projected day has a dashed grey cell and a dash mark
instead. The circle is also drawn for projected future cycles, for phases derived
from logged period starts, and for the current cycle when temperature tracking is
off, so the circle alone is not a confirmation),
the dashboard's
ovulation line, the JSON overview's `ovulation_date` / `ovulation_confirmed`,
and the coverline + probable-ovulation marker on the stats BBT chart. For the
current cycle the calendar, the dashboard and the JSON overview read one
resolver and the chart shares its detection window, so a shift names one day
wherever it is shown; the chart withholds its marker in the modes that withhold
every projected date (unpredictable mode, a pregnancy pause, the first cycle), and
like the other surfaces it keeps a temperature-confirmed day through an overdue
cycle (see the overdue gate below). That window runs through the owner's today
rather than to the projected next-period start — a shift that arrives after the
projected date has passed is still this cycle's. The rule applied is the
classical symptothermal ("3-over-6") one:

- **Coverline** — the maximum of the **6 immediately preceding** recorded,
  undisturbed temperatures. The maximum (not the mean) is used so ordinary
  follicular-phase noise cannot slip past the threshold.
- **Shift** — **3 calendar-consecutive** recorded days all strictly above the
  coverline, with the **third day at least 0.2 °C above** it (the standard
  rule; 0.2 °C is 0.36 °F, so an owner who learned the 0.4 °F figure reads the
  same chart slightly more strictly). Two published symptothermal exceptions also confirm a shift; each
  needs a **fourth** calendar-consecutive recorded day, and they never combine:
  - **Fourth reading** — days 1–3 above the coverline but the third short of
    the 0.2 °C margin: a fourth day strictly above the coverline confirms.
  - **One dip** — day 1 above; exactly one of days 2–3 at or below the coverline
    (not counted), the other above; the fourth day at least 0.2 °C above.

  Candidates are tried in cycle-day order and the standard rule first, so a
  shift the standard rule confirmed keeps its day; an exception can only find a
  shift where none was confirmed, or an earlier one. The stats chart names the
  rule that confirmed the drawn shift.
- **Dashboard banner** — where the dashboard names a confirmed ovulation day,
  a line describes the shift after the fact: the date of the first elevated
  day and how many readings since then are strictly above the coverline (a
  dip is a reading, not counted). It is worded as an estimate from recorded
  temperatures, sits above the page's disclaimer, and states no fertility
  status. It has no gate of its own (`ConfirmedCurrentCycleShift`).
- **Ovulation estimate** — the calendar day **before** the first elevated day
  (the rise follows ovulation by about a day).
- **Disturbance exclusion** — readings on days tagged with the `illness`,
  `sleep_disruption` or `alcohol` cycle factors are excluded from the detection
  series entirely: a fever, short-sleep or after-drinking reading must neither inflate the coverline
  (masking a real shift) nor count as an elevated day (faking one). This is the
  single sanctioned case where daily cycle factors influence a computation —
  they still never alter the calendar prediction formulas above.
- **Owner exclusion** — the day editor has a "leave this reading out" toggle
  beside the temperature (`bbt_excluded`). A reading the owner excludes leaves
  the detection series the same way a tagged one does; the stats chart keeps
  the point, in brackets, with the reason "excluded by you". The reading stays
  stored and exported. Range comes first (an out-of-range reading is named out
  of range), then the owner's exclusion, then a factor tag. A day without a
  reading stores the toggle off. The toggle only changes which readings the
  detector evaluates: no fertile or not-fertile status is derived from it.
- **Detection range** — a reading below **35.0 °C** or above **37.8 °C** is
  also left out of the detection series. The input accepts 34.0–43.0 °C so a
  typo is caught without refusing a real thermometer value; inside that, a
  value below 35.0 °C points to a measurement problem rather than a basal
  temperature, and one above 37.8 °C is fever-range and would lift the
  coverline or count as an elevated day. The bound is compared in stored
  units, so a reading entered in °F (95.00–100.04 °F) lands on the same side
  as its Celsius value.
- **Excluded readings stay visible.** Every reading the detector skips — out
  of range or on a tagged day — stays on the stats chart, in its table and in
  the export, drawn in square brackets with the reason, and a note under the
  chart names the range. Nothing is deleted or rewritten.
- **Measurement details (opt-in).** With the "BBT measurement details"
  tracking setting on (off by default), the day editor records beside the
  temperature the local time it was taken (`bbt_time`), the site — oral,
  vaginal, rectal or axillary; methods treat axillary as the least reliable
  site — and a "new thermometer" marker for the first reading on a new
  device. A day without a reading stores none of them. In the stats table a
  reading taken far from the owner's usual time carries a note "measured at
  HH:MM, usual HH:MM": the usual time is the median of the times of the same
  cycle's **other** timed readings, at least 3 of them are needed, and "far"
  is a difference of 60 minutes or more, read around the clock (23:30 and
  00:15 are 45 minutes apart). A new-thermometer reading carries a marker.
  Both are display only: they never change the detection and never exclude a
  reading (only the owner's exclusion above does), and no fertility claim is
  derived from any detail.
- With fewer than 6 undisturbed in-range readings before a candidate day, or without a
  qualifying 3-day run, no shift is reported: the chart draws no coverline and
  no marker, and the luteal inference falls back to the cervical-mucus signal
  or the 14-day default.

**What this detector is not.** The rule above is the *temperature* half of a
symptothermal method, applied to recorded, undisturbed readings. It is not the
full fertility-awareness protocol those methods define, and the differences are
deliberate rather than gaps:

- **No double-check against a second indicator.** Symptothermal protocols
  confirm a thermal shift against cervical mucus or the cervix before treating
  it as a change of phase. Here the temperature rule stands alone; the
  cervical-mucus signal is a separate fallback estimate used when no shift is
  found, never a cross-check on one that was.
- **Only the two exceptions rescue a near miss.** A rise the standard rule does not confirm is
  confirmed only by the fourth-reading exception (a third day short of the 0.2 °C margin, then a fourth
  day above the coverline) or the one-dip exception, both above. What decides a standard-rule candidate is how far its third day stands above
  the coverline, not how large a single step was: three days climbing 0.1 °C each do confirm over a
  flat window, because the third of them is 0.3 °C above it. A rise that falls short and then keeps
  climbing past what the exceptions allow is never rescued: the coverline is recomputed for each
  candidate from the six recordings before it, so those first elevated readings join the window the
  later days are measured against and lift the bar to their own level.
- **A disturbed day is dropped whole.** An `illness`, `sleep_disruption` or `alcohol` tag
  removes the reading from the detection series without asking whether its value
  actually stands out from its neighbours — broader than the reference method's
  bracketing of a single outlying value, and the reason a tagged day does not
  occupy a slot in the six either.
- **The six are recordings, not calendar days.** A morning left unrecorded
  lengthens the window backwards instead of shrinking it, and any number of gaps
  is tolerated; a published implementation that scores the window over calendar
  days (Zhu et al., 2021) allows one missing day of six and no more.

The reference method in the first three points is Sensiplan (Arbeitsgruppe
NFP), and its rules are taken from secondary accounts: the handbook *Natürlich
und sicher* was not consulted, so those differences are stated against the
accounts, not quoted from the method's text. The method's effectiveness study is
Frank-Herrmann et al., *Hum Reprod* 2007;22(5):1310–1319,
doi:10.1093/humrep/dem003. The last point compares against Zhu et al. (2021)
directly.

The date it produces is an inference from a signal, not an observation of
ovulation: the day before the first elevated reading. Prospective work comparing
home temperature records against an LH-anchored reference finds that first
elevated reading follows the anchor by days on average (Zhu et al., *JMIR
mHealth and uHealth*, 2021: 2.7 ± 1.9 days after LH+1 in that cohort). A
confirmed shift therefore says an ovulation has already happened — it is not a
forecast, and not a method of contraception.

The stats chart draws the coverline only once a shift is confirmed — until then
there is nothing physiologically meaningful to draw. Even a confirmed shift
remains an estimate, never a fact, and no individual accuracy interval is
promised: the day is inferred from the signal, and, as above, the first elevated
reading lags the LH-anchored day by days on average. Treat the marker as
indicative, not diagnostic.

Once drawn, the coverline runs across the whole charted cycle, from day 1 to
the last day with a reading. An optional overlay lays the previous completed
cycle's readings over the chart by cycle day. It is cut off at the last day
this cycle has charted, so it never extends past today, and it carries no
coverline, marker or shift verdict of its own: a past cycle is a comparison,
never a forecast for this one. A previous cycle with fewer than five readings
is not overlaid. A reading of the previous cycle that its shift check left out is
drawn in brackets, off the dotted line, and does not stretch the axis. In °F every
reading and the coverline print to the hundredth.

The cycle-length chart draws up to twelve completed cycles. The average line, its
legend, the range, the median and the summary sentence cover the last six, the
window the prediction uses, and the card names them where that leaves a drawn cycle
out.

## Early cycles — what is computed but not shown

The math above runs from the first day logged, but a projection whose only source
is the onboarding cycle-length slider is a configuration default wearing the
clothes of a measurement, and one built from one or two observed lengths is a
single data point or the midpoint of two. Until the account completes **three**
cycles (`CompletedCycleCount >= 3` — the same count the stats page reports as
"based on N completed cycles"; regular and irregular mode share the number), the
whole fertility half of the projection is withheld. With no completed cycle the
wire reason is `awaiting_first_cycle`; with one or two in regular mode it is
`awaiting_more_cycles` (irregular mode keeps `irregular_needs_more_cycles`, which
also withholds the next period). What is withheld:

- the ovulation date, the fertile window and the peak-fertility band on the
  calendar grid;
- the ovulation events in the `.ics` feed;
- the ovulation reminder in the webhook pass;
- the ovulation banner on the dashboard.

The ribbon's phase labels after menstruation withhold the same way. The floor
withholds projections only: past completed cycles keep their inferred shading under
the "Show fertile windows on past cycles" setting.
The next-period estimate survives this floor, with its own estimate qualifier —
its anchor is a date the owner actually recorded.

The same fertility half is withheld, on the same surfaces, once the running cycle
has passed its reference length (the average-first length the out-of-date-data
notice measures, with no grace): from cycle day L+1 the ovulation the model would
name belongs to a next cycle anchored on a start nobody logged. The wire reason is
`cycle_data_stale`, beside the `cycle_data_stale` flag of the same name, and the
phase and fertility status read "unknown". The next-period estimate stays until the
overdue gate below withholds it, and the plain-words late-cycle notice stands from
the same day on the dashboard, the calendar and the statistics page. Neither applies
in unpredictable-cycle mode or a pregnancy pause, which already withhold everything.

Dates are projected from the median-first length, so on a right-skewed history the
next period is due before the average-first reference length is reached (cycles of
27, 28, 28 and 36 days: due on cycle day 29, out of date from day 31). On those days
the ovulation would again sit in a cycle anchored on a start nobody logged, so the
fertility half is withheld there too, with the wire reason
`cycle_past_projection_length`. The `cycle_data_stale` flag, the out-of-date banner
and the phase keep measuring the reference length; the late-cycle notice stands
from the first withheld day. Irregular range mode is not affected: its ovulation
range is placed from the recorded start across the shortest and longest observed
cycles. Calendar and feed stop chaining further periods from the same day.

A period day recorded today or yesterday outside the episode that opened the
running cycle — bleeding the boundary rule did not take as a new start, such as a
start marked as uncertain, a spotting day or a lone day — contradicts the running
projection: the log calls the day a period while the projection may call it
fertile. On those two days the fertility half is withheld on every surface, with
the wire reason `bleeding_outside_cycle_start`; the phase stays "menstrual" on the
recorded day and the next-period estimate stays. From the day after, the bleed is
history and the projection stands again.

Three further signals withhold **every** projected date, the next period included,
on every one of those surfaces: unpredictable-cycle mode (the settings toggle
"My cycle is unpredictable"), a pregnancy pause, and a cycle overdue past its own
cycle length — more than a week past it, a margin that is an explicitly named
engineering safety rule rather than a clinical cutoff: no guideline says a
prediction becomes invalid on a particular cycle day, and past that point the
projected period is more than a week behind today and the model has nothing
later to offer but a whole-cycle roll, so what it would yield is manufactured
rather than estimated.

That comparison uses the **shorter** of the two cycle lengths: the median-first
projection length every published date is projected from, and the
average-first reference length. The average alone cannot carry the decision. A
period that was never logged merges two cycles into one 300-day gap, which leaves
the median at 28 and pulls the average of three ordinary cycles to 96, and a rule
measured against 96 withheld nothing on cycle day 61 while every date it published
came from the 28. The median alone cannot carry it either: where the median sits
above the average (28/60/60 — median 60, average 49) it would keep dates published
to cycle day 67 while the out-of-date-data notice, which reads the average with no
week of grace, has stood since day 50. Taking the shorter length withholds no later
than either statistic would, keeps the days on which that notice stands beside a
published date to seven at most, and settles the merged span without ruling on
which spans still count as a cycle. The late-cycle notice stands from the first
out-of-date day (see the early-cycles section above) and, where the gate's shorter
length answers first, from the gate;
the dashboard's cycle ribbon is not drawn at all past the gate, because its axis
length, its start window and its "today" marker are all projection output. The
out-of-date-data notice keeps the displayed reference length. Nothing recorded is
discarded: the merged span stays in the history, and logging the missing period
corrects it.

The same gate covers the two places a projected window is read outside those
surfaces: the day-save message no longer calls a day fertile from a withheld window,
and logging a new cycle start no longer offers the implantation-bleeding hint counted
from a withheld ovulation. Both read the fertility gate, so unpredictable-cycle mode,
a pregnancy pause and the three-cycle floor withhold them too — the hint states a
number of days since ovulation, and below three completed cycles that ovulation is
the configured cycle length, or one or two observed lengths, rolled forward, which
is an inference no reader could tell from a measurement. One value outlives
it: an ovulation day the owner's own temperatures confirmed. It was never rolled
forward from the length that ran out,
so the dashboard line, the calendar's solid marker and the JSON overview keep
naming it — still worded as an estimate, beside the disclaimer — while the fertile
window and fertility status derived from it stay withheld. Unpredictable-cycle mode,
a pregnancy pause and the zero-completed-cycle floor still withhold that day too;
the one-or-two-cycle tier of a regular account does not, as the thin-history tier
of irregular mode does not — it exists because a projection has too few observed
lengths, and a day read off the owner's own temperatures is not a projection.

The day-save message adds one more condition of its own: the fertile line is spoken only
when the saved day is today (in the owner's timezone). A day the owner records after the
fact, or a day still ahead, answers the plain "Saved." message even when it sits inside
the window the current cycle projects.

The floor is one of several signals that withhold fertility only. Predicates:
`FertilityProjectionSuppressed` over `PredictionsSuppressed`
(`internal/services/dashboard_cycle.go`) — one predicate rather than a copy per
surface, precisely because the floor had once been missed at one of four sites.
All five surfaces — the calendar grid, the `.ics` feed, the webhook reminder, the
dashboard reminder banner and the implantation hint — are pinned by
`TestFirstCycleFloorSuppressesFertilityOnEverySurface`.

Everything below and above describes the numbers themselves — the floor decides
whether they reach a surface, never what they are.

## Assumptions and limitations

- Luteal phase defaults to a constant 14 days and is only refined when enough
  logged BBT / cervical-mucus signal exists; in reality it varies between people
  and cycles.
- Forward-looking predictions are **calendar-based** and cannot observe the
  body: the dates projected into the future do not use temperature, LH tests,
  or symptoms. Logged BBT / cervical-mucus signals only refine the luteal
  phase and confirm past ovulation retrospectively (see the "3-over-6" rule
  above), never predict a future one.
- Accuracy degrades sharply for irregular or very short/long cycles.
- The model is **not** a fertility-awareness contraceptive method (which require
  trained tracking of multiple biomarkers).
- **A newly logged period can move the predicted next-period date slightly
  earlier.** The projection is `last period start + predicted cycle length`, and
  logging a new start advances *both* terms: the anchor moves forward, and the new
  observed cycle re-estimates the length. When the fresh cycle is much shorter
  than the running estimate, the shrinking estimate outweighs the advancing
  anchor. Two starts on 1990-01-01 and 1990-02-17 give a single observed cycle of
  47 days, so the prediction is 1990-04-05. Logging a third start on 1990-03-04
  adds a 15-day cycle; the median of `[15, 47]` is 31, so the prediction becomes
  1990-03-04 + 31 = 1990-04-04 — one day earlier than before. This is the
  intended behaviour of an estimator revising on new evidence, not a regression:
  the model deliberately re-estimates cycle length instead of holding it fixed.

- **Which thresholds are clinical and which are engineering heuristics.** Only
  one threshold is taken from a clinical classification: the 24-day boundary
  behind the short-cycle note on the stats page (FIGO AUB System 1: a cycle
  shorter than 24 days is *frequent*, one longer than 38 days *infrequent*; see
  below). The onboarding hint's "about 24-38 days" quotes the same range. The
  following are engineering heuristics, chosen for display safety and not
  clinical boundaries: the 10–20 day window the luteal inference filters its
  samples through, the seven days past the shorter of the projection and reference
  lengths after which a cycle counts as overdue and projections pause, the seven-day spread between
  cycle lengths past which predictions are treated as irregular (it equals the
  FIGO 2018 regularity limit for ages 26–41; FIGO allows nine days at ages 18–25
  and 42–45, so an owner in those bands is told "irregular" sooner than FIGO would,
  which errs toward showing the wider range), and the
  minimum of three cycles before a pattern note (short, long or irregular)
  appears, and the 45-day threshold behind the stats page's long-cycle note: it
  sits well above the FIGO 38-day boundary on purpose, so that a single missed
  log merging two cycles does not surface medical wording.

## Physiological basis

The ~14-day luteal phase and the "6-day fertile window ending at ovulation" are
standard reproductive-physiology concepts (e.g. the fertile-window work of
Wilcox et al., *NEJM* 1995). ovumcy applies them as a transparent calendar
estimate, nothing more. An estimated window often misses the real fertile
days, regular cycles included: in a prospective study only about 30% of women
had their fertile window entirely within the days clinical guidelines name
(Wilcox AJ, Dunson D, Baird DD, *BMJ* 2000, PMID 11082086). That is why a day
outside the window is reported as `outside_estimated_window`, never as a day on
which conception is not possible, and why the irregular range mode widens the
current cycle's window rather than narrowing the doubt to one median estimate.

The 24-day short-cycle boundary follows the FIGO AUB System 1 normal range for
cycle frequency, 24–38 days (Munro MG et al., *Int J Gynecol Obstet*
2018;143:393–408).

## Verifying this document

The constants, the window math and the worked examples are enforced by
`TestCyclePrediction_GoldenVectors` and related tests in
`internal/services/cycles_reference_test.go`; the detection, gate and notice
thresholds are pinned by their own tests in `internal/services`. Property-based
tests (`cycles_property_test.go`) additionally assert the invariants for
thousands of generated inputs.

### Golden-vector fixture (shared with ovumcy-app, this copy authoritative)

The worked examples above are pinned to the code by a **golden-vector
fixture**, [`internal/services/testdata/cycle-prediction-golden-vectors.json`](../internal/services/testdata/cycle-prediction-golden-vectors.json),
consumed by `TestCyclePrediction_GoldenVectors`. ovumcy-app vendors it
byte-identical as `src/services/__fixtures__/cycle-prediction-golden-vectors.json`,
consumed by its reference tests; the app's cross-repo contract check fails on
any byte difference, and this copy is the authoritative one.

The BBT observed-ovulation vectors, [`internal/services/testdata/bbt-observed-ovulation-vectors.json`](../internal/services/testdata/bbt-observed-ovulation-vectors.json) (`TestBBTObservedOvulation_GoldenVectors`), are held the same way: byte-identical with ovumcy-app's `src/services/__fixtures__/bbt-observed-ovulation-vectors.json`, checked by its `scripts/check-cross-repo-contracts.mjs`.

The Go source of truth here (`internal/services/cycles.go`) and ovumcy-app's
TypeScript port (`src/services/cycle-prediction-policy.ts`) are hand-parallel
implementations. If you change the prediction math, update the fixture here
first, both docs (this file and ovumcy-app's `docs/cycle-prediction.md`), and
both reference tests, then re-vendor the fixture into the app.

#### Cycle-boundary section

The `cycleBoundaries` key pins `CycleBoundaries` and its two readers that must
agree on the same history: the running-cycle anchor
(`LatestCycleStartAnchorBeforeOrOn`) and the pregnancy pause
(`ResolvePregnancyPause`), consumed by `TestCycleBoundaries_GoldenVectors`. Each
case lists logged days, today and an optional row-less stored start, and expects
the boundaries, the anchor and the pause date. The cases straddle a positive
test with a spotting, lone, uncertain or marked-spotting first day (V1–V6) and
cover the running-period today rule, unqualified clusters, the same-day tie and
the stored start (S1–S7). Every case also asserts that a lifted pause leaves the
anchor strictly after the positive test: a pause lifted on a boundary the anchor
does not read would resume predictions anchored before the pregnancy.

#### Projection / anchor section

The `vectors` section above pins the pure window math (`PredictCycleWindow`:
period start + cycle length + luteal phase → ovulation and fertile window). It
does **not** cover the layer production wraps around that math to project a live
prediction for a given day: choosing the cycle length from history, anchoring the
current cycle, and rolling ovulation forward. That layer is pinned by a second,
**additive** top-level key in the same fixture file, `projection`, consumed by
`TestCycleProjection_GoldenVectors`. Each projection vector takes a cycle-length
history plus `lastPeriodStart`, `today`, and an IANA `timezone`, and locks four
stages:

1. **Prediction length** — median-first (`predictedCycleLength`): the median of
   the recent-cycle window, falling back to the rounded mean only when no median
   exists. The `[28, 28, 28, 28, 60]` vector nails this down: it must select the
   median (28), never the mean (~34) that a single merged-log outlier inflates.
2. **Projected cycle start + cycle day** — `ProjectCycleStart` advances the last
   period start by whole cycles up to `today` and reports the 1-based day within
   the current cycle.
3. **Displayed next-period date** — the last recorded period start plus the
   selected length, re-anchored in the request timezone: the period that closes
   the running cycle. It is never rolled a cycle forward with the stage-2 start —
   from cycle day m+1 that period is late and due now, not a cycle away, and the
   overdue gate withholds it once it is more than a week behind.
4. **Ovulation date** — the window for the projected cycle, rolled forward once
   by `ShiftCycleStartToFutureOvulation` when its ovulation already fell before
   `today`, so a displayed ovulation is never in the past.

All of this is calendar-day arithmetic and therefore **DST-immune**: the
`Europe/Berlin` 2026-03-29 spring-forward vector must project identically to a
UTC run — a truncating hour-based day count would mis-roll the cycle across the
23-hour transition day. The key is additive so an older twin that reads only
`vectors` keeps passing against a byte-identical file until it grows a
`projection` consumer of its own. The `irregularRange` key pins the irregular-mode
window (`TestIrregularRangeWindow_GoldenVectors`).
