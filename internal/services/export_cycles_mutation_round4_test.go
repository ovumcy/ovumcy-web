package services

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A range holds a cycle when it holds the cycle's last day, and not before.
func TestMR4ARangeHoldsACycleUpToItsLastDay(t *testing.T) {
	logs, first, third := exportCyclesFixture(t)
	for days, want := range map[int]int{26: 0, 27: 1} {
		to := first.AddDate(0, 0, days)
		cycles, _ := buildExportCyclesForTest(t, logs, &first, &to, third.AddDate(0, 0, 30))
		if len(cycles.Summaries) != want {
			t.Errorf("a range over the first %d days of a 28-day cycle holds %d completed cycles, want %d", days+1, len(cycles.Summaries), want)
		}
	}
}

func TestMR4ACycleIsExportedOnTheDayTheNextOneStarts(t *testing.T) {
	logs, _, third := exportCyclesFixture(t)
	if cycles, _ := buildExportCyclesForTest(t, logs, nil, nil, third.AddDate(0, 0, 28)); len(cycles.Summaries) != 3 {
		t.Fatalf("%d completed cycles, want 3 with the one that ended yesterday", len(cycles.Summaries))
	}
}

// The days of a part are read after the export was opened, so they can be gone
// by then. The file goes on without them and still marks the onboarding start.
func TestMR4AnExportGoesOnWhenThePartsDaysAreGone(t *testing.T) {
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	reader := &stubExportDayReader{logs: []models.DailyLog{{UserID: 42, Date: day, Notes: "slept badly"}}}
	user := &models.User{ID: 42, Role: models.RoleOwner, LastPeriodStart: &day}
	ctx := context.Background()
	opened, err := NewExportService(reader, &stubExportSymptomReader{}).OpenDays(ctx, user, nil, nil, day, time.UTC)
	if err != nil {
		t.Fatalf("OpenDays: %v", err)
	}
	reader.logs = nil

	var rows []ExportCSVRow
	for {
		part, err := opened.NextCSVRows(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("NextCSVRows: %v", err)
		}
		rows = append(rows, part...)
	}
	if len(rows) != 1 || rows[0].Date != "2026-03-10" || !rows[0].CycleStart {
		t.Fatalf("rows = %+v, want only the onboarding start", rows)
	}
}

func TestMR4ARangeOpenOnOneSideStillBoundsTheOther(t *testing.T) {
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	logs := []models.DailyLog{{Date: day.AddDate(0, 0, -1)}, {Date: day}, {Date: day.AddDate(0, 0, 1)}}
	if kept := exportLogsInRange(logs, &day, nil); len(kept) != 2 || !kept[0].Date.Equal(day) {
		t.Errorf("from %s: kept %+v, want that day and the next", day.Format(exportDateLayout), kept)
	}
	if kept := exportLogsInRange(logs, nil, &day); len(kept) != 2 || !kept[1].Date.Equal(day) {
		t.Errorf("to %s: kept %+v, want that day and the one before", day.Format(exportDateLayout), kept)
	}
}
