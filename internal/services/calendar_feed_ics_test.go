package services

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// predictableFeedUser builds an owner with a stable, predictable cycle so the
// builder emits prediction events. now is chosen so the last period start is in
// the recent past and future cycles fall ahead.
func predictableFeedUser(t *testing.T, lastPeriodStart string) *models.User {
	t.Helper()
	start := mustParseDashboardDay(t, lastPeriodStart)
	return &models.User{
		ID:              7,
		CycleLength:     28,
		PeriodLength:    5,
		LutealPhase:     14,
		LastPeriodStart: &start,
	}
}

func predictableFeedLogs(t *testing.T) []models.DailyLog {
	t.Helper()
	// Four cycle starts 28 days apart are three completed cycles — the history
	// the fertility half needs before the feed may send an ovulation date.
	return []models.DailyLog{
		{Date: mustParseDashboardDay(t, "2025-12-08"), IsPeriod: true, CycleStart: true},
		{Date: mustParseDashboardDay(t, "2026-01-05"), IsPeriod: true, CycleStart: true},
		{Date: mustParseDashboardDay(t, "2026-02-02"), IsPeriod: true, CycleStart: true},
		{Date: mustParseDashboardDay(t, "2026-03-02"), IsPeriod: true, CycleStart: true},
	}
}

// dayBoundaryFeedLogs is predictableFeedLogs shifted so the projected ovulation
// of the current cycle lands exactly on 2026-03-10: four cycle starts 28 days
// apart ending 2026-02-25, and ovulation = cycle start + (28 - 14) - 1. A feed
// rendered with "today" = 2026-03-10 keeps that event; one rendered with "today"
// = 2026-03-11 drops it as past. That single-day difference is what makes the
// owner-vs-request timezone choice observable in the .ics body itself.
func dayBoundaryFeedLogs(t *testing.T) []models.DailyLog {
	t.Helper()
	return []models.DailyLog{
		{Date: mustParseDashboardDay(t, "2025-12-03"), IsPeriod: true, CycleStart: true},
		{Date: mustParseDashboardDay(t, "2025-12-31"), IsPeriod: true, CycleStart: true},
		{Date: mustParseDashboardDay(t, "2026-01-28"), IsPeriod: true, CycleStart: true},
		{Date: mustParseDashboardDay(t, "2026-02-25"), IsPeriod: true, CycleStart: true},
	}
}

// TestFoldICSLine pins RFC 5545 §3.1 line folding: a content line over 75
// octets is split with CRLF+space and no line sent exceeds 75 octets, its
// leading space counted, while a line at or under the limit is emitted verbatim.
// The expected lengths are written out from the RFC. Kills the foldICSLine
// boundary/negation survivors (the fold on/off guard at len<=75 and the
// segment-length guard) — a broken fold yields .ics lines strict calendar
// parsers reject, or a spurious fold in a short line.
func TestFoldICSLine(t *testing.T) {
	t.Parallel()

	// At or under the limit: returned verbatim, never folded.
	for _, n := range []int{3, 75} {
		line := strings.Repeat("a", n)
		if got := foldICSLine(line); got != line {
			t.Fatalf("foldICSLine(%d-octet line) = %q, want it unchanged", n, got)
		}
	}

	// Over the limit: each line sent is at most 75 octets, and every line after
	// the first spends one of them on the leading space.
	for _, tc := range []struct {
		octets int
		want   []int
	}{
		{octets: 76, want: []int{75, 2}},
		{octets: 149, want: []int{75, 75}},
		{octets: 150, want: []int{75, 75, 2}},
	} {
		line := strings.Repeat("a", tc.octets)
		folded := foldICSLine(line)
		var got []int
		for i, sent := range strings.Split(folded, "\r\n") {
			if i > 0 && !strings.HasPrefix(sent, " ") {
				t.Fatalf("a continuation of the %d-octet line does not start with a space: %q", tc.octets, sent)
			}
			got = append(got, len(sent))
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("a %d-octet line is sent as lines of %v octets, want %v", tc.octets, got, tc.want)
		}
		if unfolded := strings.ReplaceAll(folded, "\r\n ", ""); unfolded != line {
			t.Fatalf("the folded %d-octet line does not unfold to itself: %q", tc.octets, unfolded)
		}
	}
}

func TestBuildCalendarFeedICSEmitsNeutralEventsWithDisclaimer(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")
	now := mustParseDashboardDay(t, "2026-03-20")

	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       user,
		Logs:       predictableFeedLogs(t),
		Now:        now,
		Location:   time.UTC,
		Disclaimer: "Predictions are estimates, not medical advice or a method of contraception.",
	}))

	// Structural RFC 5545 markers (never localized copy).
	for _, marker := range []string{"BEGIN:VCALENDAR", "END:VCALENDAR", "BEGIN:VEVENT", "END:VEVENT", "SUMMARY:", "DESCRIPTION:", "DTSTART;VALUE=DATE:"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("expected .ics to contain %q, got:\n%s", marker, body)
		}
	}

	if !strings.Contains(body, "\r\n") {
		t.Fatalf("expected CRLF line endings per RFC 5545")
	}

	// Neutral-title invariant: no phase word, no date digits, no symptom hint in
	// any SUMMARY line. The concrete date must live only in DTSTART/DTEND.
	assertNeutralSummaries(t, body)

	// Disclaimer must be present in a DESCRIPTION line (medical-safety).
	if !strings.Contains(body, "DESCRIPTION:Predictions are estimates") {
		t.Fatalf("expected medical-safety disclaimer in DESCRIPTION, got:\n%s", body)
	}
}

// assertNeutralSummaries fails if any SUMMARY line leaks a cycle phase, a date,
// or a symptom token. It asserts the fixed neutral label and the absence of
// health specifics — the data-minimization invariant.
func assertNeutralSummaries(t *testing.T, body string) {
	t.Helper()
	leakyTokens := []string{
		"ovulation", "Ovulation", "fertile", "Fertile", "period", "Period",
		"menstru", "luteal", "follicular", "2026", "03-", "symptom",
	}
	sawSummary := false
	for _, line := range strings.Split(body, "\r\n") {
		if !strings.HasPrefix(line, "SUMMARY:") {
			continue
		}
		sawSummary = true
		if line != "SUMMARY:Ovumcy: reminder (estimate)" {
			t.Fatalf("SUMMARY is not the fixed neutral label: %q", line)
		}
		for _, token := range leakyTokens {
			if strings.Contains(line, token) {
				t.Fatalf("SUMMARY leaks health-specific token %q: %q", token, line)
			}
		}
	}
	if !sawSummary {
		t.Fatalf("expected at least one SUMMARY line")
	}
}

func TestBuildCalendarFeedICSSuppressesForPregnancyPause(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")
	now := mustParseDashboardDay(t, "2026-03-20")

	logs := append(predictableFeedLogs(t),
		// A positive pregnancy test with no later cycle start pauses predictions.
		models.DailyLog{Date: mustParseDashboardDay(t, "2026-03-10"), PregnancyTest: models.PregnancyTestPositive},
	)

	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       user,
		Logs:       logs,
		Now:        now,
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))

	if strings.Contains(body, "BEGIN:VEVENT") {
		t.Fatalf("pregnancy-pause must suppress ALL prediction events, got:\n%s", body)
	}
	// The calendar shell must still be well-formed (a valid, empty feed).
	if !strings.Contains(body, "BEGIN:VCALENDAR") || !strings.Contains(body, "END:VCALENDAR") {
		t.Fatalf("expected a well-formed empty VCALENDAR, got:\n%s", body)
	}
}

func TestBuildCalendarFeedICSSuppressesForUnpredictableCycle(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")
	user.UnpredictableCycle = true
	now := mustParseDashboardDay(t, "2026-03-20")

	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       user,
		Logs:       predictableFeedLogs(t),
		Now:        now,
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))

	if strings.Contains(body, "BEGIN:VEVENT") {
		t.Fatalf("unpredictable-cycle mode must suppress ALL prediction events, got:\n%s", body)
	}
}

// TestBuildCalendarFeedICSSuppressesForOverdueCycle covers the third
// medical-safety gate on the feed: an account whose cycle has run past its own
// reference length by more than a week emits no prediction events.
//
// This is the surface where the phantom travelled furthest — the builder projects
// three cycles ahead, so an overdue account pushed up to six invented all-day
// events into whatever third-party calendar client holds the subscription, where
// they outlive any in-app correction. The 2026-03-02 anchor with a 28-day cadence
// puts "today" = 2026-04-25 on cycle day 55 against a 28-day reference.
//
// The first subtest is the positive anchor: the same account, same logs, a date
// inside the reference length still gets its events, so the suppressed case
// cannot pass by emitting nothing for an unrelated reason.
func TestBuildCalendarFeedICSSuppressesForOverdueCycle(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")
	logs := predictableFeedLogs(t)

	renderFeed := func(now time.Time) string {
		return string(buildTestFeedICS(CalendarFeedICSInput{
			User:       user,
			Logs:       logs,
			Now:        now,
			Location:   time.UTC,
			Disclaimer: "disclaimer",
		}))
	}

	t.Run("a cycle inside its reference length still emits events", func(t *testing.T) {
		body := renderFeed(mustParseDashboardDay(t, "2026-03-20"))
		if !strings.Contains(body, "BEGIN:VEVENT") {
			t.Fatalf("expected prediction events inside the reference length, got:\n%s", body)
		}
	})

	t.Run("an overdue cycle without a thermal shift emits no event", func(t *testing.T) {
		now := mustParseDashboardDay(t, "2026-04-25")

		stats := NewStatsService(nil, nil).BuildCycleStatsFromLogs(user, logs, now, time.UTC)
		if !DashboardCycleOverdue(user, stats) {
			t.Fatalf("test setup expects an overdue cycle: cycle day %d against reference %d",
				stats.CurrentCycleDay, DashboardCycleReferenceLength(user, stats))
		}

		body := renderFeed(now)
		if strings.Contains(body, "BEGIN:VEVENT") {
			t.Fatalf("an overdue cycle must suppress ALL prediction events, got:\n%s", body)
		}
		// The subscription must not break: with no prediction and no confirmed
		// day to publish, suppression is the well-formed empty VCALENDAR a client
		// keeps polling.
		for _, marker := range []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:" + calendarFeedProductID, "END:VCALENDAR"} {
			if !strings.Contains(body, marker) {
				t.Fatalf("expected a well-formed empty VCALENDAR carrying %q, got:\n%s", marker, body)
			}
		}
	})

	// The overdue gate withholds projections, not the day the owner's own
	// temperatures confirmed: that one event survives it, and nothing else does.
	t.Run("an overdue cycle with a thermal shift emits only the confirmed day", func(t *testing.T) {
		shiftUser, shiftLogs, _ := outboundConfirmedFixture(t, true)
		now := mustParseDashboardDay(t, "2026-04-10")
		if stats := BuildCycleStatsFromLogs(shiftUser, shiftLogs, now, time.UTC); !DashboardCycleOverdue(shiftUser, stats) {
			t.Fatalf("test setup expects an overdue cycle: cycle day %d", stats.CurrentCycleDay)
		}

		events := calendarFeedEvents(CalendarFeedICSInput{User: shiftUser, Logs: shiftLogs, Now: now, Location: time.UTC})
		if len(events) != 1 || events[0].kind != calendarFeedKindOvulation || CalendarDayKey(events[0].date) != "2026-03-11" {
			t.Fatalf("overdue feed events = %#v, want exactly the confirmed ovulation on 2026-03-11", events)
		}
	})
}

func TestBuildCalendarFeedICSHandlesNoBaseline(t *testing.T) {
	// A user with no last period start and no logs yields a valid empty feed,
	// never a panic or a fabricated event.
	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       &models.User{ID: 1, CycleLength: 28},
		Logs:       nil,
		Now:        mustParseDashboardDay(t, "2026-03-20"),
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))
	if strings.Contains(body, "BEGIN:VEVENT") {
		t.Fatalf("expected no events without a baseline, got:\n%s", body)
	}
	if !strings.Contains(body, "BEGIN:VCALENDAR") {
		t.Fatalf("expected a well-formed VCALENDAR, got:\n%s", body)
	}
}

func TestBuildCalendarFeedICSHandlesNilUser(t *testing.T) {
	// A nil user (defensive guard) must yield a well-formed, empty VCALENDAR —
	// never a panic and never a fabricated event.
	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       nil,
		Logs:       predictableFeedLogs(t),
		Now:        mustParseDashboardDay(t, "2026-03-20"),
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))
	if strings.Contains(body, "BEGIN:VEVENT") {
		t.Fatalf("expected no events for a nil user, got:\n%s", body)
	}
	if !strings.Contains(body, "BEGIN:VCALENDAR") || !strings.Contains(body, "END:VCALENDAR") {
		t.Fatalf("expected a well-formed empty VCALENDAR, got:\n%s", body)
	}
}

// TestBuildCalendarFeedICSUIDsAreStableAcrossRenderTime pins the RFC 5545 UID
// stability invariant: two renders over the same logs at different `now`
// (different subscription polls) must mint the IDENTICAL set of VEVENT UIDs,
// so a calendar client recognizes the same logical events instead of
// recreating them (which would lose alarms/edits and fire spurious
// notifications). Only DTSTAMP may differ between the two renders.
func TestBuildCalendarFeedICSUIDsAreStableAcrossRenderTime(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")
	logs := predictableFeedLogs(t)

	firstBody := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       user,
		Logs:       logs,
		Now:        mustParseDashboardDay(t, "2026-03-20"),
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))
	secondBody := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       user,
		Logs:       logs,
		Now:        mustParseDashboardDay(t, "2026-03-21"),
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))

	firstUIDs := extractICSUIDs(t, firstBody)
	secondUIDs := extractICSUIDs(t, secondBody)
	if len(firstUIDs) == 0 {
		t.Fatalf("expected at least one VEVENT, got:\n%s", firstBody)
	}
	if diff := cmpStringSets(firstUIDs, secondUIDs); diff != "" {
		t.Fatalf("UID set changed across renders at different `now`: %s", diff)
	}
}

// TestBuildCalendarFeedICSUIDsAreUniqueWithinARender pins uniqueness: no two
// VEVENTs in the same feed share a UID (a calendar client keys events by UID,
// so a collision would silently drop one event).
func TestBuildCalendarFeedICSUIDsAreUniqueWithinARender(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")

	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       user,
		Logs:       predictableFeedLogs(t),
		Now:        mustParseDashboardDay(t, "2026-03-20"),
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))

	uids := extractICSUIDs(t, body)
	if len(uids) == 0 {
		t.Fatalf("expected at least one VEVENT, got:\n%s", body)
	}
	seen := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		if _, dup := seen[uid]; dup {
			t.Fatalf("duplicate UID %q within one render:\n%s", uid, body)
		}
		seen[uid] = struct{}{}
	}
}

// TestBuildCalendarFeedICSUIDCarriesNoIdentifyingData pins data-minimization
// on the UID itself: it must be exactly the opaque keyed form — no kind, no
// email, no user id, no capability token, no render-order index.
func TestBuildCalendarFeedICSUIDCarriesNoIdentifyingData(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")
	user.Email = "owner@example.com"

	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:       user,
		Logs:       predictableFeedLogs(t),
		Now:        mustParseDashboardDay(t, "2026-03-20"),
		Location:   time.UTC,
		Disclaimer: "disclaimer",
	}))

	uids := extractICSUIDs(t, body)
	if len(uids) == 0 {
		t.Fatalf("expected at least one VEVENT, got:\n%s", body)
	}
	for _, uid := range uids {
		if !opaqueCalendarFeedUID.MatchString(uid) {
			t.Fatalf("UID %q does not match the opaque keyed form, got:\n%s", uid, body)
		}
		if strings.Contains(uid, "example.com") || strings.Contains(uid, "owner") {
			t.Fatalf("UID %q appears to leak owner-identifying data", uid)
		}
	}
}

// extractICSUIDs pulls every UID: content-line value out of a rendered .ics
// body, in order.
func extractICSUIDs(t *testing.T, body string) []string {
	t.Helper()
	var uids []string
	for _, line := range strings.Split(body, "\r\n") {
		if rest, ok := strings.CutPrefix(line, "UID:"); ok {
			uids = append(uids, rest)
		}
	}
	return uids
}

// cmpStringSets reports a human-readable difference between two string slices
// treated as sets, or "" if they contain the same elements.
func cmpStringSets(a, b []string) string {
	setA := make(map[string]int)
	for _, v := range a {
		setA[v]++
	}
	setB := make(map[string]int)
	for _, v := range b {
		setB[v]++
	}
	if len(setA) != len(setB) {
		return fmt.Sprintf("different sizes: %v vs %v", a, b)
	}
	for k, v := range setA {
		if setB[k] != v {
			return fmt.Sprintf("%v vs %v", a, b)
		}
	}
	return ""
}

// TestBuildCalendarFeedICSRefusesABlankDisclaimer: when the localized
// disclaimer resolves to "" (a nil provider, an unresolved copy key) or to
// whitespace, the builder renders a well-formed feed with ZERO events instead of
// events whose DESCRIPTION is empty. The control is the same input with a real
// disclaimer, which must project events carrying it.
func TestBuildCalendarFeedICSRefusesABlankDisclaimer(t *testing.T) {
	input := CalendarFeedICSInput{
		User:     predictableFeedUser(t, "2026-03-02"),
		Logs:     predictableFeedLogs(t),
		Now:      mustParseDashboardDay(t, "2026-03-20"),
		Location: time.UTC,
	}

	input.Disclaimer = "estimate only"
	control := string(buildTestFeedICS(input))
	events := strings.Count(control, "BEGIN:VEVENT")
	if events == 0 {
		t.Fatalf("fixture: the feed must project events:\n%s", control)
	}
	if got := strings.Count(control, "\r\nDESCRIPTION:estimate only\r\n"); got != events {
		t.Fatalf("control: a non-empty disclaimer reaches every event: %d of %d", got, events)
	}

	for _, blank := range []string{"", "   ", "\t\n"} {
		input.Disclaimer = blank
		body := string(buildTestFeedICS(input))
		if got := strings.Count(body, "BEGIN:VEVENT"); got != 0 {
			t.Fatalf("a blank disclaimer %q still published %d events:\n%s", blank, got, body)
		}
		if !strings.HasPrefix(body, "BEGIN:VCALENDAR\r\n") || !strings.HasSuffix(body, "END:VCALENDAR\r\n") {
			t.Fatalf("a refused feed must stay a well-formed VCALENDAR:\n%s", body)
		}
	}
}

// TestBuildCalendarFeedICSProjectsExactlyThreeCyclesAheadAsSingleDays pins the
// CURRENT horizon on purpose, as a decision to revisit rather than a statement of
// approval. The feed chains next-period events two and three cycles beyond the
// first (and an ovulation event for the running cycle and N+1 only, WEB-388), each a single all-day date
// with no widened range. The calendar grid's rule against widening chained cycles
// concerns the START RANGE only (a spread drawn around a projection of a
// projection); the grid itself also chains single projected periods across the
// visible month, so the feed's far period dates are the same kind of claim, not a
// wider one. Fertility is bounded on both: no ovulation past N+1 (WEB-388).
func TestBuildCalendarFeedICSProjectsExactlyThreeCyclesAheadAsSingleDays(t *testing.T) {
	input := CalendarFeedICSInput{
		User:       predictableFeedUser(t, "2026-03-02"),
		Logs:       predictableFeedLogs(t),
		Now:        mustParseDashboardDay(t, "2026-03-20"),
		Location:   time.UTC,
		Disclaimer: "estimate only",
	}
	body := string(buildTestFeedICS(input))
	events := calendarFeedEvents(input)

	var periods []time.Time
	ovulations := 0
	for _, event := range events {
		switch event.kind {
		case calendarFeedKindPeriod:
			periods = append(periods, event.date)
		case calendarFeedKindOvulation:
			ovulations++
		}
	}
	if got := strings.Count(body, "BEGIN:VEVENT"); got != len(events) {
		t.Fatalf("the body carries %d events, the resolver %d", got, len(events))
	}
	if len(periods) != 3 {
		t.Fatalf("expected exactly three projected period events (this cycle's end and the two after it), got %d:\n%s", len(periods), body)
	}
	for i := 1; i < len(periods); i++ {
		if gap := CalendarDaysBetween(periods[i-1], periods[i]); gap != 28 {
			t.Fatalf("chained period events are one cycle apart, got %d days between #%d and #%d", gap, i, i+1)
		}
	}
	// 2026-03-02 + 28 days is the first projected start; the third is 56 days later.
	if want := mustParseDashboardDay(t, "2026-03-30"); !periods[0].Equal(want) {
		t.Fatalf("first projected period = %s, want %s", periods[0].Format("2006-01-02"), want.Format("2006-01-02"))
	}

	// Ovulation: cycle 0's day (2026-03-16) is already behind now, and only N+1
	// may carry one (WEB-388): 2026-04-12, never cycle 2's 2026-05-10.
	if ovulations != 1 {
		t.Fatalf("expected exactly one projected ovulation event (N+1), got %d:\n%s", ovulations, body)
	}
	if !strings.Contains(body, "DTSTART;VALUE=DATE:20260412\r\n") || strings.Contains(body, "DTSTART;VALUE=DATE:20260510\r\n") {
		t.Fatalf("the ovulation event belongs to N+1 (2026-04-12) and not to N+2 (2026-05-10):\n%s", body)
	}

	// Every event is a single all-day date: DTEND is the day after DTSTART.
	pairs := regexp.MustCompile(`DTSTART;VALUE=DATE:(\d{8})\r\nDTEND;VALUE=DATE:(\d{8})`).FindAllStringSubmatch(body, -1)
	if len(pairs) != strings.Count(body, "BEGIN:VEVENT") {
		t.Fatalf("every event has a DTSTART/DTEND pair: %d of %d", len(pairs), strings.Count(body, "BEGIN:VEVENT"))
	}
	for _, pair := range pairs {
		start, _ := time.Parse("20060102", pair[1])
		end, _ := time.Parse("20060102", pair[2])
		if end.Sub(start) != 24*time.Hour {
			t.Fatalf("event %s..%s is not a single all-day date", pair[1], pair[2])
		}
	}
}

// The test below pins CURRENT behaviour — a decision to revisit, not approval:
// the feed's period horizon does not shrink with the data behind it, while the
// ovulation events wait for three completed cycles.
func TestBuildCalendarFeedICSOfAnAccountWithOneCompletedCycleProjectsThreePeriodsAndNoOvulation(t *testing.T) {
	logs := []models.DailyLog{
		{Date: mustParseDashboardDay(t, "2026-02-02"), IsPeriod: true, CycleStart: true},
		{Date: mustParseDashboardDay(t, "2026-03-02"), IsPeriod: true, CycleStart: true},
	}
	now := mustParseDashboardDay(t, "2026-03-20")
	user := predictableFeedUser(t, "2026-03-02")

	if got := BuildCycleStatsFromLogs(user, logs, now, time.UTC).CompletedCycleCount; got != 1 {
		t.Fatalf("fixture: the account must hold exactly one completed cycle, got %d", got)
	}

	input := CalendarFeedICSInput{User: user, Logs: logs, Now: now, Location: time.UTC, Disclaimer: "estimate only"}
	body := string(buildTestFeedICS(input))
	events := calendarFeedEvents(input)
	if got := strings.Count(body, "BEGIN:VEVENT"); got != len(events) {
		t.Fatalf("the body carries %d events, the resolver %d", got, len(events))
	}
	periods, ovulations := 0, 0
	for _, event := range events {
		switch event.kind {
		case calendarFeedKindPeriod:
			periods++
		case calendarFeedKindOvulation:
			ovulations++
		}
	}
	if periods != 3 {
		t.Fatalf("one completed cycle projects three period events, got %d:\n%s", periods, body)
	}
	if ovulations != 0 {
		t.Fatalf("one completed cycle is below the three-cycle fertility floor, so no ovulation event may be sent, got %d:\n%s", ovulations, body)
	}
}

func TestBuildCalendarFeedICSProjectsMultipleCyclesAndEscapesDescription(t *testing.T) {
	user := predictableFeedUser(t, "2026-03-02")
	now := mustParseDashboardDay(t, "2026-03-20")

	body := string(buildTestFeedICS(CalendarFeedICSInput{
		User:     user,
		Logs:     predictableFeedLogs(t),
		Now:      now,
		Location: time.UTC,
		// Commas/semicolons/newlines must be escaped per RFC 5545 §3.3.11.
		Disclaimer: "estimate; not advice, really\nsecond line",
	}))

	// At least two upcoming cycles => multiple VEVENTs across the ~60-90d horizon.
	if got := strings.Count(body, "BEGIN:VEVENT"); got < 2 {
		t.Fatalf("expected multiple projected events, got %d:\n%s", got, body)
	}
	// The raw newline must not create a new content line; it is escaped to \n.
	if strings.Contains(body, "DESCRIPTION:estimate; not advice") {
		t.Fatalf("expected ';' and ',' escaped in DESCRIPTION, got:\n%s", body)
	}
	if !strings.Contains(body, `DESCRIPTION:estimate\; not advice\, really\nsecond line`) {
		t.Fatalf("expected escaped DESCRIPTION content, got:\n%s", body)
	}
}
