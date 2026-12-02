package api

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// seedExportCyclePeriods logs two-day periods opening cycles on 2026-01-05,
// 2026-02-02 and 2026-03-02, with a note on 2026-02-10.
func seedExportCyclePeriods(t *testing.T, database *gorm.DB, userID uint) {
	t.Helper()
	entries := []models.DailyLog{{UserID: userID, Date: time.Date(2026, time.February, 10, 0, 0, 0, 0, time.UTC), Notes: "mid-cycle"}}
	for _, start := range []time.Time{
		time.Date(2026, time.January, 5, 0, 0, 0, 0, time.UTC),
		time.Date(2026, time.February, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC),
	} {
		for offset := range 2 {
			entries = append(entries, models.DailyLog{UserID: userID, Date: start.AddDate(0, 0, offset), IsPeriod: true, Flow: models.FlowMedium})
		}
	}
	if err := database.Create(&entries).Error; err != nil {
		t.Fatalf("create cycle logs: %v", err)
	}
}

type exportCyclesJSONPayload struct {
	Entries []services.ExportJSONEntry    `json:"entries"`
	Cycles  []services.ExportCycleSummary `json:"cycles"`
}

func decodeExportCyclesJSON(t *testing.T, body io.Reader) (exportCyclesJSONPayload, map[string]json.RawMessage) {
	t.Helper()
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var payload exportCyclesJSONPayload
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("decode keys: %v", err)
	}
	return payload, keys
}

func TestExportJSONPlacesDaysInCyclesAndCarriesSummariesOnlyOnRequest(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "export-cycles@example.com", "StrongPass1", true)
	other := createOnboardingTestUser(t, database, "export-cycles-other@example.com", "StrongPass1", true)
	seedExportCyclePeriods(t, database, user.ID)
	seedExportCyclePeriods(t, database, other.ID)

	plain, keys := decodeExportCyclesJSON(t, exportResponseForTest(t, app, user.Email, "StrongPass1", "/api/v1/exports/json").Body)
	if _, present := keys["cycles"]; present {
		t.Fatal("expected no cycles section without the opt-in")
	}
	for _, entry := range plain.Entries {
		if entry.Date == "2026-02-10" && (entry.CycleNumber != 2 || entry.CycleDay != 9) {
			t.Fatalf("expected 2026-02-10 as cycle 2 day 9, got %+v", entry)
		}
	}

	withCycles, _ := decodeExportCyclesJSON(t, exportResponseForTest(t, app, user.Email, "StrongPass1", "/api/v1/exports/json?cycles=1").Body)
	want := []services.ExportCycleSummary{
		{Cycle: 1, Start: "2026-01-05", Length: 28, Shift: services.CycleHistoryShiftNotAssessable},
		{Cycle: 2, Start: "2026-02-02", Length: 28, Shift: services.CycleHistoryShiftNotAssessable},
	}
	if !slices.Equal(withCycles.Cycles, want) {
		t.Fatalf("expected the owner's two completed cycles\n%+v\ngot\n%+v", want, withCycles.Cycles)
	}
}

func TestExportCSVAppendsCycleNumberAndDay(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "export-cycles-csv@example.com", "StrongPass1", true)
	seedExportCyclePeriods(t, database, user.ID)

	records := readExportCyclesCSV(t, exportResponseForTest(t, app, user.Email, "StrongPass1", "/api/v1/exports/csv?from=2026-01-20&to=2026-02-28"))
	header := records[0]
	if got := header[len(header)-2:]; !slices.Equal(got, []string{"Cycle number", "Cycle day"}) {
		t.Fatalf("expected the cycle columns appended last, got %v", got)
	}
	for _, row := range records[1:] {
		if row[0] == "2026-02-10" && (row[len(row)-2] != "1" || row[len(row)-1] != "9") {
			t.Fatalf("expected the range's first cycle start to number 2026-02-10 as cycle 1 day 9, got %v", row[len(row)-2:])
		}
	}
}

func TestExportCyclesCSVListsTheCompletedCycles(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "export-cycles-file@example.com", "StrongPass1", true)
	seedExportCyclePeriods(t, database, user.ID)

	response := exportResponseForTest(t, app, user.Email, "StrongPass1", "/api/v1/exports/cycles")
	if disposition := response.Header.Get("Content-Disposition"); !strings.Contains(disposition, "filename=ovumcy-cycles-") {
		t.Fatalf("expected a cycles attachment, got %q", disposition)
	}
	records := readExportCyclesCSV(t, response)
	if !slices.Equal(records[0], services.ExportCycleCSVHeaders()) || len(records) != 3 {
		t.Fatalf("expected the header and two cycles, got %v", records)
	}
	if !slices.Equal(records[1], []string{"1", "2026-01-05", "28", "Not assessable", "", "", "0", "", ""}) {
		t.Fatalf("unexpected first cycle row %v", records[1])
	}
}

func TestExportCyclesCSVRefusesAnAnonymousRequest(t *testing.T) {
	t.Parallel()

	app, _ := newOnboardingTestApp(t)
	response := mustAppResponse(t, app, newExportRequestForTest(t, "/api/v1/exports/cycles", ""))
	if response.StatusCode == http.StatusOK {
		t.Fatal("expected an anonymous cycles export to be refused")
	}
}

func TestImportJSONRestoresAFileCarryingTheCycleFields(t *testing.T) {
	t.Parallel()

	ctx := newSettingsSecurityTestContext(t, "import-cycles@example.com")
	body := `{"entries":[` +
		`{"date":"2026-07-01","period":true,"flow":"medium","cycle_number":1,"cycle_day":1},` +
		`{"date":"2026-07-02","period":true,"flow":"light","cycle_number":1,"cycle_day":2}` +
		`],"cycles":[{"cycle":1,"start":"2026-06-03","length":28,"shift":"no_shift","shift_rule":""}]}`

	response, err := ctx.app.Test(newImportRequest(ctx, body, true), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	var result struct {
		Added    int `json:"added"`
		Rejected int `json:"rejected"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with a result, got %d (%v)", response.StatusCode, err)
	}
	if result.Added != 2 || result.Rejected != 0 {
		t.Fatalf("expected both days restored, got %+v", result)
	}
}

func readExportCyclesCSV(t *testing.T, response *http.Response) [][]string {
	t.Helper()
	defer func() { _ = response.Body.Close() }()
	records, err := csv.NewReader(response.Body).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	return records
}
