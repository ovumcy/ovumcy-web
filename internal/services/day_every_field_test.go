package services

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// What the account hides, the day's fingerprint and the export and import of a
// day name every field by hand. These tests walk models.DailyLog by reflection,
// so a field added to it fails until it is described here and then fails in
// every one of those places that does not name it. The HTTP surface is walked
// the same way in the api package.

type everyStoredDayField struct {
	// value differs from an empty day's.
	value any
	// parent is the model field without which this one is not kept.
	parent string
	// hidden is the wire name under which an account that hides the field is
	// told of it; empty for a field no setting hides.
	hidden string
	// noDifference is why emptying this field alone changes neither the
	// fingerprint nor an export file; checked to still be needed.
	noDifference string
}

func everyStoredDayFields(symptomID uint) map[string]everyStoredDayField {
	reading, minutes := 36.55, 405
	return map[string]everyStoredDayField{
		"IsPeriod":        {value: true},
		"CycleStart":      {value: true, parent: "IsPeriod"},
		"IsUncertain":     {value: true, parent: "IsPeriod"},
		"Flow":            {value: models.FlowHeavy, parent: "IsPeriod"},
		"Mood":            {value: 4},
		"SexActivity":     {value: models.SexActivityProtected, hidden: "sex_activity"},
		"BBT":             {value: &reading, hidden: "bbt"},
		"BBTExcluded":     {value: true, parent: "BBT", hidden: "bbt_excluded"},
		"BBTTimeMinutes":  {value: &minutes, parent: "BBT", hidden: "bbt_time"},
		"BBTSite":         {value: models.BBTSiteOral, parent: "BBT", hidden: "bbt_site"},
		"NewThermometer":  {value: true, parent: "BBT", hidden: "new_thermometer"},
		"CervicalMucus":   {value: models.CervicalMucusEggWhite, hidden: "cervical_mucus", noDifference: "derived from mucus_sensation and mucus_appearance"},
		"MucusSensation":  {value: models.MucusSensationWet, hidden: "mucus_sensation"},
		"MucusAppearance": {value: models.MucusAppearanceStretchy, hidden: "mucus_appearance"},
		"PregnancyTest":   {value: models.PregnancyTestNegative},
		"LHTest":          {value: models.LHTestPositive, hidden: "lh_test"},
		"CycleFactorKeys": {value: []string{models.CycleFactorStress}, hidden: "cycle_factor_keys"},
		"SymptomIDs":      {value: []uint{symptomID}},
		"Notes":           {value: "every field note", hidden: "notes"},
	}
}

var everyStoredDayNonData = map[string]string{
	"ID":                 "row identity",
	"UserID":             "owner of the row",
	"Date":               "the day's key",
	"AutoFilled":         "provenance of an auto-filled period day, never exported",
	"CreatedAt":          "row timestamp",
	"UpdatedAt":          "row timestamp",
	"HasSpottingSymptom": "read-time context, not stored",
	"NoteLeftOut":        "read-time context, not stored",
}

func walkEveryStoredDayField(t *testing.T, fields map[string]everyStoredDayField) []string {
	t.Helper()
	model := reflect.TypeOf(models.DailyLog{})
	var names []string
	for index := range model.NumField() {
		name := model.Field(index).Name
		_, data := fields[name]
		_, other := everyStoredDayNonData[name]
		switch {
		case data == other:
			t.Fatalf("DailyLog.%s must stand in exactly one of everyStoredDayFields and everyStoredDayNonData", name)
		case data:
			names = append(names, name)
		}
	}
	if len(names) != len(fields) || model.NumField() != len(fields)+len(everyStoredDayNonData) {
		t.Fatalf("a table names a field DailyLog does not have")
	}
	return names
}

func fullStoredDay(fields map[string]everyStoredDayField) models.DailyLog {
	row := models.DailyLog{ID: 1, UserID: 1, Date: time.Date(2026, time.February, 3, 0, 0, 0, 0, time.UTC)}
	for name, field := range fields {
		reflect.ValueOf(&row).Elem().FieldByName(name).Set(reflect.ValueOf(field.value))
	}
	return row
}

// fullAndEmptied is a full day and the same day with only name emptied. The
// fields that depend on name are empty in both, so that they cannot answer for
// it.
func fullAndEmptied(fields map[string]everyStoredDayField, name string) (models.DailyLog, models.DailyLog) {
	full := fullStoredDay(fields)
	for child, field := range fields {
		if field.parent == name {
			reflect.ValueOf(&full).Elem().FieldByName(child).SetZero()
		}
	}
	emptied := full
	reflect.ValueOf(&emptied).Elem().FieldByName(name).SetZero()
	return full, emptied
}

// TestEveryDayFieldIsCoveredByTheRules is the rules group: what a form leaves
// out and a delete takes along, and the day's fingerprint.
func TestEveryDayFieldIsCoveredByTheRules(t *testing.T) {
	fields := everyStoredDayFields(1)
	hiding := &models.User{HideSexChip: true, HideCycleFactors: true, HideNotesField: true}
	now := time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
	unshown := unshownDayValues(hiding, fullStoredDay(fields))
	var hideable []string
	for _, name := range walkEveryStoredDayField(t, fields) {
		field := fields[name]
		if field.hidden != "" {
			hideable = append(hideable, field.hidden)
			if !slices.Contains(unshown, field.hidden) {
				t.Errorf("rules: %s (%s): not named among the values a hiding account does not see", name, field.hidden)
			}
			grouped := false
			for _, group := range hiddenDayKinds {
				grouped = grouped || slices.Contains(group.fields, field.hidden)
			}
			if !grouped {
				t.Errorf("rules: %s (%s): in no kind a delete names", name, field.hidden)
			}
		}

		full, emptied := fullAndEmptied(fields, name)
		shown := func(row models.DailyLog) string {
			return DayShownFor(&models.User{}, []models.DailyLog{row}, row, row.Date, now, time.UTC).Content
		}
		if same := shown(full) == shown(emptied); same != (field.noDifference != "") {
			t.Errorf("rules: %s: fingerprint unchanged without it = %v, exemption %q", name, same, field.noDifference)
		}
	}
	for _, name := range unshown {
		if !slices.Contains(hideable, name) {
			t.Errorf("rules: %s is hidden by the account but the table calls no field hideable under that name", name)
		}
	}
}

// oneDayExport reads one day and one symptom, whatever is asked.
type oneDayExport struct{ row models.DailyLog }

func (export oneDayExport) FetchAllLogsForUser(context.Context, uint) ([]models.DailyLog, error) {
	return []models.DailyLog{export.row}, nil
}

func (export oneDayExport) FetchLogsForOptionalRange(context.Context, uint, *time.Time, *time.Time, *time.Location) ([]models.DailyLog, error) {
	return []models.DailyLog{export.row}, nil
}

func (export oneDayExport) FetchSymptoms(context.Context, uint) ([]models.SymptomType, error) {
	return []models.SymptomType{{ID: 1, UserID: 1, Name: "Cramps"}}, nil
}

// TestEveryDayFieldIsInBothExportFiles is the export half of the output group.
func TestEveryDayFieldIsInBothExportFiles(t *testing.T) {
	fields := everyStoredDayFields(1)
	ctx := context.Background()
	files := func(row models.DailyLog) (string, string) {
		service := NewExportService(oneDayExport{row}, oneDayExport{row})
		entries, err := service.BuildJSONEntries(ctx, 1, nil, nil, time.UTC)
		if err != nil {
			t.Fatalf("json export: %v", err)
		}
		encoded, err := json.Marshal(entries)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		rows, err := service.BuildCSVRows(ctx, 1, nil, nil, time.UTC)
		if err != nil {
			t.Fatalf("csv export: %v", err)
		}
		return string(encoded), fmt.Sprintf("%q", rows[0].Columns())
	}
	for _, name := range walkEveryStoredDayField(t, fields) {
		full, emptied := fullAndEmptied(fields, name)
		fullJSON, fullCSV := files(full)
		emptiedJSON, emptiedCSV := files(emptied)
		exempt := fields[name].noDifference
		if same := fullJSON == emptiedJSON; same != (exempt != "") {
			t.Errorf("output: %s: JSON export unchanged without it = %v, exemption %q", name, same, exempt)
		}
		if same := fullCSV == emptiedCSV; same != (exempt != "") {
			t.Errorf("output: %s: CSV export unchanged without it = %v, exemption %q", name, same, exempt)
		}
	}
}

// TestEveryDayFieldIsRestoredByImport is the import half of the output group.
func TestEveryDayFieldIsRestoredByImport(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	symptomService := NewSymptomService(db.NewRepositories(database).Symptoms)
	ctx := context.Background()
	source := createDayServiceTestUser(t, database, "every-field-src@example.com")
	target := createDayServiceTestUser(t, database, "every-field-dst@example.com")
	if _, err := symptomService.CreateSymptomForUser(ctx, source.ID, "Every field", "", ""); err != nil {
		t.Fatalf("create symptom: %v", err)
	}
	fields := everyStoredDayFields(symptomIDByName(t, symptomService, source.ID, "Every field"))
	names := walkEveryStoredDayField(t, fields)

	row := fullStoredDay(fields)
	row.ID, row.UserID = 0, source.ID
	if err := database.Create(&row).Error; err != nil {
		t.Fatalf("create source day: %v", err)
	}
	entries, err := NewExportService(dayService, symptomService).BuildJSONEntries(ctx, source.ID, nil, nil, time.UTC)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	raw, err := json.Marshal(importPayload{Entries: entries})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	importService := newImportServiceIntegration(t, database, symptomService)
	if _, err := importService.ImportJSON(ownerCtx(target.ID), target.ID, raw, time.UTC); err != nil {
		t.Fatalf("import: %v", err)
	}
	var restored models.DailyLog
	if err := database.Where("user_id = ?", target.ID).First(&restored).Error; err != nil {
		t.Fatalf("read restored day: %v", err)
	}

	want := fullStoredDay(fields)
	want.SymptomIDs = []uint{symptomIDByName(t, symptomService, target.ID, "Every field")}
	for _, name := range names {
		got := reflect.Indirect(reflect.ValueOf(restored).FieldByName(name))
		expected := reflect.Indirect(reflect.ValueOf(want).FieldByName(name))
		if !got.IsValid() || !reflect.DeepEqual(got.Interface(), expected.Interface()) {
			t.Errorf("output: %s: import restored %v, want %v", name, got, expected)
		}
	}
}
