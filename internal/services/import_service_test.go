package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

func newImportServiceIntegration(t *testing.T, database *gorm.DB, symptomService *SymptomService) *ImportService {
	t.Helper()
	repositories := db.NewRepositories(database)
	dailyLogs := repositories.DailyLogs
	txRunner := func(ctx context.Context, fn func(DayLogRepository) error) error {
		return dailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error {
			return fn(tx)
		})
	}
	service := NewImportService(dailyLogs, repositories.Users, symptomService, txRunner)
	service.BindSymptomsInTx(func(tx DayLogRepository) ImportSymptomReconciler {
		return symptomService.OnCheckedTransaction(tx.(*db.DailyLogRepository).SymptomRepository())
	})
	return service
}

// symptomIDByName seeds the built-in catalog and returns the owner-scoped ID of
// the symptom whose name matches (built-in or custom).
func symptomIDByName(t *testing.T, symptomService *SymptomService, userID uint, name string) uint {
	t.Helper()
	catalog, err := symptomService.FetchSymptoms(context.Background(), userID)
	if err != nil {
		t.Fatalf("FetchSymptoms: %v", err)
	}
	target := normalizeSymptomNameKey(name)
	for _, symptom := range catalog {
		if normalizeSymptomNameKey(symptom.Name) == target {
			return symptom.ID
		}
	}
	t.Fatalf("symptom %q not found in catalog", name)
	return 0
}

// TestImportServiceRoundTripPreservesEntries is the core fidelity guarantee:
// exporting an owner's data, importing it into a fresh account, and exporting
// that account must yield an identical entry set. This exercises the reverse
// symptom mapping end to end — built-in flags (incl. the mood→"Mood swings"
// alias and the swelling flag) and custom-symptom find-or-create — against a
// real database.
func TestImportServiceRoundTripPreservesEntries(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	exportService := NewExportService(dayService, symptomService)

	source := createDayServiceTestUser(t, database, "import-roundtrip-source@example.com")

	// Custom symptom + a few built-ins, referenced by real owner-scoped IDs.
	if _, err := symptomService.CreateSymptomForUser(context.Background(), source.ID, "My custom", "", ""); err != nil {
		t.Fatalf("create custom symptom: %v", err)
	}
	crampsID := symptomIDByName(t, symptomService, source.ID, "Cramps")
	moodSwingsID := symptomIDByName(t, symptomService, source.ID, "Mood swings")
	swellingID := symptomIDByName(t, symptomService, source.ID, "Swelling")
	customID := symptomIDByName(t, symptomService, source.ID, "My custom")

	logs := []models.DailyLog{
		{
			UserID: source.ID, Date: time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC),
			IsPeriod: true, CycleStart: true, IsUncertain: true, Flow: models.FlowHeavy, Mood: 3,
			SexActivity: models.SexActivityProtected, BBT: new(36.7), CervicalMucus: models.CervicalMucusCreamy,
			PregnancyTest: models.PregnancyTestNegative, CycleFactorKeys: []string{models.CycleFactorStress, models.CycleFactorTravel},
			SymptomIDs: []uint{crampsID, moodSwingsID, customID}, Notes: "heavy day",
		},
		{
			UserID: source.ID, Date: time.Date(2026, time.March, 5, 0, 0, 0, 0, time.UTC),
			Mood: 5, BBT: new(36.9), PregnancyTest: models.PregnancyTestPositive,
			SymptomIDs: []uint{swellingID}, CycleFactorKeys: []string{},
		},
	}
	if err := database.Create(&logs).Error; err != nil {
		t.Fatalf("create source logs: %v", err)
	}

	sourceEntries, err := exportService.BuildJSONEntries(context.Background(), source.ID, nil, nil, time.UTC)
	if err != nil {
		t.Fatalf("export source: %v", err)
	}
	raw, err := json.Marshal(importPayload{Entries: sourceEntries})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	target := createDayServiceTestUser(t, database, "import-roundtrip-target@example.com")
	importService := newImportServiceIntegration(t, database, symptomService)

	result, err := importService.ImportJSON(ownerCtx(target.ID), target.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 2 || result.Skipped != 0 || result.Rejected != 0 || result.Adjusted != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}

	targetEntries, err := exportService.BuildJSONEntries(context.Background(), target.ID, nil, nil, time.UTC)
	if err != nil {
		t.Fatalf("export target: %v", err)
	}
	if !reflect.DeepEqual(sourceEntries, targetEntries) {
		t.Fatalf("round-trip mismatch:\n source=%+v\n target=%+v", sourceEntries, targetEntries)
	}
}

// TestImportServiceSkipsExistingDays proves the additive contract: a day that
// already exists is never overwritten, and its stored data is left intact.
func TestImportServiceSkipsExistingDays(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)

	user := createDayServiceTestUser(t, database, "import-skip@example.com")
	existing := models.DailyLog{
		UserID: user.ID, Date: time.Date(2026, time.April, 10, 0, 0, 0, 0, time.UTC),
		IsPeriod: true, Flow: models.FlowLight, Notes: "original", CycleFactorKeys: []string{},
	}
	if err := database.Create(&existing).Error; err != nil {
		t.Fatalf("create existing: %v", err)
	}

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-04-10", Period: true, Flow: models.FlowHeavy, Notes: "incoming", CycleFactors: []string{}},
		{Date: "2026-04-11", Period: false, Notes: "new day", CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 1 || result.Skipped != 1 || result.Rejected != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}

	stored, err := dayService.FetchLogByDate(context.Background(), user.ID, time.Date(2026, time.April, 10, 0, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatalf("reload existing: %v", err)
	}
	if stored.Notes != "original" || stored.Flow != models.FlowLight {
		t.Fatalf("existing day was overwritten: %+v", stored)
	}
}

// A file without a list of symptoms whose days all exist already imports
// nothing, so it must not leave the names of those days behind in the owner's
// catalogue either. Listed symptoms are another matter:
// TestARestoreCreatesListedSymptomsBesideDaysItSkips.
func TestImportServiceCreatesNoCustomSymptomsForDaysItSkips(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)

	user := createDayServiceTestUser(t, database, "import-skip-symptoms@example.com")
	existing := models.DailyLog{
		UserID: user.ID, Date: time.Date(2026, time.April, 10, 0, 0, 0, 0, time.UTC),
		Notes: "original", CycleFactorKeys: []string{},
	}
	if err := database.Create(&existing).Error; err != nil {
		t.Fatalf("create existing: %v", err)
	}

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-04-10", OtherSymptoms: []string{"Ghost ache"}, CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 0 || result.Skipped != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}

	catalog, err := symptomService.FetchSymptoms(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("FetchSymptoms: %v", err)
	}
	for _, symptom := range catalog {
		if !symptom.IsBuiltin {
			t.Fatalf("a skipped day left custom symptom %q in the catalogue", symptom.Name)
		}
	}
}

// TestImportServiceDropsCycleStartOnNonPeriodDay ensures a crafted file cannot
// persist an inconsistent anchor (cycle_start without a period day).
func TestImportServiceDropsCycleStartOnNonPeriodDay(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-cyclestart@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-05-02", Period: false, CycleStart: true, IsUncertain: true, CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	if _, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC); err != nil {
		t.Fatalf("import: %v", err)
	}

	stored, err := dayService.FetchLogByDate(context.Background(), user.ID, time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if stored.ID == 0 {
		t.Fatalf("imported day not found")
	}
	if stored.CycleStart || stored.IsUncertain {
		t.Fatalf("cycle_start/is_uncertain leaked onto a non-period day: %+v", stored)
	}
}

// TestImportServiceRejectsDuplicateDatesWithinFile counts a repeated calendar
// day in the same file as rejected rather than letting it collide on write.
func TestImportServiceRejectsDuplicateDatesWithinFile(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-dup@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-06-01", Period: true, Flow: models.FlowMedium, CycleFactors: []string{}},
		{Date: "2026-06-01", Period: true, Flow: models.FlowHeavy, CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 1 || result.Rejected != 1 {
		t.Fatalf("expected 1 added / 1 rejected, got %+v", result)
	}
}

// TestImportServiceKeepsADateTheRequestZoneNeverHad: a backup gives back every
// day it holds. Pacific/Apia crossed the date line and never had 2011-12-30; a
// day saved under that date is restored as the 30th, never onto the 29th, and
// so is the onboarding start. A date no calendar has is still refused, and the
// other rows import beside it.
func TestImportServiceKeepsADateTheRequestZoneNeverHad(t *testing.T) {
	apia, err := time.LoadLocation("Pacific/Apia")
	if err != nil {
		t.Fatalf("load Pacific/Apia: %v", err)
	}

	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-nonexistent-day@example.com")

	raw, _ := json.Marshal(map[string]any{
		"last_period_start": "2011-12-30",
		"entries": []ExportJSONEntry{
			{Date: "2011-12-30", Period: true, Flow: models.FlowMedium, CycleFactors: []string{}},
			{Date: "2011-12-28", Period: true, Flow: models.FlowMedium, CycleFactors: []string{}},
			{Date: "2012-02-30", Period: true, Flow: models.FlowMedium, CycleFactors: []string{}},
		},
	})

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, apia)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result != (ImportResult{Added: 2, Rejected: 1}) {
		t.Fatalf("expected 2 added / 1 rejected, got %+v", result)
	}

	var stored []models.DailyLog
	if err := database.Where("user_id = ?", user.ID).Order("date").Find(&stored).Error; err != nil {
		t.Fatalf("load days: %v", err)
	}
	if len(stored) != 2 || CalendarDayKey(stored[0].Date) != "2011-12-28" || CalendarDayKey(stored[1].Date) != "2011-12-30" {
		t.Fatalf("stored %+v, want 2011-12-28 and 2011-12-30 under their own dates", stored)
	}
	restored, err := repositories.Users.LoadSettingsByID(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if restored.LastPeriodStart == nil || CalendarDayKey(*restored.LastPeriodStart) != "2011-12-30" {
		t.Fatalf("last_period_start = %v, want 2011-12-30", restored.LastPeriodStart)
	}
}

// The bound on future days is still the owner's own today: the same instant is
// one date in Pacific/Apia (UTC+14 in January 2012) and the one before in UTC.
func TestImportServiceHoldsFutureDaysToTheOwnersToday(t *testing.T) {
	apia, err := time.LoadLocation("Pacific/Apia")
	if err != nil {
		t.Fatalf("load Pacific/Apia: %v", err)
	}
	now := time.Date(2012, time.January, 10, 12, 0, 0, 0, time.UTC) // the 11th in Apia
	lastAllowed := time.Date(2012, time.January, 11+manualCycleStartFutureDays, 0, 0, 0, 0, time.UTC)

	for _, testCase := range []struct {
		name     string
		location *time.Location
		day      time.Time
		want     error
	}{
		{"the last allowed day in Apia", apia, lastAllowed, nil},
		{"a day past it in Apia", apia, lastAllowed.AddDate(0, 0, 1), ErrImportFutureObservation},
		{"the same last day in UTC", time.UTC, lastAllowed, ErrImportFutureObservation},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			raw, _ := json.Marshal(importPayload{Entries: []ExportJSONEntry{
				{Date: CalendarDayKey(testCase.day), Period: true, Flow: models.FlowMedium, CycleFactors: []string{}},
			}})
			_, err := NewImportService(&importStubLogs{}, importStubUsers{}, &importStubReconciler{}, nil).importAt(context.Background(), 1, raw, now, testCase.location)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("import error = %v, want %v", err, testCase.want)
			}
		})
	}
}

func TestImportServiceRejectsMalformedPayload(t *testing.T) {
	importService := NewImportService(nil, nil, nil, nil)
	if _, err := importService.ImportJSON(context.Background(), 1, []byte("{not json"), time.UTC); err != ErrImportMalformed {
		t.Fatalf("expected ErrImportMalformed, got %v", err)
	}
}

func TestImportServiceRejectsTooLargePayload(t *testing.T) {
	entries := make([]ExportJSONEntry, MaxImportEntries+1)
	for i := range entries {
		entries[i] = ExportJSONEntry{Date: "2026-01-01", CycleFactors: []string{}}
	}
	raw, _ := json.Marshal(importPayload{Entries: entries})

	importService := NewImportService(nil, nil, nil, nil)
	if _, err := importService.ImportJSON(context.Background(), 1, raw, time.UTC); err != ErrImportTooLarge {
		t.Fatalf("expected ErrImportTooLarge, got %v", err)
	}
}

// TestImportServiceRefusesOversizedPayloadBeforeMaterialisingInvalidEntries
// proves the entry-count refusal fires before any entry is decoded into
// ExportJSONEntry: every entry here has a field of the wrong JSON type
// ("date" is a number, not a string), so a per-entry typed decode would fail
// with ErrImportMalformed for each one. If ImportJSON still answers
// ErrImportTooLarge, the count was checked against the raw top-level split,
// not against a result that required decoding — decoding never ran, because
// decoding this payload can only fail. Induced-red: moving the count check
// back to after the per-entry decode loop (the pre-fix order) turns this red
// with ErrImportMalformed instead.
func TestImportServiceRefusesOversizedPayloadBeforeMaterialisingInvalidEntries(t *testing.T) {
	rawEntry := `{"date":12345}`
	entries := make([]string, MaxImportEntries+1)
	for i := range entries {
		entries[i] = rawEntry
	}
	raw := []byte(`{"entries":[` + strings.Join(entries, ",") + `]}`)

	importService := NewImportService(nil, nil, nil, nil)
	if _, err := importService.ImportJSON(context.Background(), 1, raw, time.UTC); err != ErrImportTooLarge {
		t.Fatalf("expected ErrImportTooLarge, got %v", err)
	}
}

// TestImportServiceStillRejectsMalformedEntryTypeUnderTheCap is the
// companion to the oversized case above: the same wrong-typed "date" field,
// but at a count within MaxImportEntries, must still fail as malformed —
// proving the count-first check did not loosen validation for payloads that
// pass the cap.
func TestImportServiceStillRejectsMalformedEntryTypeUnderTheCap(t *testing.T) {
	raw := []byte(`{"entries":[{"date":12345}]}`)

	importService := NewImportService(nil, nil, nil, nil)
	if _, err := importService.ImportJSON(context.Background(), 1, raw, time.UTC); err != ErrImportMalformed {
		t.Fatalf("expected ErrImportMalformed, got %v", err)
	}
}

// TestImportServiceBatchInsertsManyUniqueDays exercises the batched write path at
// the payload cap with DISTINCT calendar days (the cap test above uses duplicate
// dates, which never reach the writer). All MaxImportEntries days must import in
// one transaction, the persisted count must match exactly, and a second import of
// the identical file must skip every day via the single range read — proving the
// batch path scales without per-day round trips or duplicate inserts.
func TestImportServiceBatchInsertsManyUniqueDays(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-bulk@example.com")

	base := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	entries := make([]ExportJSONEntry, MaxImportEntries)
	for i := range entries {
		entries[i] = ExportJSONEntry{
			Date:         base.AddDate(0, 0, i).Format("2006-01-02"),
			CycleFactors: []string{},
		}
	}
	raw, err := json.Marshal(importPayload{Entries: entries})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	importService := newImportServiceIntegration(t, database, symptomService)

	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != MaxImportEntries || result.Skipped != 0 || result.Rejected != 0 {
		t.Fatalf("first import: expected added=%d skipped=0 rejected=0, got %+v", MaxImportEntries, result)
	}

	var stored int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", user.ID).Count(&stored).Error; err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if stored != int64(MaxImportEntries) {
		t.Fatalf("expected %d persisted rows, got %d", MaxImportEntries, stored)
	}

	reResult, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if reResult.Added != 0 || reResult.Skipped != MaxImportEntries || reResult.Rejected != 0 {
		t.Fatalf("second import: expected added=0 skipped=%d rejected=0, got %+v", MaxImportEntries, reResult)
	}
}

// TestImportServiceHandlesUnorderedDates covers the min-day branch of the
// existing-day range read: when a later entry in the file predates the first
// one, the computed range must still span every planned day so all import.
func TestImportServiceHandlesUnorderedDates(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-unordered@example.com")

	// The second entry predates the first, exercising the minDay update.
	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-06-15", Period: false, CycleFactors: []string{}},
		{Date: "2026-06-10", Period: false, CycleFactors: []string{}},
		{Date: "2026-06-20", Period: false, CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 3 || result.Skipped != 0 || result.Rejected != 0 {
		t.Fatalf("expected all three unordered days imported, got %+v", result)
	}

	var stored int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", user.ID).Count(&stored).Error; err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if stored != 3 {
		t.Fatalf("expected 3 persisted rows, got %d", stored)
	}
}

func customSymptomNames(prefix string, count int) []string {
	names := make([]string, 0, count)
	for i := range count {
		names = append(names, fmt.Sprintf("%s-%04d", prefix, i))
	}
	return names
}

func customSymptomCount(t *testing.T, symptomService *SymptomService, userID uint) int {
	t.Helper()
	catalog, err := symptomService.FetchSymptoms(context.Background(), userID)
	if err != nil {
		t.Fatalf("fetch symptoms: %v", err)
	}
	custom := 0
	for _, symptom := range catalog {
		if !symptom.IsBuiltin {
			custom++
		}
	}
	return custom
}

func storedDayCount(t *testing.T, database *gorm.DB, userID uint) int64 {
	t.Helper()
	var stored int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&stored).Error; err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return stored
}

// TestImportServiceRefusesAFileNeedingMoreCustomSymptomsThanTheCap pins the DoS
// bound and the all-or-nothing contract together: a file naming one new custom
// symptom more than MaxCustomSymptomsPerOwner is refused whole. No day is written
// and the rows created before the refusal are rolled back, so the owner keeps
// the file to restore once the cause is clear, instead of days restored
// without their symptoms that every later restore of the file would skip.
func TestImportServiceRefusesAFileNeedingMoreCustomSymptomsThanTheCap(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-symptom-cap@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-08-01", CycleFactors: []string{}, OtherSymptoms: customSymptomNames("custom", MaxCustomSymptomsPerOwner+1)},
		{Date: "2026-08-02", CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	_, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if !errors.Is(err, ErrImportTooManyCustomSymptoms) {
		t.Fatalf("expected ErrImportTooManyCustomSymptoms, got %v", err)
	}
	if stored := storedDayCount(t, database, user.ID); stored != 0 {
		t.Fatalf("expected no day written by a refused restore, got %d", stored)
	}
	if custom := customSymptomCount(t, symptomService, user.ID); custom != 0 {
		t.Fatalf("expected the refused restore to leave no custom symptom, got %d", custom)
	}
}

// TestImportServiceRestoresEveryAssociationAtTheCap is the other side of the
// bound: one symptom the owner already has and as many new names as fill the
// account restore in full — the existing name is matched, not created again —
// and every day carries exactly the symptoms its record names.
func TestImportServiceRestoresEveryAssociationAtTheCap(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-symptom-at-cap@example.com")

	if err := database.Create(&models.SymptomType{UserID: user.ID, Name: "already-mine", Icon: "x", Color: "#FF0000"}).Error; err != nil {
		t.Fatalf("seed custom symptom: %v", err)
	}
	names := customSymptomNames("custom", MaxCustomSymptomsPerOwner-1)
	half := len(names) / 2
	firstDay := append([]string{"already-mine"}, names[:half]...)
	// A name the symptom rules refuse, sorted after every valid one, is skipped
	// and never counted against the cap.
	refused := "zz-" + strings.Repeat("x", 200)
	secondDay := append(append([]string{}, names[half:]...), refused)
	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-08-01", CycleFactors: []string{}, OtherSymptoms: firstDay},
		{Date: "2026-08-02", CycleFactors: []string{}, OtherSymptoms: secondDay},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 2 {
		t.Fatalf("expected both days restored, got %+v", result)
	}
	if custom := customSymptomCount(t, symptomService, user.ID); custom != MaxCustomSymptomsPerOwner {
		t.Fatalf("expected %d custom symptoms, got %d", MaxCustomSymptomsPerOwner, custom)
	}

	var logs []models.DailyLog
	if err := database.Where("user_id = ?", user.ID).Order("date ASC").Find(&logs).Error; err != nil {
		t.Fatalf("load days: %v", err)
	}
	if len(logs) != 2 || len(logs[0].SymptomIDs) != len(firstDay) || len(logs[1].SymptomIDs) != len(secondDay)-1 {
		t.Fatalf("expected %d and %d symptoms on the two days, got %+v", len(firstDay), len(secondDay)-1, logs)
	}
}

// TestImportServiceCountsADayWhoseCustomSymptomWasRefusedAsAdjusted pins the
// Adjusted contract for the write pass: a day written without the link to a
// custom symptom the rules refuse lost something its record carried.
func TestImportServiceCountsADayWhoseCustomSymptomWasRefusedAsAdjusted(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-symptom-refused-adjusted@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-08-01", CycleFactors: []string{}, OtherSymptoms: []string{"kept-name", strings.Repeat("x", 200)}},
		{Date: "2026-08-02", CycleFactors: []string{}, OtherSymptoms: []string{"kept-name"}},
		{Date: "2026-08-03", CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 3 || result.Adjusted != 1 {
		t.Fatalf("expected 3 days added and exactly the refused-name day adjusted, got %+v", result)
	}
}

// failingSymptomCreator refuses the n-th create with a storage error, the way a
// failed INSERT reaches the restore.
type failingSymptomCreator struct {
	ImportSymptomReconciler
	failOn int
	calls  int
}

func (creator *failingSymptomCreator) CreateSymptomForUser(ctx context.Context, userID uint, name string, icon string, color string) (models.SymptomType, error) {
	creator.calls++
	if creator.calls == creator.failOn {
		return models.SymptomType{}, fmt.Errorf("%w: disk I/O error", ErrCreateSymptomFailed)
	}
	return creator.ImportSymptomReconciler.CreateSymptomForUser(ctx, userID, name, icon, color)
}

// TestImportServiceFailsWholeWhenACustomSymptomCannotBeStored pins that a
// storage failure on one custom symptom fails the restore and rolls it back,
// where it used to be skipped and the day counted as restored without it.
func TestImportServiceFailsWholeWhenACustomSymptomCannotBeStored(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-symptom-store-fail@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-08-01", CycleFactors: []string{}, OtherSymptoms: customSymptomNames("custom", 3)},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	importService.BindSymptomsInTx(func(tx DayLogRepository) ImportSymptomReconciler {
		return &failingSymptomCreator{
			ImportSymptomReconciler: symptomService.OnCheckedTransaction(tx.(*db.DailyLogRepository).SymptomRepository()),
			failOn:                  2,
		}
	})
	_, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if !errors.Is(err, ErrImportWriteFailed) {
		t.Fatalf("expected ErrImportWriteFailed, got %v", err)
	}
	if stored := storedDayCount(t, database, user.ID); stored != 0 {
		t.Fatalf("expected no day written by a failed restore, got %d", stored)
	}
	if custom := customSymptomCount(t, symptomService, user.ID); custom != 0 {
		t.Fatalf("expected the failed restore to leave no custom symptom, got %d", custom)
	}
}

// ASVS V15.3.5: a record naming a word outside a field's vocabulary is rejected
// and writes nothing, a later valid record for the same day is not shut out by
// it, and case or surrounding space alone rejects nothing.
func TestASVS_V15_3_5_ImportRejectsOutOfVocabularyWords(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	user := createDayServiceTestUser(t, database, "import-vocabulary@example.com")

	const day = "2026-10-01"
	bad := map[string]ExportJSONEntry{
		"flow":             {Date: day, Period: true, Flow: "zzz"},
		"flow off period":  {Date: day, Flow: "zzz"},
		"sex activity":     {Date: day, SexActivity: "??"},
		"cervical mucus":   {Date: day, CervicalMucus: "??"},
		"mucus sensation":  {Date: day, MucusSense: "??"},
		"mucus appearance": {Date: day, MucusAppear: "??"},
		"pregnancy test":   {Date: day, PregnancyTest: "??"},
		"lh test":          {Date: day, LHTest: "??"},
		"bbt site":         {Date: day, BBT: new(36.6), BBTSite: "ear"},
		"cycle factor":     {Date: day, CycleFactors: []string{"stress", "not_a_factor"}},
	}
	payload := importPayload{}
	for name, entry := range bad {
		if importEntryVocabularyValid(entry) {
			t.Errorf("%s: an unknown word passed", name)
		}
		payload.Entries = append(payload.Entries, entry)
	}
	payload.Entries = append(payload.Entries, ExportJSONEntry{Date: day, Period: true, Flow: " Heavy ", CycleFactors: []string{"Stress", ""}})
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	importService := newImportServiceIntegration(t, database, NewSymptomService(repositories.Symptoms))
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 1 || result.Rejected != len(bad) || result.Adjusted != 0 {
		t.Fatalf("expected 1 added / %d rejected / 0 adjusted, got %+v", len(bad), result)
	}
	stored, err := dayService.FetchLogByDate(context.Background(), user.ID, time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if stored.Flow != models.FlowHeavy || len(stored.CycleFactorKeys) != 1 {
		t.Fatalf("the valid record was not stored as written: flow=%q factors=%v", stored.Flow, stored.CycleFactorKeys)
	}
}

// TestImportServiceSanitizesGarbageValues proves untrusted out-of-range numbers
// are dropped to "not recorded" rather than persisted verbatim or rejecting the
// day: the rest of the record still imports.
func TestImportServiceSanitizesGarbageValues(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-garbage@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{
			Date: "2026-10-01", Period: true, Flow: "light", MoodRating: 999, BBT: new(9999.0),
			CycleFactors: []string{},
		},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 1 || result.Adjusted != 1 {
		t.Fatalf("expected the garbage day to import sanitized and counted adjusted, got %+v", result)
	}

	stored, err := dayService.FetchLogByDate(context.Background(), user.ID, time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if stored.Flow != models.FlowLight || stored.Mood != 0 || stored.BBT != nil {
		t.Fatalf("garbage mood/bbt not sanitized beside a kept flow: flow=%q mood=%d bbt=%v", stored.Flow, stored.Mood, stored.BBT)
	}
}

// TestImportServiceRejectsInvalidDates counts unparseable dates as rejected
// without aborting the valid records around them.
func TestImportServiceRejectsInvalidDates(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-baddate@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-13-45", Period: true, CycleFactors: []string{}},
		{Date: "today", CycleFactors: []string{}},
		{Date: "", CycleFactors: []string{}},
		{Date: "2026-10-05", Period: true, CycleFactors: []string{}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 1 || result.Rejected != 3 {
		t.Fatalf("expected 1 added / 3 rejected, got %+v", result)
	}
}

// TestImportServiceRestoresAHandWrittenMinimalFile pins the documented contract
// for a file converted from another tracker: only `date` is required, the
// envelope's `exported_at` and every other field may be absent, and an unknown
// key is ignored rather than rejecting the day.
func TestImportServiceRestoresAHandWrittenMinimalFile(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-minimal@example.com")

	raw := []byte(`{"entries":[
		{"date":"2026-10-01","period":true,"flow":"medium"},
		{"date":"2026-10-15","bbt":36.7,"source":"converted"}
	]}`)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 2 || result.Skipped != 0 || result.Rejected != 0 {
		t.Fatalf("expected 2 added, got %+v", result)
	}

	periodDay, err := dayService.FetchLogByDate(context.Background(), user.ID, time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatalf("reload period day: %v", err)
	}
	if !periodDay.IsPeriod || periodDay.Flow != models.FlowMedium || periodDay.BBT != nil {
		t.Fatalf("period day not restored as written: period=%v flow=%q bbt=%v", periodDay.IsPeriod, periodDay.Flow, periodDay.BBT)
	}

	bbtDay, err := dayService.FetchLogByDate(context.Background(), user.ID, time.Date(2026, time.October, 15, 0, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatalf("reload bbt day: %v", err)
	}
	if bbtDay.IsPeriod || bbtDay.BBT == nil || *bbtDay.BBT != 36.7 {
		t.Fatalf("bbt day not restored as written: period=%v bbt=%v", bbtDay.IsPeriod, bbtDay.BBT)
	}
}

// TestImportServiceForeignJSONImportsNothing accepts a syntactically valid JSON
// document that simply isn't an Ovumcy export: no entries means nothing is
// written, and it is not treated as an error.
func TestImportServiceForeignJSONImportsNothing(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-foreign@example.com")

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, []byte(`{"foo":1,"bar":[1,2,3]}`), time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 0 || result.Skipped != 0 || result.Rejected != 0 {
		t.Fatalf("expected an empty result for foreign JSON, got %+v", result)
	}
}

// TestImportServiceRejectsNonObjectPayload rejects a JSON value of the wrong
// top-level shape (array/string) as malformed before touching the database.
func TestImportServiceRejectsNonObjectPayload(t *testing.T) {
	importService := NewImportService(nil, nil, nil, nil)
	for _, raw := range [][]byte{[]byte(`[1,2,3]`), []byte(`"just a string"`), []byte(`42`)} {
		if _, err := importService.ImportJSON(context.Background(), 1, raw, time.UTC); err != ErrImportMalformed {
			t.Fatalf("expected ErrImportMalformed for %q, got %v", raw, err)
		}
	}
}

// TestImportServiceRejectsMarkupSymptomNames proves a crafted custom-symptom
// name containing markup is dropped (not stored) while the day still imports and
// a clean custom name alongside it is created — no stored-XSS vector via import.
func TestImportServiceRejectsMarkupSymptomNames(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	user := createDayServiceTestUser(t, database, "import-markup@example.com")

	payload := importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-10-10", Period: false, CycleFactors: []string{}, OtherSymptoms: []string{"<script>alert(1)</script>", "Valid Custom"}},
	}}
	raw, _ := json.Marshal(payload)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 1 {
		t.Fatalf("expected the day to import, got %+v", result)
	}

	catalog, err := symptomService.FetchSymptoms(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("fetch symptoms: %v", err)
	}
	sawValid := false
	for _, symptom := range catalog {
		if strings.Contains(symptom.Name, "<") || strings.Contains(symptom.Name, ">") {
			t.Fatalf("markup symptom name was stored: %q", symptom.Name)
		}
		if symptom.Name == "Valid Custom" {
			sawValid = true
		}
	}
	if !sawValid {
		t.Fatalf("expected the clean custom symptom to be created alongside the dropped markup one")
	}
}

// TestImportServiceScopesResolvedSymptomsToImportingOwner pins the owner-isolation
// invariant on the restore path (household self-hosting hosts multiple independent
// owners). When owner A imports a day whose other_symptoms name collides with a
// custom symptom already owned by owner B, the resolved SymptomIDs must reference
// A's own row — never B's id — and B's catalog and logs must be untouched.
func TestImportServiceScopesResolvedSymptomsToImportingOwner(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)

	ownerB := createDayServiceTestUser(t, database, "import-idor-b@example.com")
	bSymptom, err := symptomService.CreateSymptomForUser(context.Background(), ownerB.ID, "Shared Name", "", "")
	if err != nil {
		t.Fatalf("seed owner B symptom: %v", err)
	}

	ownerA := createDayServiceTestUser(t, database, "import-idor-a@example.com")
	raw, _ := json.Marshal(importPayload{Entries: []ExportJSONEntry{
		{Date: "2026-06-15", Period: false, CycleFactors: []string{}, OtherSymptoms: []string{"Shared Name"}},
	}})
	importService := newImportServiceIntegration(t, database, symptomService)
	if _, err := importService.ImportJSON(ownerCtx(ownerA.ID), ownerA.ID, raw, time.UTC); err != nil {
		t.Fatalf("import for owner A: %v", err)
	}

	stored, err := dayService.FetchLogByDate(context.Background(), ownerA.ID, time.Date(2026, time.June, 15, 0, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatalf("reload owner A day: %v", err)
	}
	if len(stored.SymptomIDs) != 1 {
		t.Fatalf("expected exactly one resolved symptom, got %v", stored.SymptomIDs)
	}
	if stored.SymptomIDs[0] == bSymptom.ID {
		t.Fatalf("cross-owner leak: owner A's day references owner B's symptom id %d", bSymptom.ID)
	}

	// The referenced row belongs to A and carries the same name.
	catalogA, err := symptomService.FetchSymptoms(context.Background(), ownerA.ID)
	if err != nil {
		t.Fatalf("fetch owner A catalog: %v", err)
	}
	matched := false
	for _, symptom := range catalogA {
		if symptom.ID != stored.SymptomIDs[0] {
			continue
		}
		if symptom.UserID != ownerA.ID {
			t.Fatalf("resolved symptom %d is owned by %d, not importing owner A (%d)", symptom.ID, symptom.UserID, ownerA.ID)
		}
		if normalizeSymptomNameKey(symptom.Name) != "shared name" {
			t.Fatalf("resolved symptom name mismatch: %q", symptom.Name)
		}
		matched = true
	}
	if !matched {
		t.Fatalf("owner A's day references a symptom absent from A's own catalog")
	}

	// Owner B is untouched: no day logs created for B by A's import.
	logsB, err := dayService.FetchAllLogsForUser(context.Background(), ownerB.ID)
	if err != nil {
		t.Fatalf("load owner B logs: %v", err)
	}
	if len(logsB) != 0 {
		t.Fatalf("owner B gained %d unexpected day logs from owner A's import", len(logsB))
	}

	// And B's CATALOG is untouched: the name collision must not rename, archive, or
	// duplicate B's row. Asserting only B's logs left that half of the invariant
	// unproven — a resolver that "reused" B's row by renaming it, or archived it to
	// free the name, would have passed everything above.
	catalogB, err := symptomService.FetchSymptoms(context.Background(), ownerB.ID)
	if err != nil {
		t.Fatalf("fetch owner B catalog: %v", err)
	}
	sharedRowsForB := 0
	for _, symptom := range catalogB {
		if normalizeSymptomNameKey(symptom.Name) != "shared name" {
			continue
		}
		sharedRowsForB++
		if symptom.ID != bSymptom.ID {
			t.Fatalf("owner A's import added a second %q row (id %d) to owner B's catalog", symptom.Name, symptom.ID)
		}
		if symptom.Name != bSymptom.Name {
			t.Fatalf("owner B's symptom was renamed to %q, want %q", symptom.Name, bSymptom.Name)
		}
	}
	// Exactly one, still live: zero would mean B's row was archived or deleted.
	if sharedRowsForB != 1 {
		t.Fatalf("expected owner B to still own exactly one live %q row, found %d", bSymptom.Name, sharedRowsForB)
	}
}

// TestImportServiceBBTCompatibilityAcrossLegacyAndCurrentPayloads pins the
// public JSON restore contract for the nullable-BBT change: an importer must
// accept every historical and current spelling of "not measured" — an absent
// key, an explicit null, and the legacy numeric 0 sentinel — and store all of
// them as NULL (nil), while a genuine reading imports verbatim. Each case is
// driven from raw JSON bytes so the wire format (not a Go struct) is exercised,
// and each day is re-exported to prove the round-trip semantics: unmeasured
// days omit `bbt` entirely, and a measured day re-emits the same value.
func TestImportServiceBBTCompatibilityAcrossLegacyAndCurrentPayloads(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	symptomService := NewSymptomService(repositories.Symptoms)
	exportService := NewExportService(dayService, symptomService)
	user := createDayServiceTestUser(t, database, "import-bbt-compat@example.com")

	// Raw JSON: legacy sentinel 0, explicit null, absent key, and a real reading.
	raw := []byte(`{"entries":[
		{"date":"2026-07-01","period":false,"bbt":0,"cycle_factors":[]},
		{"date":"2026-07-02","period":false,"bbt":null,"cycle_factors":[]},
		{"date":"2026-07-03","period":false,"cycle_factors":[]},
		{"date":"2026-07-04","period":false,"bbt":36.7,"cycle_factors":[]}
	]}`)

	importService := newImportServiceIntegration(t, database, symptomService)
	result, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 4 || result.Rejected != 0 || result.Adjusted != 0 {
		t.Fatalf("expected 4 added / 0 rejected / 0 adjusted, got %+v", result)
	}

	// Legacy 0, explicit null, and absent all persist as "not measured" (nil).
	for _, day := range []string{"2026-07-01", "2026-07-02", "2026-07-03"} {
		assertStoredBBTNil(t, dayService, user.ID, day)
	}

	// A real reading survives verbatim.
	measured, err := dayService.FetchLogByDate(context.Background(), user.ID, mustParseExportDay(t, "2026-07-04"), time.UTC)
	if err != nil {
		t.Fatalf("reload measured day: %v", err)
	}
	if measured.BBT == nil || *measured.BBT != 36.7 {
		t.Fatalf("expected measured BBT 36.7, got %v", measured.BBT)
	}

	// Round-trip: unmeasured days omit the bbt key entirely; the measured day
	// re-emits its value. Re-exporting proves the stored semantics survive the
	// full export path (pointer + omitempty).
	entries, err := exportService.BuildJSONEntries(context.Background(), user.ID, nil, nil, time.UTC)
	if err != nil {
		t.Fatalf("re-export: %v", err)
	}
	byDate := make(map[string]ExportJSONEntry, len(entries))
	for _, entry := range entries {
		byDate[entry.Date] = entry
	}
	for _, day := range []string{"2026-07-01", "2026-07-02", "2026-07-03"} {
		if got := byDate[day].BBT; got != nil {
			t.Fatalf("expected re-exported %s to omit bbt (nil), got %v", day, *got)
		}
	}
	if got := byDate["2026-07-04"].BBT; got == nil || *got != 36.7 {
		t.Fatalf("expected re-exported measured day bbt 36.7, got %v", got)
	}

	// The serialized JSON of an unmeasured day must carry no "bbt" key at all
	// (omitempty), while the measured day must include it — the wire contract.
	assertExportEntryOmitsBBT(t, byDate["2026-07-01"])
	assertExportEntryHasBBT(t, byDate["2026-07-04"], "36.7")
}

func assertStoredBBTNil(t *testing.T, dayService *DayService, userID uint, day string) {
	t.Helper()
	stored, err := dayService.FetchLogByDate(context.Background(), userID, mustParseExportDay(t, day), time.UTC)
	if err != nil {
		t.Fatalf("reload %s: %v", day, err)
	}
	if stored.BBT != nil {
		t.Fatalf("expected %s BBT to be nil (not measured), got %v", day, *stored.BBT)
	}
}

func assertExportEntryOmitsBBT(t *testing.T, entry ExportJSONEntry) {
	t.Helper()
	marshaled, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal %s entry: %v", entry.Date, err)
	}
	if strings.Contains(string(marshaled), "\"bbt\"") {
		t.Fatalf("expected %s export entry to omit the bbt key, got %s", entry.Date, marshaled)
	}
}

func assertExportEntryHasBBT(t *testing.T, entry ExportJSONEntry, want string) {
	t.Helper()
	marshaled, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal %s entry: %v", entry.Date, err)
	}
	if !strings.Contains(string(marshaled), "\"bbt\":"+want) {
		t.Fatalf("expected %s export entry to include bbt:%s, got %s", entry.Date, want, marshaled)
	}
}

// TestImportServiceRoundsAnImportedBBTOntoTheStoredGrid pins the second writer
// of a stored reading to the same precision as a day save: a restored file may
// carry any decimal expansion, and the shift detector compares readings on the
// ten-thousandths grid every other writer rounds to.
func TestImportServiceRoundsAnImportedBBTOntoTheStoredGrid(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	symptomService := NewSymptomService(db.NewRepositories(database).Symptoms)
	user := createDayServiceTestUser(t, database, "import-bbt-grid@example.com")

	raw := []byte(`{"entries":[{"date":"2026-07-05","period":false,"bbt":36.123456,"cycle_factors":[]}]}`)
	importService := newImportServiceIntegration(t, database, symptomService)
	if _, err := importService.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC); err != nil {
		t.Fatalf("import: %v", err)
	}

	stored, err := dayService.FetchLogByDate(context.Background(), user.ID, mustParseExportDay(t, "2026-07-05"), time.UTC)
	if err != nil {
		t.Fatalf("reload imported day: %v", err)
	}
	if stored.BBT == nil || *stored.BBT != 36.1235 {
		t.Fatalf("expected the imported reading rounded to 36.1235, got %v", stored.BBT)
	}
}
