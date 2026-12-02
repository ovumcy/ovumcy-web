package services

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestParseDayBBTTimeReadsOnlyHHMM(t *testing.T) {
	for _, testCase := range []struct {
		raw     string
		want    int
		none    bool
		refused bool
	}{
		{raw: "", none: true},
		{raw: "  ", none: true},
		{raw: "00:00", want: 0},
		{raw: "06:30", want: 390},
		{raw: " 23:59 ", want: 1439},
		{raw: "24:00", refused: true},
		{raw: "12:60", refused: true},
		{raw: "6:30", refused: true},
		{raw: "06-30", refused: true},
		{raw: "a6:30", refused: true},
		{raw: "06:3b", refused: true},
		{raw: "06:30:00", refused: true},
	} {
		got, err := ParseDayBBTTime(testCase.raw)
		switch {
		case testCase.refused:
			if !errors.Is(err, ErrInvalidDayBBTTime) || got != nil {
				t.Errorf("ParseDayBBTTime(%q) = %v, %v; want refused", testCase.raw, got, err)
			}
		case testCase.none:
			if err != nil || got != nil {
				t.Errorf("ParseDayBBTTime(%q) = %v, %v; want none", testCase.raw, got, err)
			}
		default:
			if err != nil || got == nil || *got != testCase.want {
				t.Errorf("ParseDayBBTTime(%q) = %v, %v; want %d", testCase.raw, got, err, testCase.want)
			}
		}
	}
}

func TestFormatDayBBTTimeSpellsOnlyAMinuteOfTheDay(t *testing.T) {
	for _, testCase := range []struct {
		minutes *int
		want    string
	}{
		{nil, ""},
		{new(0), "00:00"},
		{new(390), "06:30"},
		{new(1439), "23:59"},
		{new(1440), ""},
		{new(-1), ""},
	} {
		if got := FormatDayBBTTime(testCase.minutes); got != testCase.want {
			t.Errorf("FormatDayBBTTime(%v) = %q, want %q", testCase.minutes, got, testCase.want)
		}
	}
}

func TestDayBBTSiteAcceptsTheFourSitesAndNone(t *testing.T) {
	for _, site := range []string{"", "oral", "vaginal", "rectal", "axillary", " Oral "} {
		if !IsValidDayBBTSite(site) {
			t.Errorf("IsValidDayBBTSite(%q) = false", site)
		}
	}
	for _, site := range []string{"ear", "armpit", "forehead"} {
		if IsValidDayBBTSite(site) {
			t.Errorf("IsValidDayBBTSite(%q) = true", site)
		}
		if got := NormalizeDayBBTSite(site); got != models.BBTSiteNone {
			t.Errorf("NormalizeDayBBTSite(%q) = %q, want none", site, got)
		}
	}
}

func TestNormalizeDayEntryInputKeepsTheDetailsOnlyBesideAReading(t *testing.T) {
	details := DayEntryInput{Flow: models.FlowNone, BBTTimeMinutes: new(390), BBTSite: " Rectal ", NewThermometer: true}

	withReading := details
	withReading.BBT = new(36.6)
	got, err := NormalizeDayEntryInput(withReading)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.BBTTimeMinutes == nil || *got.BBTTimeMinutes != 390 || got.BBTSite != models.BBTSiteRectal || !got.NewThermometer {
		t.Fatalf("expected the details beside a reading, got %v %q %v", got.BBTTimeMinutes, got.BBTSite, got.NewThermometer)
	}

	got, err = NormalizeDayEntryInput(details)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.BBTTimeMinutes != nil || got.BBTSite != "" || got.NewThermometer {
		t.Fatalf("expected no details without a reading, got %v %q %v", got.BBTTimeMinutes, got.BBTSite, got.NewThermometer)
	}

	if _, err := NormalizeDayEntryInput(DayEntryInput{Flow: models.FlowNone, BBT: new(36.6), BBTTimeMinutes: new(1440)}); !errors.Is(err, ErrInvalidDayBBTTime) {
		t.Fatalf("expected a minute past the day refused, got %v", err)
	}
	if _, err := NormalizeDayEntryInput(DayEntryInput{Flow: models.FlowNone, BBT: new(36.6), BBTSite: "ear"}); !errors.Is(err, ErrInvalidDayBBTSite) {
		t.Fatalf("expected an unknown site refused, got %v", err)
	}
}

func TestMergePreservedDayEntryInputKeepsTheStoredDetailsAFormDoesNotShow(t *testing.T) {
	existing := models.DailyLog{BBT: new(36.5), BBTTimeMinutes: new(360), BBTSite: models.BBTSiteOral, NewThermometer: true}
	for _, testCase := range []struct {
		name    string
		payload DayEntryInput
	}{
		{"details hidden", DayEntryInput{BBT: new(36.7), BBTSite: models.BBTSiteRectal, PreserveBBTDetails: true}},
		{"temperature hidden", DayEntryInput{PreserveBBT: true, PreserveBBTDetails: true}},
	} {
		got := mergePreservedDayEntryInput(existing, testCase.payload)
		if got.BBTTimeMinutes == nil || *got.BBTTimeMinutes != 360 || got.BBTSite != models.BBTSiteOral || !got.NewThermometer {
			t.Errorf("%s: expected the stored details kept, got %v %q %v", testCase.name, got.BBTTimeMinutes, got.BBTSite, got.NewThermometer)
		}
	}

	shown := mergePreservedDayEntryInput(existing, DayEntryInput{BBT: new(36.7), BBTSite: models.BBTSiteRectal})
	if shown.BBTTimeMinutes != nil || shown.BBTSite != models.BBTSiteRectal || shown.NewThermometer {
		t.Fatalf("expected a form showing the details to write them, got %v %q %v", shown.BBTTimeMinutes, shown.BBTSite, shown.NewThermometer)
	}
}

// A hidden form keeps the stored details, but a stored value no write could
// produce (a minute past the day, an unknown site) is dropped rather than
// carried, so it can never make the owner's next save refuse.
func TestMergePreservedDayEntryInputDropsAStoredDetailNoWriteCouldProduce(t *testing.T) {
	existing := models.DailyLog{BBT: new(36.5), BBTTimeMinutes: new(1440), BBTSite: "ear", NewThermometer: true}
	got := mergePreservedDayEntryInput(existing, DayEntryInput{Flow: models.FlowNone, BBT: new(36.7), PreserveBBTDetails: true})
	if got.BBTTimeMinutes != nil || got.BBTSite != models.BBTSiteNone || !got.NewThermometer {
		t.Fatalf("expected the malformed stored details dropped and the marker kept, got %v %q %v", got.BBTTimeMinutes, got.BBTSite, got.NewThermometer)
	}
	got.PreserveBBTDetails = false
	if _, err := NormalizeDayEntryInput(got); err != nil {
		t.Fatalf("the kept details must pass validation: %v", err)
	}
}

func TestMergeDayEntryPatchKeepsTheDetailsItDoesNotName(t *testing.T) {
	existing := models.DailyLog{BBT: new(36.5), BBTTimeMinutes: new(360), BBTSite: models.BBTSiteOral, NewThermometer: true}

	kept := mergeDayEntryPatch(existing, DayEntryInput{Notes: "x"}, DayEntryFields{Notes: true})
	if kept.BBTTimeMinutes == nil || *kept.BBTTimeMinutes != 360 || kept.BBTSite != models.BBTSiteOral || !kept.NewThermometer {
		t.Fatalf("expected unnamed details kept, got %v %q %v", kept.BBTTimeMinutes, kept.BBTSite, kept.NewThermometer)
	}

	named := mergeDayEntryPatch(existing, DayEntryInput{BBTSite: models.BBTSiteVaginal}, DayEntryFields{BBTTime: true, BBTSite: true, NewThermometer: true})
	if named.BBTTimeMinutes != nil || named.BBTSite != models.BBTSiteVaginal || named.NewThermometer {
		t.Fatalf("expected named details written, got %v %q %v", named.BBTTimeMinutes, named.BBTSite, named.NewThermometer)
	}

	cleared := mergeDayEntryPatch(existing, DayEntryInput{}, DayEntryFields{BBT: true})
	if cleared.BBTTimeMinutes != nil || cleared.BBTSite != "" || cleared.NewThermometer {
		t.Fatalf("expected the details dropped with the reading, got %v %q %v", cleared.BBTTimeMinutes, cleared.BBTSite, cleared.NewThermometer)
	}
}

func bbtDetailsTestPoints(count int) []StatsBBTChartPointViewData {
	points := make([]StatsBBTChartPointViewData, count)
	for index := range points {
		points[index] = StatsBBTChartPointViewData{Day: index + 1, HasValue: true}
	}
	return points
}

func bbtDetailsTestLogs(cycleStart time.Time, times []int) []models.DailyLog {
	logs := make([]models.DailyLog, 0, len(times))
	for index, minutes := range times {
		entry := models.DailyLog{Date: cycleStart.AddDate(0, 0, index), BBT: new(36.5)}
		if minutes >= 0 {
			entry.BBTTimeMinutes = new(minutes)
		}
		logs = append(logs, entry)
	}
	return logs
}

// TestAnnotateCurrentCycleBBTDetailsFlagsOnlyAReadingFarFromTheUsualTime is the
// flag's table: the usual time is the median of the OTHER timed readings, it
// needs three of them, and "far" is an hour or more around the clock.
func TestAnnotateCurrentCycleBBTDetailsFlagsOnlyAReadingFarFromTheUsualTime(t *testing.T) {
	cycleStart := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	today := cycleStart.AddDate(0, 0, 9)
	for _, testCase := range []struct {
		name    string
		times   []int // -1: a reading without a time
		flagged []int // indexes
		usual   string
	}{
		{name: "an hour late is flagged", times: []int{360, 365, 355, 420}, flagged: []int{3}, usual: "06:00"},
		{name: "59 minutes is not", times: []int{360, 360, 360, 419}},
		{name: "an hour early is flagged", times: []int{360, 360, 360, 300}, flagged: []int{3}, usual: "06:00"},
		{name: "two other readings set no usual time", times: []int{360, 360, 480}},
		{name: "untimed readings do not count", times: []int{360, -1, 360, -1, 480}},
		{name: "across midnight is twenty minutes", times: []int{1430, 1435, 5, 10}},
		{name: "across midnight an hour away", times: []int{1430, 1435, 1425, 70}, flagged: []int{3}, usual: "23:50"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			points := bbtDetailsTestPoints(len(testCase.times))
			annotateCurrentCycleBBTDetails(points, bbtDetailsTestLogs(cycleStart, testCase.times), cycleStart, today, time.UTC)
			for index, point := range points {
				want := slices.Contains(testCase.flagged, index)
				if point.FarFromUsual != want {
					t.Fatalf("point %d: FarFromUsual = %v, want %v", index, point.FarFromUsual, want)
				}
				if want && (point.TimeText != FormatDayBBTTime(new(testCase.times[index])) || point.UsualTimeText != testCase.usual) {
					t.Fatalf("point %d: note %q usual %q, want usual %q", index, point.TimeText, point.UsualTimeText, testCase.usual)
				}
				if !want && (point.TimeText != "" || point.UsualTimeText != "") {
					t.Fatalf("point %d: unflagged point carries a note %q/%q", index, point.TimeText, point.UsualTimeText)
				}
			}
		})
	}
}

func TestAnnotateCurrentCycleBBTDetailsMarksANewThermometerAndSkipsUnchartedDays(t *testing.T) {
	cycleStart := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := bbtDetailsTestLogs(cycleStart, []int{360, 360, 360, 360})
	logs[1].NewThermometer = true
	logs[2].NewThermometer = true
	logs = append(logs,
		models.DailyLog{Date: cycleStart.AddDate(0, 0, -1), BBT: new(36.5), NewThermometer: true},
		models.DailyLog{Date: cycleStart.AddDate(0, 0, 3), NewThermometer: true},
	)
	points := bbtDetailsTestPoints(4)
	points[2].HasValue = false

	annotateCurrentCycleBBTDetails(points, logs, cycleStart, cycleStart.AddDate(0, 0, 9), time.UTC)
	for index, want := range []bool{false, true, false, false} {
		if points[index].NewThermometer != want {
			t.Fatalf("point %d: NewThermometer = %v, want %v", index, points[index].NewThermometer, want)
		}
	}
}

func TestCircularMedianMinutesAveragesTheMiddleTwo(t *testing.T) {
	for _, testCase := range []struct {
		minutes []int
		want    int
	}{
		{[]int{360, 370, 380, 390}, 375},
		{[]int{1430, 10, 1420, 20}, 0},
		{[]int{1430, 1435, 1420, 5, 1425}, 1430},
		{[]int{100}, 100},
	} {
		if got := circularMedianMinutes(testCase.minutes); got != testCase.want {
			t.Errorf("circularMedianMinutes(%v) = %d, want %d", testCase.minutes, got, testCase.want)
		}
	}
}

// TestOwnerBBTChartAnnotatesOnlyWhileTheDetailsAreRecorded: the note and the
// marker are display only and follow the setting; the chart's series and
// detection are the same either way.
func TestOwnerBBTChartAnnotatesOnlyWhileTheDetailsAreRecorded(t *testing.T) {
	stats := CycleStats{LastPeriodStart: statscycleinsightsCovDay(t, "2026-01-01")}
	now := statscycleinsightsCovDay(t, "2026-01-14")
	logs := make([]models.DailyLog, 0, 6)
	for index, minutes := range []int{360, 370, 365, 360, 510, 365} {
		entry := statscycleinsightsCovBBTLog(t, time.Date(2026, time.January, index+1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"), 36.2+float64(index)*0.05)
		entry.BBTTimeMinutes = new(minutes)
		entry.NewThermometer = index == 2
		logs = append(logs, entry)
	}

	with := buildOwnerCurrentCycleBBTChart(&models.User{Role: models.RoleOwner, TrackBBT: true, TrackBBTDetails: true}, "en", stats, logs, now, time.UTC)
	if len(with.Points) < 6 || !with.Points[4].FarFromUsual || with.Points[4].TimeText != "08:30" || !with.Points[2].NewThermometer {
		t.Fatalf("expected the 08:30 reading noted and the new thermometer marked, got %+v", with.Points)
	}
	without := buildOwnerCurrentCycleBBTChart(&models.User{Role: models.RoleOwner, TrackBBT: true}, "en", stats, logs, now, time.UTC)
	for index, point := range without.Points {
		if point.FarFromUsual || point.NewThermometer {
			t.Fatalf("point %d annotated without the details setting: %+v", index, point)
		}
	}
	if !slices.Equal(with.Labels, without.Labels) || with.HasBaseline != without.HasBaseline || with.MarkerIndex != without.MarkerIndex {
		t.Fatal("the details setting changed the drawn chart")
	}
}

func TestExportCarriesTheDetailsBesideTheReadingOnly(t *testing.T) {
	dayService, database := newDayServiceIntegration(t)
	user := createDayServiceTestUser(t, database, "export-bbt-details@example.com")
	exportService := NewExportService(dayService, NewSymptomService(db.NewRepositories(database).Symptoms))

	day := time.Date(2026, time.February, 10, 0, 0, 0, 0, time.UTC)
	logs := []models.DailyLog{
		{UserID: user.ID, Date: day, Flow: models.FlowNone, BBT: new(36.6), BBTTimeMinutes: new(390), BBTSite: models.BBTSiteAxillary, NewThermometer: true},
		{UserID: user.ID, Date: day.AddDate(0, 0, 1), Flow: models.FlowNone, BBTTimeMinutes: new(390), BBTSite: models.BBTSiteOral, NewThermometer: true},
	}
	if err := database.Create(&logs).Error; err != nil {
		t.Fatalf("create logs: %v", err)
	}

	entries, err := exportService.BuildJSONEntries(context.Background(), user.ID, nil, nil, time.UTC)
	if err != nil || len(entries) != 2 {
		t.Fatalf("BuildJSONEntries: %d entries, %v", len(entries), err)
	}
	if entries[0].BBTTime != "06:30" || entries[0].BBTSite != models.BBTSiteAxillary || !entries[0].NewThermo {
		t.Fatalf("expected the details beside the reading, got %+v", entries[0])
	}
	if entries[1].BBTTime != "" || entries[1].BBTSite != "" || entries[1].NewThermo {
		t.Fatalf("expected no details beside no reading, got %+v", entries[1])
	}

	rows, err := exportService.BuildCSVRows(context.Background(), user.ID, nil, nil, time.UTC)
	if err != nil || len(rows) != 2 {
		t.Fatalf("BuildCSVRows: %d rows, %v", len(rows), err)
	}
	columns := rows[0].Columns()
	if !slices.Contains(columns, "06:30") || !slices.Contains(columns, models.BBTSiteAxillary) {
		t.Fatalf("expected the CSV row to carry the details, got %v", columns)
	}
}

func TestImportReadsTheDetailsAndAPre050FileWithout(t *testing.T) {
	var entry ExportJSONEntry
	if err := json.Unmarshal([]byte(`{"date":"2026-02-10","bbt":36.6,"bbt_time":"06:30","bbt_site":"vaginal","new_thermometer":true}`), &entry); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := normalizeImportEntryInput(entry)
	if got.BBTTimeMinutes == nil || *got.BBTTimeMinutes != 390 || got.BBTSite != models.BBTSiteVaginal || !got.NewThermometer {
		t.Fatalf("expected the details imported, got %v %q %v", got.BBTTimeMinutes, got.BBTSite, got.NewThermometer)
	}

	for _, raw := range []string{
		`{"date":"2026-02-10","bbt":36.6}`,
		`{"date":"2026-02-10","bbt":36.6,"bbt_time":"25:00","bbt_site":"ear"}`,
		`{"date":"2026-02-10","bbt_time":"06:30","bbt_site":"oral","new_thermometer":true}`,
	} {
		entry = ExportJSONEntry{}
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		got = normalizeImportEntryInput(entry)
		if got.BBTTimeMinutes != nil || got.BBTSite != "" || got.NewThermometer {
			t.Fatalf("%s: expected no details, got %v %q %v", raw, got.BBTTimeMinutes, got.BBTSite, got.NewThermometer)
		}
	}
}
