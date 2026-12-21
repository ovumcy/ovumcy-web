package services

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestImportRoundTripKeepsEveryMedicalField exports days carrying every
// medical field, restores them into a second account and exports again: the
// two files are byte-identical, the stored rows match field by field (symptoms
// by name), and nothing counts as adjusted.
func TestImportRoundTripKeepsEveryMedicalField(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	exportService := NewExportService(dayService, symptomService)
	ctx := context.Background()

	source := createDayServiceTestUser(t, database, "roundtrip-medical-src@example.com")
	if _, err := symptomService.CreateSymptomForUser(ctx, source.ID, "Kopfweh – links", "", ""); err != nil {
		t.Fatalf("create custom symptom: %v", err)
	}
	cramps := symptomIDByName(t, symptomService, source.ID, "Cramps")
	custom := symptomIDByName(t, symptomService, source.ID, "Kopfweh – links")
	minute := func(v int) *int { return &v }
	reading := func(v float64) *float64 { return &v }
	day := func(n int) time.Time { return time.Date(2026, time.February, n, 0, 0, 0, 0, time.UTC) }

	logs := []models.DailyLog{
		{UserID: source.ID, Date: day(1), IsPeriod: true, CycleStart: true, IsUncertain: true, Flow: models.FlowSpotting,
			BBT: reading(36.5056), BBTExcluded: true, BBTTimeMinutes: minute(405), BBTSite: models.BBTSiteVaginal, NewThermometer: true,
			Mood: 1, SexActivity: models.SexActivityUnprotected, CycleFactorKeys: []string{models.CycleFactorIllness, models.CycleFactorAlcohol},
			SymptomIDs: []uint{cramps, custom}, Notes: "Zeile 1\nZeile 2 — ünïcödé"},
		{UserID: source.ID, Date: day(14), Flow: models.FlowNone, BBT: reading(35.0), BBTTimeMinutes: minute(0), BBTSite: models.BBTSiteRectal,
			MucusSensation: models.MucusSensationWet, MucusAppearance: models.MucusAppearanceStretchy, CervicalMucus: models.CervicalMucusEggWhite,
			LHTest: models.LHTestPositive, Mood: 5, SexActivity: models.SexActivityProtected, CycleFactorKeys: []string{}},
		{UserID: source.ID, Date: day(15), Flow: models.FlowNone, BBT: reading(43.0), BBTTimeMinutes: minute(1439), BBTSite: models.BBTSiteAxillary,
			MucusSensation: models.MucusSensationMoist, MucusAppearance: models.MucusAppearanceCreamy, CervicalMucus: models.CervicalMucusCreamy,
			LHTest: models.LHTestNegative, PregnancyTest: models.PregnancyTestNegative, CycleFactorKeys: []string{}},
		{UserID: source.ID, Date: day(27), Flow: models.FlowNone, BBT: reading(37.05), BBTSite: models.BBTSiteOral,
			PregnancyTest: models.PregnancyTestPositive, CycleFactorKeys: []string{models.CycleFactorStress}},
	}
	if err := database.Create(&logs).Error; err != nil {
		t.Fatalf("create source logs: %v", err)
	}

	exported, err := exportService.BuildJSONEntries(ctx, source.ID, nil, nil, time.UTC)
	if err != nil {
		t.Fatalf("export source: %v", err)
	}
	raw, err := json.Marshal(importPayload{Entries: exported})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	target := createDayServiceTestUser(t, database, "roundtrip-medical-dst@example.com")
	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(target.ID), target.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != len(logs) || result.Adjusted != 0 || result.Skipped != 0 || result.Rejected != 0 {
		t.Fatalf("result = %+v, want added=%d and nothing adjusted, skipped or rejected", result, len(logs))
	}

	reexported, err := exportService.BuildJSONEntries(ctx, target.ID, nil, nil, time.UTC)
	if err != nil {
		t.Fatalf("export target: %v", err)
	}
	rawAgain, err := json.Marshal(importPayload{Entries: reexported})
	if err != nil {
		t.Fatalf("marshal again: %v", err)
	}
	if !bytes.Equal(raw, rawAgain) {
		t.Errorf("export bytes differ after round trip:\n src=%s\n dst=%s", raw, rawAgain)
	}

	var sourceRows, targetRows []models.DailyLog
	if err := database.Where("user_id = ?", source.ID).Order("date").Find(&sourceRows).Error; err != nil {
		t.Fatalf("load source rows: %v", err)
	}
	if err := database.Where("user_id = ?", target.ID).Order("date").Find(&targetRows).Error; err != nil {
		t.Fatalf("load target rows: %v", err)
	}
	if len(sourceRows) != len(targetRows) {
		t.Fatalf("row count %d vs %d", len(sourceRows), len(targetRows))
	}
	symptomNames := func(userID uint, ids []uint) []string {
		catalog, err := symptomService.FetchSymptoms(ctx, userID)
		if err != nil {
			t.Fatalf("fetch symptoms: %v", err)
		}
		byID := make(map[uint]string, len(catalog))
		for _, symptom := range catalog {
			byID[symptom.ID] = symptom.Name
		}
		names := make([]string, 0, len(ids))
		for _, id := range ids {
			names = append(names, byID[id])
		}
		sort.Strings(names)
		return names
	}
	for i := range sourceRows {
		want, got := sourceRows[i], targetRows[i]
		wantNames, gotNames := symptomNames(source.ID, want.SymptomIDs), symptomNames(target.ID, got.SymptomIDs)
		want.ID, got.ID, want.UserID, got.UserID = 0, 0, 0, 0
		want.CreatedAt, got.CreatedAt, want.UpdatedAt, got.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		want.SymptomIDs, got.SymptomIDs = nil, nil
		want.AutoFilled, got.AutoFilled = nil, nil
		wantJSON, _ := json.Marshal(want)
		gotJSON, _ := json.Marshal(got)
		if !bytes.Equal(wantJSON, gotJSON) {
			t.Errorf("row %d differs:\n src=%s\n dst=%s", i, wantJSON, gotJSON)
		}
		if len(wantNames) != len(gotNames) {
			t.Errorf("row %d symptoms differ: %v vs %v", i, wantNames, gotNames)
			continue
		}
		for j := range wantNames {
			if wantNames[j] != gotNames[j] {
				t.Errorf("row %d symptoms differ: %v vs %v", i, wantNames, gotNames)
				break
			}
		}
	}
}
