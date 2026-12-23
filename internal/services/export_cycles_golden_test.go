package services

import (
	"context"
	"encoding/json"
	"flag"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var updateExportCyclesGolden = flag.Bool("update-export-cycles-golden", false, "rewrite testdata/export-cycles-organic.golden.json")

// organicCycleLogs is about four and a half years of a seeded, plausible
// history: irregular cycles, a biphasic temperature with missed days, morning
// times with late weekends, a night-shift stretch across midnight, a new
// thermometer now and then, and peak-type mucus before the shift.
func organicCycleLogs() ([]models.DailyLog, time.Time) {
	random := rand.New(rand.NewPCG(595, 2026))
	day := time.Date(2021, time.March, 1, 0, 0, 0, 0, time.UTC)
	logs := make([]models.DailyLog, 0, 1700)
	for len(logs) < 1600 {
		length := 24 + random.IntN(12)
		bleed := 3 + random.IntN(4)
		ovulation := length - 12 - random.IntN(4)
		nightShift := random.IntN(5) == 0
		for cycleDay := 1; cycleDay <= length; cycleDay++ {
			entry := models.DailyLog{Date: day, IsPeriod: cycleDay <= bleed}
			if random.IntN(100) < 85 {
				value := 36.35 + random.Float64()*0.2
				if cycleDay > ovulation {
					value += 0.35
				}
				minutes := 405 + random.IntN(50) - 25
				switch {
				case nightShift && cycleDay > 8 && cycleDay < 16:
					minutes = (1425 + random.IntN(40)) % minutesPerDay
				case day.Weekday() == time.Saturday || day.Weekday() == time.Sunday:
					minutes += 120 + random.IntN(60)
				}
				entry.BBT = &value
				if random.IntN(10) > 0 {
					entry.BBTTimeMinutes = &minutes
				}
				entry.NewThermometer = random.IntN(150) == 0
			}
			if cycleDay >= ovulation-3 && cycleDay <= ovulation && random.IntN(3) > 0 {
				entry.MucusAppearance = models.MucusAppearanceStretchy
			}
			logs = append(logs, entry)
			day = day.AddDate(0, 0, 1)
		}
	}
	logs = append(logs, models.DailyLog{Date: day, IsPeriod: true})
	random.Shuffle(len(logs), func(i, j int) { logs[i], logs[j] = logs[j], logs[i] })
	return logs, day.AddDate(0, 0, 10)
}

type exportCyclesGolden struct {
	Summaries []ExportCycleSummary   `json:"summaries"`
	Rows      [][3]any               `json:"rows"`
	History   []StatsCycleHistoryRow `json:"history"`
}

// TestExportCyclesOrganicOutputIsGolden pins the cycle export, the rows'
// cycle positions and the stats cycle history with measurement details on
// organic data, as the quadratic walks produced them before WEB-595.
func TestExportCyclesOrganicOutputIsGolden(t *testing.T) {
	logs, today := organicCycleLogs()
	user := &models.User{ID: 42, Role: models.RoleOwner, TrackBBT: true, TrackBBTDetails: true}
	service := NewExportService(&stubExportDayReader{logs: logs}, &stubExportSymptomReader{})

	cycles, err := service.BuildCycles(context.Background(), user, nil, nil, today, time.UTC)
	if err != nil {
		t.Fatalf("BuildCycles() unexpected error: %v", err)
	}
	rows, _ := collectParts(t, openExportDays(t, service, user, today).NextCSVRows)
	got := exportCyclesGolden{Summaries: cycles.Summaries}
	for _, row := range rows {
		got.Rows = append(got.Rows, [3]any{row.Date, row.CycleNumber, row.CycleDay})
	}
	spans := buildCompletedCycleSpans(logs, time.UTC, BoundaryContextFor(user, today))
	got.History = buildStatsCycleHistory(user, CycleStats{}, logs, spans, today, time.UTC).Rows
	if len(got.Summaries) < 50 || len(got.History) < 50 {
		t.Fatalf("expected the organic history to hold over 50 completed cycles, got %d summaries and %d history rows", len(got.Summaries), len(got.History))
	}
	farFromUsual := 0
	for _, row := range got.History {
		farFromUsual += row.FarFromUsualCount
	}
	if farFromUsual == 0 {
		t.Fatal("expected the organic history to note readings far from the usual time")
	}

	encoded, err := json.MarshalIndent(got, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "export-cycles-organic.golden.json")
	if *updateExportCyclesGolden {
		if err := os.WriteFile(path, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var gotRoundTrip, wantRoundTrip exportCyclesGolden
	if err := json.Unmarshal(encoded, &gotRoundTrip); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &wantRoundTrip); err != nil {
		t.Fatal(err)
	}
	// The golden rows were recorded in the shuffled order of organicCycleLogs;
	// the export is in date order.
	slices.SortFunc(wantRoundTrip.Rows, func(a, b [3]any) int {
		return strings.Compare(a[0].(string), b[0].(string))
	})
	gotJSON, _ := json.Marshal(gotRoundTrip)
	wantJSON, _ := json.Marshal(wantRoundTrip)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("organic cycle export drifted from %s", path)
	}
}
