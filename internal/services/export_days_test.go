package services

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// collectParts reads every part next yields.
func collectParts[Item any](t testing.TB, next func(context.Context) ([]Item, error)) (all []Item, parts int) {
	t.Helper()
	for {
		items, err := next(context.Background())
		if errors.Is(err, io.EOF) {
			return all, parts
		}
		if err != nil {
			t.Fatalf("read part %d: %v", parts+1, err)
		}
		parts++
		all = append(all, items...)
	}
}

func openExportDays(t testing.TB, service *ExportService, user *models.User, today time.Time) *ExportDays {
	t.Helper()
	days, err := service.OpenDays(context.Background(), user, nil, nil, today, time.UTC)
	if err != nil {
		t.Fatalf("OpenDays() unexpected error: %v", err)
	}
	return days
}

// The parts of a long export add up to its days, once each and in order, and
// none of them holds more than a part's days.
func TestExportDaysReadsEveryDayOnceInBoundedParts(t *testing.T) {
	start := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	const stored = 2*daysPerPart + 1
	logs := make([]models.DailyLog, 0, stored)
	want := make([]string, 0, stored)
	for index := range stored {
		// A gap every few days: a part is counted in stored days, not in dates.
		day := start.AddDate(0, 0, index+index/5)
		logs = append(logs, models.DailyLog{Date: day, Notes: "note"})
		want = append(want, day.Format(exportDateLayout))
	}
	reader := &stubExportDayReader{logs: logs}
	service := NewExportService(reader, &stubExportSymptomReader{})
	user := &models.User{ID: 42, Role: models.RoleOwner}
	today := logs[stored-1].Date

	days := openExportDays(t, service, user, today)
	if days.Count() != stored {
		t.Fatalf("Count() = %d, want %d", days.Count(), stored)
	}
	entries, parts := collectParts(t, days.NextJSONEntries)
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Date)
	}
	if !slices.Equal(got, want) || parts != 3 {
		t.Fatalf("read %d days in %d parts, want the %d stored days in 3", len(got), parts, stored)
	}

	rows, parts := collectParts(t, openExportDays(t, service, user, today).NextCSVRows)
	if len(rows) != stored || parts != 3 {
		t.Fatalf("read %d CSV rows in %d parts, want %d in 3", len(rows), parts, stored)
	}
	for index, ownerID := range reader.ownerIDs {
		if ownerID != user.ID {
			t.Fatalf("day read #%d ran for owner %d, want %d", index+1, ownerID, user.ID)
		}
	}
}

// Days that a restore adds between the planned ones come along, and no part
// grows past its dates.
func TestExportDaysKeepsPartsBoundedWhenDaysAreAddedMeanwhile(t *testing.T) {
	first := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	const stored, apart = 12, 100
	reader := &stubExportDayReader{}
	for index := range stored {
		reader.logs = append(reader.logs, models.DailyLog{Date: first.AddDate(0, 0, index*apart)})
	}
	user := &models.User{ID: 42, Role: models.RoleOwner}
	days := openExportDays(t, NewExportService(reader, &stubExportSymptomReader{}), user, first)

	reader.logs = nil
	for index := range stored * apart {
		reader.logs = append(reader.logs, models.DailyLog{Date: first.AddDate(0, 0, index)})
	}
	seen := make(map[string]bool)
	for {
		entries, err := days.NextJSONEntries(t.Context())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) > datesPerPart {
			t.Fatalf("a part holds %d days, want at most %d", len(entries), datesPerPart)
		}
		for _, entry := range entries {
			seen[entry.Date] = true
		}
	}
	for index := range stored {
		if date := first.AddDate(0, 0, index*apart).Format(exportDateLayout); !seen[date] {
			t.Errorf("the planned day %s is missing", date)
		}
	}
}

// The onboarding start gets exactly one row wherever it falls among the parts:
// before the first day, on a stored day, in a gap inside a part, between two
// parts, after the last day, and in an export without a day.
func TestExportDaysPlacesTheOnboardingStartOnceAmongTheParts(t *testing.T) {
	first := time.Date(2024, time.March, 1, 0, 0, 0, 0, time.UTC)
	var logs []models.DailyLog
	for index := range 2 * daysPerPart {
		day := first.AddDate(0, 0, index)
		switch {
		case index == 20: // a gap inside the first part
			continue
		case index > daysPerPart:
			day = day.AddDate(0, 0, 10) // a gap between the parts
		}
		logs = append(logs, models.DailyLog{Date: day})
	}
	lastOfFirstPart := logs[daysPerPart-1].Date
	for name, testCase := range map[string]struct {
		logs    []models.DailyLog
		start   time.Time
		newRows int
	}{
		"before the first day":   {logs, first.AddDate(0, 0, -3), 1},
		"on a stored day":        {logs, first.AddDate(0, 0, 5), 0},
		"in a gap of a part":     {logs, first.AddDate(0, 0, 20), 1},
		"between two parts":      {logs, lastOfFirstPart.AddDate(0, 0, 4), 1},
		"after the last day":     {logs, first.AddDate(2, 0, 0), 1},
		"without a stored day":   {nil, first, 1},
		"on the last part's end": {logs, logs[len(logs)-1].Date, 0},
	} {
		t.Run(name, func(t *testing.T) {
			service := NewExportService(&stubExportDayReader{logs: testCase.logs}, &stubExportSymptomReader{})
			user := &models.User{ID: 42, Role: models.RoleOwner, LastPeriodStart: &testCase.start}
			rows, _ := collectParts(t, openExportDays(t, service, user, first.AddDate(3, 0, 0)).NextCSVRows)
			if len(rows) != len(testCase.logs)+testCase.newRows {
				t.Fatalf("got %d rows, want %d", len(rows), len(testCase.logs)+testCase.newRows)
			}
			if !slices.IsSortedFunc(rows, func(a, b ExportCSVRow) int { return compareDates(a.Date, b.Date) }) {
				t.Fatal("the rows are not in date order")
			}
			marked := 0
			for _, row := range rows {
				if row.CycleStart {
					marked++
					if row.Date != testCase.start.Format(exportDateLayout) {
						t.Fatalf("the start is on %s, want %s", row.Date, testCase.start.Format(exportDateLayout))
					}
				}
			}
			if marked != 1 {
				t.Fatalf("%d rows carry the start, want 1", marked)
			}
		})
	}
}

func compareDates(a string, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// failingPartDayReader serves the history read and fails every later one.
type failingPartDayReader struct {
	stubExportDayReader
}

func (reader *failingPartDayReader) FetchLogsForOptionalRange(context.Context, uint, *time.Time, *time.Time, *time.Location) ([]models.DailyLog, error) {
	return nil, context.DeadlineExceeded
}

func (reader *failingPartDayReader) FetchAllLogsForUser(context.Context, uint) ([]models.DailyLog, error) {
	return reader.logs, nil
}

func TestExportDaysPassTheReadErrorsOn(t *testing.T) {
	user := &models.User{ID: 42}
	today := time.Now().UTC()
	service := NewExportService(&stubExportDayReader{err: context.Canceled}, &stubExportSymptomReader{})
	if _, err := service.OpenDays(context.Background(), user, nil, nil, today, time.UTC); !errors.Is(err, context.Canceled) {
		t.Fatalf("OpenDays() error = %v, want the history read's", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	logs, _, third := exportCyclesFixture(t)
	service = NewExportService(&stubExportDayReader{logs: logs}, &stubExportSymptomReader{})
	if _, err := service.OpenDays(cancelled, user, nil, nil, third.AddDate(0, 0, 30), time.UTC); !errors.Is(err, context.Canceled) {
		t.Fatalf("OpenDays() error = %v, want the cancelled request's", err)
	}

	service = NewExportService(&failingPartDayReader{stubExportDayReader{logs: logs}}, &stubExportSymptomReader{})
	if _, err := openExportDays(t, service, user, today).NextJSONEntries(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("NextJSONEntries() error = %v, want the part read's", err)
	}
	if _, err := openExportDays(t, service, user, today).NextCSVRows(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("NextCSVRows() error = %v, want the part read's", err)
	}
}
