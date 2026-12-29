package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A start window and an ovulation range are still sent on their own last day.
// Cycles of 26, 28, 28 and 34 days: the window ends on cycle day 35, the range
// (the ovulation of a 34-day cycle) on cycle day 20.
func TestMR4AFeedWindowIsSentThroughItsLastDay(t *testing.T) {
	logs := irregularVerdictLogs(0, 26, 54, 82, 116)
	for kind, cycleDay := range map[string]int{calendarFeedKindPeriodWindow: 35, calendarFeedKindOvulationWindow: 20} {
		today := irregularVerdictBase.AddDate(0, 0, 116+cycleDay-1)
		events := calendarFeedEvents(CalendarFeedICSInput{User: irregularVerdictUser(true), Logs: logs, Now: today, Location: time.UTC})
		windows := feedEventsOfKind(events, kind)
		if len(windows) != 1 || CalendarDayKey(windows[0].end) != CalendarDayKey(today) {
			t.Errorf("%s: got %v, want the one that ends today, %s", kind, windows, CalendarDayKey(today))
		}
	}
}

// Cycles of 28, 28, 28 and 34 days: the median start is the window's first day.
func TestMR4AStartOnTheWindowsFirstDayIsNotSentTwice(t *testing.T) {
	logs := irregularVerdictLogs(0, 28, 56, 84, 118)
	now := irregularVerdictBase.AddDate(0, 0, 118+9)
	events := calendarFeedEvents(CalendarFeedICSInput{User: irregularVerdictUser(true), Logs: logs, Now: now, Location: time.UTC})
	windows := feedEventsOfKind(events, calendarFeedKindPeriodWindow)
	if len(windows) != 1 || CalendarDaysBetween(irregularVerdictBase, windows[0].date) != 118+28 {
		t.Fatalf("fixture: want one window opening on the median start, got %v", windows)
	}
	for _, single := range feedEventsOfKind(events, calendarFeedKindPeriod) {
		if !single.date.After(windows[0].end) {
			t.Errorf("a period on %s is sent beside the window %s..%s that holds it", feedEventDay(single), feedEventDay(windows[0]), feedEventEnd(windows[0]))
		}
	}
}

func TestMR4AFeedPeriodSpanIsSentThroughItsLastDay(t *testing.T) {
	events := calendarFeedEvents(spanFeedInput(t, "2026-04-03", true, false, spanFeedThreeCycles...))
	spans := feedEventsOfKind(events, calendarFeedKindPeriodSpan)
	if len(spans) != 1 || feedEventDay(spans[0]) != "2026-03-30" || feedEventEnd(spans[0]) != "2026-04-03" {
		t.Fatalf("got %v, want the span 2026-03-30..2026-04-03 on its last day", spans)
	}
}

// Three cycles of 7 days with 2-day periods and two of 40 days with 14-day ones:
// the average period is as long as the median cycle, 7 days, and the expected
// spans still leave a day between them.
func TestMR4FeedPeriodSpansNeverTouch(t *testing.T) {
	first := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	var logs []models.DailyLog
	for _, period := range []struct{ start, days int }{{0, 2}, {7, 2}, {14, 2}, {21, 14}, {61, 14}, {101, 5}} {
		for day := range period.days {
			logs = append(logs, models.DailyLog{Date: first.AddDate(0, 0, period.start+day), IsPeriod: true, CycleStart: day == 0, AutoFilled: autoFilledMark(false)})
		}
	}
	user := irregularVerdictUser(false)
	user.CalendarFeedPeriodSpan = true
	now := first.AddDate(0, 0, 105)
	if stats := BuildCycleStatsFromLogs(user, logs, now, time.UTC); stats.MedianCycleLength != 7 || predictedPeriodLength(stats.AveragePeriodLength) != 7 {
		t.Fatalf("fixture: median cycle %d, average period %v, want 7 and 7", stats.MedianCycleLength, stats.AveragePeriodLength)
	}
	events := calendarFeedEvents(CalendarFeedICSInput{User: user, Logs: logs, Now: now, Location: time.UTC})
	spans := feedEventsOfKind(events, calendarFeedKindPeriodSpan)
	if len(spans) < 2 {
		t.Fatalf("fixture: want several spans, got %v", spans)
	}
	for index := 1; index < len(spans); index++ {
		if CalendarDaysBetween(spans[index-1].end, spans[index].date) < 2 {
			t.Errorf("the span ending %s touches the one starting %s", feedEventEnd(spans[index-1]), feedEventDay(spans[index]))
		}
	}
}
