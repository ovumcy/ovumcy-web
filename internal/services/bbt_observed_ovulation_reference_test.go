package services

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// bbtObservedOvulationVectorsFile is the shared BBT / observed-ovulation
// golden-vector fixture. ovumcy-app vendors it byte-identical and its
// cross-repo contract check fails on any byte difference.
const bbtObservedOvulationVectorsFile = "bbt-observed-ovulation-vectors.json"

type bbtObservedOvulationVectorDay struct {
	Date            string   `json:"date"`
	BBT             *float64 `json:"bbt"`
	CervicalMucus   string   `json:"cervicalMucus"`
	CycleFactorKeys []string `json:"cycleFactorKeys"`
}

type bbtObservedOvulationVectorCase struct {
	Name                          string                          `json:"name"`
	CycleStartDate                string                          `json:"cycleStartDate"`
	CycleEndDate                  string                          `json:"cycleEndDate"`
	Days                          []bbtObservedOvulationVectorDay `json:"days"`
	ExpectedObservedOvulationDate *string                         `json:"expectedObservedOvulationDate"`
}

type bbtObservedOvulationVectors struct {
	SchemaVersion int                              `json:"schemaVersion"`
	Cases         []bbtObservedOvulationVectorCase `json:"cases"`
}

func TestBBTObservedOvulation_GoldenVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", bbtObservedOvulationVectorsFile))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var vectors bbtObservedOvulationVectors
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if vectors.SchemaVersion != 1 {
		t.Fatalf("schemaVersion = %d, want 1", vectors.SchemaVersion)
	}
	if len(vectors.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}

	parse := func(t *testing.T, value string) time.Time {
		t.Helper()
		day, err := time.ParseInLocation("2006-01-02", value, time.UTC)
		if err != nil {
			t.Fatalf("parse date %q: %v", value, err)
		}
		return day
	}

	for _, vector := range vectors.Cases {
		t.Run(vector.Name, func(t *testing.T) {
			logs := make([]models.DailyLog, 0, len(vector.Days))
			for _, day := range vector.Days {
				mucus := day.CervicalMucus
				if mucus == "" {
					mucus = models.CervicalMucusNone
				}
				factors := day.CycleFactorKeys
				if factors == nil {
					factors = []string{}
				}
				logs = append(logs, models.DailyLog{
					Date:            parse(t, day.Date),
					BBT:             day.BBT,
					CervicalMucus:   mucus,
					CycleFactorKeys: factors,
				})
			}

			got := inferObservedOvulationDate(logs, parse(t, vector.CycleStartDate), parse(t, vector.CycleEndDate), time.UTC)

			if vector.ExpectedObservedOvulationDate == nil {
				if !got.IsZero() {
					t.Fatalf("observed ovulation = %s, want none", got.Format("2006-01-02"))
				}
				return
			}
			if got.IsZero() {
				t.Fatalf("observed ovulation = none, want %s", *vector.ExpectedObservedOvulationDate)
			}
			if gotKey := got.Format("2006-01-02"); gotKey != *vector.ExpectedObservedOvulationDate {
				t.Fatalf("observed ovulation = %s, want %s", gotKey, *vector.ExpectedObservedOvulationDate)
			}
		})
	}
}
