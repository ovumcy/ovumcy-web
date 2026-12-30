# Mutation baseline — `internal/services`

Authoritative gremlins run for the core domain package. Reproduce with
`scripts/mutation.sh baseline` (per-package JSON lands in `.tmp/mutation/`); this
file is the reviewed summary committed alongside the code.

## Current score (run 52344598956, 2026-12-28)

[Run 52344598956](https://github.com/ovumcy/ovumcy-web/actions/runs/52344598956) on
`651306882`: 3836 mutants, 3112 killed, 439 lived, 14 timed out, 271 not covered →
**test efficacy 87.6%** (3112/3551), mutator coverage 92.9%.

All 439 survivors are triaged, in the round 4 section below. The mutants no test executes
are not. The score above was measured before the round 4 tests and changes only with the
next full run. Everything after the round 4 section describes earlier runs.
The July figures are not directly comparable: the package was 1753 mutants then, and since
then each mutant runs only the tests that execute it, without the tests against Postgres.

## Round 4 triage (2026-12-30): the whole package

Every survivor of run 52344598956. Line numbers are those of `651306882`.

| Files | Survivors | Now have a test | Equivalent | Decoration, no test |
|-------|-----------|-----------------|------------|---------------------|
| Erasure and taking back (3) | 19 | 13 | 6 | 0 |
| Days (10) | 44 | 29 | 15 | 0 |
| Prediction calculation (9) | 53 | 15 | 38 | 0 |
| Predictions shown and sent (11) | 146 | 84 | 42 | 20 |
| Statistics (12) | 65 | 10 | 55 | 0 |
| Sign-in and secrets (9) | 38 | 24 | 14 | 0 |
| Export, import, settings, symptoms, outgoing messages (21) | 74 | 44 | 30 | 0 |
| **Total** | **439** | **219** | **200** | **20** |

None was put down to the Postgres tests the run leaves out.

**Decoration.** `dashboard_cycle_hero_ring.go:113` to `:120` draw the scale ticks inside the
ring: their length, angle and ends. They carry no day, phase or date, so their 20 survivors
get no test. The existing tests require only that the ticks are drawn.

**Tests.** They are in the `*_mutation_round4_test.go` files, each named after the source
file it covers, plus one case each in `cycle_signals_no_shift_test.go`,
`cycle_day_reminder_service_test.go` and `calendar_view_service_mutation_test.go`, and two
in `cycles_long_period_test.go`. Survivors covered, by line:

- `day_service_take_back.go` 47 (negation), 48 (four), 50 (two); `settings_service.go` 199,
  349 (two), 461, 501; `period_off_effect.go` 56.
- `day_save_order.go` 104 (two), 118 (two), 126, 247, 289 (negation, and column 44), 329,
  334; `day_service.go` 877 (two), 898 (two), 964 (two); `day_service_period_topup.go` 141;
  `day_dropped.go` 160, 165, 166; `day_shown.go` 65, 73, 74; `day_symptom_shown.go` 34
  (two); `settings_start_days.go` 35, 42; `day_feedback_policy.go` 119; `day_parts.go` 42.
- `cycles.go` 357 (column 27), 508; `cycle_signals.go` 322; `cycle_start_policy.go` 170
  (two), 172 (two), 196, 250; `calendar_days.go` 400, 495; `prediction_explanation.go` 54
  (two); `settings_cycle_policy.go` 105, 246.
- `dashboard_cycle_hero_ring.go` 71, 90 (two), 96, 97 (two), 100 (four), 102 (two), 127
  (eight), 129 (two), 130 (two), 139 (two), 148 (two negations), 150 (four), 151 (two), 155
  (two). The tests compute each angle from the day number and compare with a tolerance.
- `dashboard_cycle_hero.go` 96, 148, 153, 192, 193, 194 (four), 207 (two), 211 (three), 270
  (two), 419, 473, 495, 499, 581, 662 (four).
- `calendar_feed_ics.go` 338, 342, 374 (two), 389, 455; `dashboard_cycle.go` 234 (column 16),
  625 (column 40); `dashboard_view_service.go` 409, 412, 415, 418, 421, 424 (two), 427;
  `calendar_view_policy.go` 98, 120, 219; `webhook_reminder.go` 280, 417 (column 94);
  `calendar_view_service.go` 102; `cycle_day_reminder_service.go` 158.
- `stats_bbt_previous_cycle.go` 26; `stats_cycle_history.go` 62, 86 (two);
  `stats_cycle_insights.go` 339 (column 35); `stats_page_view_service.go` 225;
  `stats_sex_activity_insights.go` 94, 107, 120 (two).
- `attempt_limiter.go` 88, 270, 447 (two); `auth_attempt_policy.go` 126; `auth_service.go`
  928; `auth_session_registry.go` 40, 94, 97, 122 (two), 125 (two), 167;
  `field_ciphertext_rebinder.go` 229, 362; `oidc_login_service.go` 629; `password_hash.go`
  51, 74; `password_policy.go` 183 (three), 190; `totp_disable.go` 43.
- `calendar_feed_settings_service.go` 317; `egress_ledger.go` 619 (three);
  `export_cycles.go` 85 (two), 86, 196, 207; `import_decode.go` 232 (three), 237, 241;
  `import_service.go` 178, 685 (two); `onboarding_service.go` 101; `readiness_service.go`
  38; `settings_shown_base.go` 33 (two); `symptom_name_policy.go` 52, 53;
  `symptom_service.go` 275, 310; `webhook_delivery.go` 324 (two), 363;
  `webhook_destination_display.go` 103 (three), 104 (four); `webhook_notify_service.go` 421,
  467, 602, 636, 652, 732; `webhook_settings_cli.go` 163; `webhook_settings_service.go` 413,
  417.

`calendar_view_service.go:102` had a test written for it, but its history held no completed
cycle, so the explanation it asks about was never built. The history now holds three.

`cycles.go:357` shows a difference only for a period longer than `buildCycles` counts. That
limit was 11 days and is now the 14 of the settings; the test logs 15 days and marks only
the last one by hand.

**Equivalent.**

- *The location cancels.* `day_service_take_back.go:152`, `day_service.go:1249`,
  `day_feedback_policy.go:140`, `cycle_signals.go:93`: the day is a UTC midnight and only its
  calendar date is read afterwards.
- *Capacity of a `make`.* `period_off_effect.go:103`, `:104`; `cycle_signals.go:105` (two);
  `cycles.go:675` (two); `calendar_feed_ics.go:256` (two), `:257` (two);
  `dashboard_cycle.go:1195` (two).
- *Minimum, maximum and "last n".* `cycles.go:683`, `:690`, `:715`, `:718`, `:726` (two);
  `cycle_signals.go:471`; `dashboard_cycle_hero.go:348`, `:584`, `:624`, `:632`;
  `dashboard_cycle.go:234` (column 49), `:691`, `:694`, `:747`;
  `dashboard_view_service.go:674`; `dashboard_reminder_banner.go:40`.
- *Sorting distinct keys.* `cycle_signals.go:548`; `calendar_days.go:573`. A day is stored
  once per account (`UNIQUE (user_id, date)`), which also settles `calendar_days.go:147` and
  `cycle_boundaries.go:234`.
- *The boundary value does not occur.* `day_service_take_back.go:47` (offset 0 is not
  passed), `:105` (a tick fills at most 12 days back), `:140` (two roundings to a microsecond
  do not add up to 2 µs); `day_save_order.go:289` (boundary: a zero digest is not an HMAC);
  `day_service.go:722` (no two stored values differ by exactly 0.006), `:1637` (the one
  caller passes 3); `day_service_period_topup.go:133`; `cycle_start_policy.go:157` (the
  anchor is at least one day back); `cycle_signals.go:239` (one day cannot hold a shift);
  `dashboard_cycle_hero_ring.go:148` (both boundaries: only the fertile band has no gap, and
  its length is positive; an arc is never exactly as long as the gap);
  `dashboard_cycle_hero.go:492` (an undetermined window ends after the ovulation day or is
  0); `calendar_feed_ics.go:323` (a length read off logs is never 0), `:434` (a fertile
  window is at least five days long), `:529`, `:532` (no rune is 0 or over 75 octets).
- *Both branches give the same result.* `day_save_order.go:124` (only undercounts when the
  key is already there, and then no limit can be passed); `day_service.go:1564`, `:1572`,
  `:1575`; `day_service_period_topup.go:36`, `:56`, `:60` (two); `day_bbt_details.go:52`;
  `cycles.go:258`, `:320`, `:336`; `cycle_signals.go:460` (two), `:462`;
  `calendar_days.go:325`, `:329`, `:379`, `:523`; `cycle_boundaries.go:187` (both callers
  pass no later day); `late_cycle_policy.go:97`, `:101`; `cycle_baseline.go:80`;
  `dashboard_cycle_hero_ring.go:87` (two: the end is read only once a fertile day has set
  it); `dashboard_cycle_hero.go:295` (two: day 1 and the last day are at least three cells
  apart), `:418` (a cycle day above 0 does not fit in 0 days); `calendar_feed_ics.go:352`
  (past one whole cycle the chain is cut to a single cycle anyway), `:522`;
  `dashboard_cycle.go:604`, `:611`, `:625` (column 16), `:786`, `:810` and
  `webhook_reminder.go:428`, `:444` (the function called next returns the same for that
  value); `webhook_reminder.go:417` (column 48: the first day is matched just before);
  `calendar_view_policy.go:194`, `:217` (the years are known to differ).
- *Guards no caller reaches.* `cycles.go:378` (two, entries 1–2 below);
  `cycle_signals.go:383`; `cycle_start_policy.go:214`, `:217`; `calendar_days.go:529`;
  `dashboard_cycle.go:1132`; `webhook_cycle_day_reminder.go:87`.

*Equivalent in statistics.*

- *Capacity of a `make`.* `stats_cycle_insights.go:182` (two); `stats_phase_insights.go:75`
  (two); `stats_sex_activity_insights.go:106` (two).
- *Minimum, maximum, "first n" and "last n".* `stats_cycle_factor_context.go:179`, `:208`,
  `:227`, `:245`; `stats_cycle_insights.go:249`, `:285`, `:288`, `:312`;
  `stats_cycle_ribbon.go:102`, `:153`, `:157`; `stats_history_statements.go:121`, `:164`;
  `stats_phase_insights.go:291`; `stats_service.go:158`.
- *Sorting distinct keys, or values just found unequal.* `stats_cycle_factor_context.go:241`,
  `:243`; `stats_cycle_insights.go:245`, `:247`, `:308`, `:310`;
  `stats_history_statements.go:262`, `:265`, `:268`, `:270`; `stats_phase_insights.go:287`,
  `:289`; `stats_bbt_measurement_details.go:139` (every minute of the day has a rank of its
  own).
- *The boundary value does not occur.* The index never equals the length:
  `stats_bbt_measurement_details.go:35`; `stats_bbt_previous_cycle.go:46`;
  `stats_cycle_history.go:115`; `stats_cycle_insights.go:92`, `:183`, `:339` (column 49),
  `:399`, `:574`; `stats_phase_insights.go:76`. A cycle is never 0 days long, and days before
  its start are already left out: `stats_cycle_insights.go:187`, `:455`;
  `stats_phase_insights.go:80`. A shift needs six earlier readings, so its first high day is
  never day 2: `stats_cycle_insights.go:570`.
- *Both branches give the same result.* `stats_bbt_measurement_details.go:147` (two), `:153`,
  `:156` (the walk to the median stops, or sets the value again, at the same reading), `:174`
  (minus zero), `:177` (half a day either way round); `stats_sex_activity_insights.go:117`
  (day 29 falls into the last bucket by both formulas); `stats_view_policy.go:6`.

*Equivalent in sign-in and secrets.*

- *Capacity of a `make`.* `attempt_limiter.go:263` (the one caller passes at least as many
  gates as counted keys, so the changed capacity is not negative), `:315` (two);
  `auth_service.go:927` (two), `:960` (two).
- `attempt_limiter.go:101`: a budget whose `PinFrom` equals its limit pins an entry that is
  already blocked. `:398`: the generation counts down instead of up and stays unique. `:445`:
  at exactly the trim size the longer way evicts nothing either. It counts the fullest scope
  instead of the whole map, as it does for one entry more, so only the next sweep may come
  later. `:465`: an excess of 0 deletes nothing.
- `auth_service.go:953`: the lowest cost is set to itself. `:956`: at the current cost the
  loop below adds nothing.
- `field_ciphertext_rebinder.go:90`: with no previous key configured,
  `OpenLegacyUnboundField` refuses the empty one.

*Equivalent in the rest.*

- *Capacity of a `make`.* `mood.go:16` (three).
- *Minimum and maximum.* `export_cycles.go:240`; `onboarding_service.go:369`, `:379`, `:382`,
  `:393`, `:396`, `:403`, `:406`; `onboarding_view_policy.go:28`, `:31`;
  `webhook_delivery.go:348`; `webhook_settings_service.go:182`, `:185`.
- *Sorting distinct keys, or values just found unequal.* `export_service.go:429`;
  `import_service.go:789`; `symptom_duplicate_repair_service.go:128`;
  `symptom_service.go:382`, `:384`, `:530`, `:658`.
- *The boundary value does not occur.* `number_format.go:72` (a formatted number does not
  begin with a point), `:88` (nor a language tag with a separator).
- *Both branches give the same result.* `import_decode.go:101` (a name of exactly that length
  is past every name rule and dropped later), `:108` (one more name is remembered, and
  readers use a set), `:221` (the longer way copies nothing), `:255` (the text is cut one
  byte later and is still past every rule); `settings_view_service.go:340` (today gives the
  same date).

## v1.8.x exhaustive verification (2026-07-12)

Every survivor in the v1.8.0 baseline (`workflow_dispatch` run
[29168889008](https://github.com/ovumcy/ovumcy-web/actions/runs/29168889008) on
tag `v1.8.0`, `internal_services`: 1753 mutants, 1523 killed, 115 lived, 110 not
covered, 5 timed out) was verified per-mutant on branch `test/mutation-hardening`
— the exact gremlins mutation applied, a **deliberately broad** covering test set
run (not gremlins' coverage-guided subset), then reverted. This closes out the
"newly surfaced survivors — not yet triaged" backlog recorded below. Production
`.go` is unchanged (tests only). The raw survivor list over-reports (Go emits no
coverage counter on `const`/`case` lines; gremlins' coverage-guided selection can
miss the killing test), so the cycle-math and stats-insights survivors triaged as
"equivalent" below were re-confirmed **already-killed or equivalent — zero
genuine gaps** in those clusters. The genuine gaps were concentrated in the new
v1.8.0 subsystems and a few security defaults, now pinned:

- **New v1.8.0 code:** `.ics` line-fold over multibyte runes
  (`calendar_feed_ics.go` L235), the feed history-window lower bound
  (`calendar_feed_service.go` L110), the feed-token length contract
  (`calendar_feed_token.go` L52), and webhook `>= 300` treated-as-failure
  (`webhook_delivery.go` L294).
- **Rate-limit defaults (security):** `DefaultLoginAttemptsWindow`
  (`auth_attempt_policy.go` L14) and the default logout-attempt window
  (`auth_service.go` L71) — a `* → /` mutation collapses each to `0`, silently
  disabling brute-force throttling on the default-configured path; neither
  default was exercised (existing tests override the window).
- **Robustness on untrusted input:** `TrimDayNotes` (`day_input.go` L97) — the
  rune-rewind lower-bound guard, if loosened, **panics** (`value[:-1]`) on an
  over-limit notes value made entirely of UTF-8 continuation bytes (reachable via
  the day-notes field).
- **Import cap:** the JSON-restore entry cap (`import_service.go` L145) rejected
  exactly `MaxImportEntries` under an off-by-one, contradicting the documented
  "more than" contract.

No suspected bugs (every mutated line broke correct behavior).

**Post-hardening re-measure.** A fresh clean-Linux run on the `test/mutation-hardening` branch ([29192052605](https://github.com/ovumcy/ovumcy-web/actions/runs/29192052605)) → `internal_services` **93.3%** (1529 killed / 109 lived, 110 not covered), up from 93.0% at the v1.8.0 baseline; the modest gain reflects that the services survivors were overwhelmingly documented equivalents, not gaps. It was the published figure until run 52344598956 (top of this file); the dated `## Score` sections below are earlier runs, kept as history.

## Score (measured on the `mutation/shard-services-and-kills` branch)

**Update — run [28837779621](https://github.com/ovumcy/ovumcy-web/actions/runs/28837779621)
(first sharded services measurement).** The single-job run below timed out at the
3h cap (run 28827683010, killed at 3h0m17s, no report); `internal/services` was
then split into 5 file-subset shards that finished in 1h9m–2h27m and uploaded
green. Summed across the 5 shard JSONs: **killed 1508, lived 124, timed out 5,
not covered 65 → test efficacy 92.40% (1508/1632), mutator coverage 96.17%
(1632/1697)**. Survivors rose from 62 to 124 as the package grew (webhooks,
`.ics` feed, reminders, expanded stats). This is NOT a 7.6%-untested reading:
`CONDITIONALS_BOUNDARY` dominates and spot-triage shows these are overwhelmingly
equivalent — e.g. **all 13 `cycles.go` survivors are equivalent** (the
`CalcOvulationDay` L97 short-cycle threshold is redundant with the L104
`maxSupportedLutealPhase` guard rejecting the same `cycleLen < 15`; the
`LutealPhase <= 0` guard's sole caller sets the default the line above;
`tailInts`/`tailCycles` `len <= n` slices identically; min/max scan boundaries
keep the same extremum; capacity hints; `CycleLengthSpread` falls through to 0).
Real-gap kills landed on this branch from the `CONDITIONALS_NEGATION`/folding
survivors: the `.ics` feed lost its medical disclaimer
(`calendar_feed_service.go:117`), mis-folded long lines
(`calendar_feed_ics.go:216,226`), and resolved the owner's "today" in UTC instead
of the request timezone (`calendar_feed_service.go:106`); the post-restore
luteal-phase refresh no-op'd on success (`import_service.go:388`). The two
remaining tz-guards (`day_feedback_policy.go:62`, `day_service.go:366`) are
equivalent — `CalendarDay` uses `value.Date()` (no `In(location)` shift), so
`location` cancels through the subsequent UTC-midnight canonicalization. On the
webhook side the scheme-guard negation (`webhook_delivery.go:152`, an SSRF /
scheme-injection defence that refuses `file://`/`ftp://`/…) is killed by pinning
the `ErrWebhookDeliveryURLScheme` sentinel; `webhook_notify_service.go:247` is
equivalent (a best-effort watermark write whose mutant only flips which branch
logs). The remaining survivors are all `CONDITIONALS_BOUNDARY`. A sample of 41
across the highest-risk files (`cycles.go` ×13, `stats_cycle_insights.go` ×14,
`onboarding_service.go` ×7, `stats_service.go` ×3, `symptom_service.go` ×4) was
triaged **41/41 equivalent** — every one is a boundary pattern that provably
preserves the observable result:

- **clamp-to-const** guards that fall through to the same value
  (`ClampOnboardingCycleLength`/`ClampOnboardingPeriodLength`,
  `statsInsightProgress`, the `<= 0`/`<= n` reserve guards);
- **`sort.Slice` `Less` comparators** (`<`/`>` → `<=`/`>=` on strictly-ordered,
  distinct keys leaves the order unchanged);
- **min/max scans** (`if v < min`/`if v > max`) — same extremum either way;
- **top-N truncation** (`if len(items) > N { return items[:N] }`) — at
  `len == N` both return the same slice;
- **`make(…, cap)` capacity hints** (ARITHMETIC/INVERT on a preallocation size);
- **index-bounded unreachable guards** (e.g. `markerDay < 1` where the loop index
  guarantees `markerDay ≥ 5`; `cycleLength <= 0` on a sorted-distinct-day diff).

Killing these would mean pinning arbitrary clamp constants and sort tie-breaks
with brittle tests — which the triage policy explicitly forbids (equivalent
mutant → document, not kill; never weaken coverage to raise efficacy). The
efficacy figure is therefore left as measured; the boundary class is triaged and
closed, not chased to 100%. **Everything below this line is the prior `a6d7e41`
measurement, pending re-triage against this run.**

## Score (prior — `a6d7e41`)

**Source: workflow_dispatch run
[28758365493](https://github.com/ovumcy/ovumcy-web/actions/runs/28758365493)**
on `mutation.yml` (`mutation-baseline (internal_services)` job, single
unsharded run, green) — the same run that refreshed `internal-api.md` (PR
#174) and `internal-security.md`. Numbers confirmed two independent ways:
(a) gremlins' own end-of-run summary line in the job log, (b) counting
`"status"` values directly in the downloaded `internal_services.json`. Both
agree exactly.

| Metric | Value |
|--------|-------|
| Killed | 1478 |
| Lived (survivors) | 62 — 4 reconciled equivalents (below) + 58 new/not yet triaged |
| Timed out | 5 (property/fuzz runtime; not survivors, excluded from efficacy) |
| Not covered | 62 |
| Not viable | 0 |
| **Test efficacy** | **95.97%** — killed / (killed + lived) = 1478 / 1540 |
| Mutator coverage | 96.13% — (killed + lived) / (killed + lived + not covered) = 1540 / 1602 |

The efficacy figure dropped from the previously-measured 99.73% (`ac3a4af`) to
95.97% here — not a regression in test quality, but 43 feature commits
(webhooks, `.ics` calendar feed, reminder banner/scheduler, per-user timezone
persistence, JSON import/restore, prediction-struct refactor) landing between
`ac3a4af` and `a6d7e41` that added real code whose mutants have not yet been
individually triaged. See "Newly surfaced survivors" below — do not read the
raw 95.97% as "4% of behavior is untested"; some fraction of the 58 new
survivors are almost certainly equivalent mutants like the ones already
documented for this package and for `internal/security`.

## Round 3 hardening (2026-06-13)

The 10 commits between `ac3a4af` and `main` (audit phases 2–3, robustness/auth
hardening) introduced new code whose mutants were not yet covered, drifting the
killable-survivor count up from 4. Round 3 adds six focused test files
(`mutation_round3_{cycles,dashboard,day,i18n,stats,auth}_test.go`, ~52 tests)
that close the genuine gaps. **Every kill was verified per-mutant**: the exact
gremlins mutation was applied to the source and the targeted test confirmed to
fail, then reverted. Verified-killed survivor classes include:

- cycle math: `BuildCycleStats` observed-vs-detected starts, nil-location guards
  (`cycle_anchor`, `cycle_baseline`), `CalcOvulationDay`/`PredictCycleWindow`/
  `CycleLengthSpread`/`ResolveLutealPhase` boundaries;
- dashboard: irregular range `Max==Min`, `dashboardCycleHeroCurrentPhase`
  menstrual/ovulation/luteal day boundaries;
- day/calendar: `DayHasData`/`IsAutoFilledPeriodCandidate` mood boundaries,
  upsert/cycle-start transaction-error propagation;
- i18n: `LocalizedMonthYear`/`LocalizedDateLabel`/`LocalizedDashboardDate` January
  boundary, `russianPluralForm` lastDigit 1/2/4 boundaries;
- stats: reliability thresholds (3/6 cycles), `phaseForCompletedCycleDay` phase
  boundaries, `classifyStatsCycleFactorComparison` ±delta boundaries,
  `predictionExplanationPrimaryKey` branch selection, `compareISODate`,
  builtin-symptom sort;
- auth: `AuthAttemptPolicy.Configure` window lower bound, `attempt_limiter` sweep
  counter/size-guard, CAS session-version bump assertion.

The headline efficacy figure is re-measured by the weekly CI `mutation.yml` job
(clean Linux, stable Docker for the Postgres integration tests) and refreshes
from there — local Windows re-measurement was not used for the number because
(a) the Docker-backed Postgres integration tests (`testdb.StartPostgresDSN`)
perturb gremlins' single coverage pass when Docker is slow/cold, and
(b) gremlins' parallel-worker runs were not reproducible on this host. The
per-mutant verification above is the authoritative evidence that these mutants
are killed.

## Documented equivalent mutants

Reconciled against the `28758365493` survivor set: all 4 mutants below are
still present and still equivalent under the same argument — only their line
numbers shifted (intervening commits added code earlier in each file). None
of the previously-documented equivalents were killed or disappeared.

### 1–2. `cycles.go:337` — luteal-phase default guard (BOUNDARY, NEGATION)

```go
if stats.LutealPhase <= 0 {            // mutated
    stats.LutealPhase = defaultLutealPhaseDays
}
```

`applyPredictedCycleStats` has a single caller, `BuildCycleStats`, which sets
`stats.LutealPhase = defaultLutealPhaseDays` (= 14) on the line directly above the
call. The guard never sees `LutealPhase <= 0`:

- `<= 0` → `< 0` (BOUNDARY): `14 < 0` is still false — identical behavior.
- `<= 0` → `> 0` (NEGATION): `14 > 0` is true, but the body re-assigns
  `defaultLutealPhaseDays` over a value that already equals it — a no-op.

A defensive guard for a state no production path produces. Killing it would mean
calling the unexported helper with a hand-built `LutealPhase <= 0`, i.e. testing
dead code — declined per the no-brittle-tests policy.

Entries 3 and 4 held for the code of `a6d7e41` and **no longer hold**. The filtered logs
now also go to `ResolvePregnancyPause`, and `BuildCycleStats` now also reads `today` for
`BleedingOutsideCycleStart`, so both mutants change what the owner is shown. The lines are
170 and 172 today, and `cycle_start_policy_mutation_round4_test.go` covers them. The
arguments stay here as history.

### 3. `cycle_start_policy.go:80` — implantation pre-filter (ARITHMETIC_BASE)

```go
filtered := filterLogsNotAfter(logs, targetDay.AddDate(0, 0, -1))   // mutated
stats := BuildCycleStats(filtered, targetDay.Add(-time.Second))
```

`BuildCycleStats` re-applies `filterLogsNotAfter(logs, dateOnly(now))` internally,
clamping to `targetDay - 1d` regardless of the caller's pre-filter. Mutating the
`-1` to a later cutoff lets more logs past the caller's filter, but the internal
clamp drops them again — effective input unchanged, so the Median/Average cycle
length and luteal phase this function reads are identical.

### 4. `cycle_start_policy.go:81` — implantation "as-of" instant (INVERT_NEGATIVES)

```go
stats := BuildCycleStats(filtered, targetDay.Add(-time.Second))   // mutated
```

`-time.Second` → `+time.Second` shifts `BuildCycleStats`'s internal
`today = dateOnly(now)` from `targetDay - 1d` to `targetDay`. Since `filtered`
already excludes everything after `targetDay - 1d`, the internal filter selects the
same set either way. The only `today`-sensitive outputs — `CurrentCycleDay` and
`CurrentPhase` — are never read by `potentialImplantationGapDays`. No observable
change.

## Newly surfaced survivors — not yet triaged

The 43 commits between `ac3a4af` and `a6d7e41` (webhooks, `.ics` calendar feed
token storage/lifecycle, reminder banner + scheduler, per-user timezone
persistence, JSON import/restore, the prediction multi-bool→struct refactor,
bcrypt cost raise) added real domain code whose mutants were never run against
before. Unlike the 4 mutants above, these 58 are **not** individually triaged
into "real gap" vs. "equivalent mutant" yet — that requires the same
per-mutant source review (apply the mutation, confirm no test fails, judge
reachability) applied to the legacy 4, which is a separate follow-up, not
implied by getting real numbers out of CI. Do not read the delta from the
prior 99.73% as "behavior regressed" — some fraction of these are almost
certainly equivalent mutants like the ones already documented above and in
`internal-security.md`.

One adjacent guard is explicitly **not** folded into entries #3–4 above despite
sitting one line below them: `cycle_start_policy.go:83` and `:86`
(`if cycleLength <= 0 { cycleLength = DashboardCycleReferenceLength(...) }`,
twice) are new fallback branches introduced by the same refactor that added
`ResolveLutealPhase`/`DashboardCycleReferenceLength` — each has a `BOUNDARY`
survivor and a killed `NEGATION` mutant. They were not part of the codebase at
`ac3a4af` and need their own equivalence review, not inherited from #3–4's
argument.

Survivor count by file (from `internal_services.json`, all files with at least
one survivor):

| File | Survivors |
|------|-----------|
| `cycles.go` | 13 (2 reconciled equivalents above; 11 new) |
| `dashboard_cycle.go` | 7 |
| `cycle_start_policy.go` | 7 (2 reconciled equivalents above; 5 new) |
| `import_service.go` | 7 |
| `day_service.go` | 5 |
| `date_i18n_policy.go` | 5 |
| `cycle_signals.go` | 3 |
| `dashboard_view_service.go` | 3 |
| `dashboard_cycle_hero.go` | 3 |
| `calendar_days.go` | 2 |
| `i18n_policy.go` | 2 |
| `attempt_limiter.go` | 1 |
| `cycle_baseline.go` | 1 |
| `day_input.go` | 1 |
| `day_feedback_policy.go` | 1 |
| `calendar_view_policy.go` | 1 |

The 62 not-covered mutants concentrate in `dashboard_cycle_hero.go` (11) and
`stats_cycle_factor_context.go` (11), followed by `stats_page_view_service.go`
(6), `i18n_policy.go` (5), and `stats_phase_insights.go` (5) — worth checking
whether these are dead code, tested only at the integration/e2e layer, or a
genuine gap before the next triage pass. The 5 timed-out mutants are in
`cycles.go` (4) and `day_service.go` (1) — property/fuzz runtime, not
survivors, excluded from efficacy per the existing convention.
