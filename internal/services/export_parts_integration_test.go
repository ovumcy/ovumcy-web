package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

type exportPartsFixture struct {
	database *gorm.DB
	symptoms *SymptomService
	exports  *ExportService
	viewer   *ViewerService
	imports  *ImportService
	users    int
}

func newExportPartsFixture(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB)) *exportPartsFixture {
	t.Helper()
	days, database := setup(t)
	symptoms := NewSymptomService(db.NewRepositories(database).Symptoms)
	return &exportPartsFixture{
		database: database,
		symptoms: symptoms,
		exports:  NewExportService(days, symptoms),
		viewer:   NewViewerService(days, symptoms),
		imports:  newImportServiceIntegration(t, database, symptoms),
	}
}

func (fixture *exportPartsFixture) newOwner(t *testing.T) models.User {
	t.Helper()
	fixture.users++
	return createDayServiceTestUser(t, fixture.database, fmt.Sprintf("export-parts-%d@example.com", fixture.users))
}

func (fixture *exportPartsFixture) store(t *testing.T, logs []models.DailyLog) {
	t.Helper()
	if err := fixture.database.CreateInBatches(&logs, 50).Error; err != nil {
		t.Fatalf("store days: %v", err)
	}
}

// restore puts the entries into an empty account, through the bytes of a file,
// and returns the account.
func (fixture *exportPartsFixture) restore(t *testing.T, entries []ExportJSONEntry, location *time.Location) models.User {
	t.Helper()
	raw, err := json.Marshal(importPayload{Entries: entries})
	if err != nil {
		t.Fatalf("marshal the file: %v", err)
	}
	target := fixture.newOwner(t)
	result, err := fixture.imports.ImportJSON(ownerCtx(target.ID), target.ID, raw, location)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if result != (ImportResult{Added: len(entries)}) {
		t.Fatalf("restore = %+v, want all %d days added", result, len(entries))
	}
	return target
}

func storedDayNotes(date string) string { return "note of " + date }

// exportedDate is one stored day as an export or the day list gave it.
type exportedDate struct{ date, notes string }

func assertEachStoredDayOnce(t *testing.T, surface string, got []exportedDate, dates []string) {
	t.Helper()
	want := make([]exportedDate, 0, len(dates))
	for _, date := range dates {
		want = append(want, exportedDate{date, storedDayNotes(date)})
	}
	if slices.Equal(got, want) {
		return
	}
	for _, day := range want {
		if count := len(slices.DeleteFunc(slices.Clone(got), func(other exportedDate) bool { return other != day })); count != 1 {
			t.Errorf("%s: the stored day %s comes %d times under its own date and note, want once", surface, day.date, count)
		}
	}
	t.Fatalf("%s: %d days, want the %d stored ones in date order", surface, len(got), len(want))
}

// A stored date is a calendar date of its own, whatever zone the owner reads it
// in later: each of them leaves once, under its own date, also where the zone
// never had that date or that midnight, and wherever it falls among the parts.
func assertEveryStoredDayLeavesOnceInEveryZone(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB)) {
	fixture := newExportPartsFixture(t, setup)
	ctx := context.Background()

	for _, zone := range []struct{ name, date string }{
		{"Pacific/Apia", "2011-12-30"},
		{"Pacific/Kiritimati", "1994-12-31"},
		{"Pacific/Kwajalein", "1993-08-21"},
		{"America/Santiago", "2026-09-06"},
	} {
		location, err := time.LoadLocation(zone.name)
		if err != nil {
			t.Fatalf("load %s: %v", zone.name, err)
		}
		special := mustParseExportDay(t, zone.date)
		for _, stored := range []struct{ days, before int }{
			{1, 0},
			{101, daysPerPart},     // the date alone in the second part
			{101, daysPerPart - 1}, // the last date of the first part
			{102, daysPerPart},     // the first date of the second part
		} {
			t.Run(fmt.Sprintf("%s/%d days, %d before", zone.name, stored.days, stored.before), func(t *testing.T) {
				owner := fixture.newOwner(t)
				owner.LastPeriodStart = &special
				first := special.AddDate(0, 0, -stored.before)
				logs := make([]models.DailyLog, 0, stored.days)
				dates := make([]string, 0, stored.days)
				for index := range stored.days {
					day := first.AddDate(0, 0, index)
					entry := models.DailyLog{UserID: owner.ID, Date: day, Notes: storedDayNotes(CalendarDayKey(day)), Flow: models.FlowNone, CycleFactorKeys: []string{}, SymptomIDs: []uint{}}
					if day.Equal(special) {
						entry.IsPeriod, entry.CycleStart, entry.Flow = true, true, models.FlowMedium
					}
					logs = append(logs, entry)
					dates = append(dates, CalendarDayKey(day))
				}
				fixture.store(t, logs)
				today := DateAtLocation(special.AddDate(0, 3, 0), location)
				open := func(from *time.Time, to *time.Time) *ExportDays {
					days, err := fixture.exports.OpenDays(ctx, &owner, from, to, today, location)
					if err != nil {
						t.Fatalf("OpenDays: %v", err)
					}
					return days
				}

				entries, _ := collectParts(t, open(nil, nil).NextJSONEntries)
				got := make([]exportedDate, 0, len(entries))
				for _, entry := range entries {
					got = append(got, exportedDate{entry.Date, entry.Notes})
				}
				assertEachStoredDayOnce(t, "JSON", got, dates)

				rows, _ := collectParts(t, open(nil, nil).NextCSVRows)
				got = make([]exportedDate, 0, len(rows))
				for _, row := range rows {
					got = append(got, exportedDate{row.Date, row.Notes})
				}
				assertEachStoredDayOnce(t, "CSV", got, dates)

				// The cycle opens on the date itself, not on the one before.
				for index, entry := range entries {
					wantNumber, wantDay := 0, 0
					if index >= stored.before {
						wantNumber, wantDay = 1, index-stored.before+1
					}
					if entry.CycleNumber != wantNumber || entry.CycleDay != wantDay {
						t.Fatalf("%s is day %d of cycle %d, want day %d of cycle %d", entry.Date, entry.CycleDay, entry.CycleNumber, wantDay, wantNumber)
					}
				}

				dayBefore := AddCalendarDays(special, -1, location)
				upToDayBefore, _ := collectParts(t, open(nil, &dayBefore).NextJSONEntries)
				if len(upToDayBefore) != stored.before {
					t.Fatalf("an export up to the day before holds %d days, want %d", len(upToDayBefore), stored.before)
				}

				from, to := AddCalendarDays(first, -2, location), AddCalendarDays(special, 10, location)
				viewed, err := fixture.viewer.OpenDaysForViewer(ctx, &owner, from, to, location)
				if err != nil {
					t.Fatalf("OpenDaysForViewer: %v", err)
				}
				listed, _ := collectParts(t, viewed.Next)
				got = make([]exportedDate, 0, len(listed))
				for _, day := range listed {
					got = append(got, exportedDate{CalendarDayKey(day.Date), day.Notes})
				}
				assertEachStoredDayOnce(t, "day list", got, dates)

				restored := fixture.restore(t, entries, time.UTC)
				again, err := fixture.exports.OpenDays(ctx, &restored, nil, nil, today, location)
				if err != nil {
					t.Fatalf("open the restored account: %v", err)
				}
				restoredEntries, _ := collectParts(t, again.NextJSONEntries)
				want, _ := json.Marshal(entries)
				if got, _ := json.Marshal(restoredEntries); string(got) != string(want) {
					t.Fatalf("the restored account exports\n%s\nwant\n%s", got, want)
				}
			})
		}
	}
}

func TestEveryStoredDayLeavesOnceInEveryZone(t *testing.T) {
	assertEveryStoredDayLeavesOnceInEveryZone(t, newDayServiceIntegration)
}

func TestEveryStoredDayLeavesOnceInEveryZonePostgres(t *testing.T) {
	assertEveryStoredDayLeavesOnceInEveryZone(t, newDayServicePostgresIntegration)
}

// A symptom renamed while its export is on the way keeps the name the file
// opened with, so the file restores as the same set of symptoms, also in an
// account that is at the limit and has no room for a second name.
func assertASymptomRenamedDuringAnExportKeepsOneName(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB)) {
	fixture := newExportPartsFixture(t, setup)
	ctx := context.Background()

	for _, count := range []int{1, MaxCustomSymptomsPerOwner} {
		t.Run(fmt.Sprintf("%d symptoms", count), func(t *testing.T) {
			owner := fixture.newOwner(t)
			ids := make([]uint, 0, count)
			names := make([]string, 0, count)
			for index := range count {
				name := fmt.Sprintf("Symptom %03d", index)
				created, err := fixture.symptoms.CreateSymptomForUser(ctx, owner.ID, name, "", "")
				if err != nil {
					t.Fatalf("create %s: %v", name, err)
				}
				ids = append(ids, created.ID)
				names = append(names, name)
			}
			first := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
			logs := make([]models.DailyLog, 0, daysPerPart+1)
			for index := range daysPerPart + 1 {
				logs = append(logs, models.DailyLog{UserID: owner.ID, Date: first.AddDate(0, 0, index), CycleFactorKeys: []string{}, SymptomIDs: ids})
			}
			fixture.store(t, logs)

			jsonDays := openExportDays(t, fixture.exports, &owner, first.AddDate(1, 0, 0))
			csvDays := openExportDays(t, fixture.exports, &owner, first.AddDate(1, 0, 0))
			entries, err := jsonDays.NextJSONEntries(ctx)
			if err != nil {
				t.Fatalf("first JSON part: %v", err)
			}
			rows, err := csvDays.NextCSVRows(ctx)
			if err != nil {
				t.Fatalf("first CSV part: %v", err)
			}
			if _, err := fixture.symptoms.UpdateSymptomForUser(ctx, owner.ID, ids[0], "Renamed meanwhile", "", ""); err != nil {
				t.Fatalf("rename: %v", err)
			}
			restEntries, _ := collectParts(t, jsonDays.NextJSONEntries)
			restRows, _ := collectParts(t, csvDays.NextCSVRows)
			entries, rows = append(entries, restEntries...), append(rows, restRows...)

			if len(restEntries) != 1 || len(entries) != len(logs) || len(rows) != len(logs) {
				t.Fatalf("read %d JSON days (%d after the rename) and %d CSV days, want %d (1) and %d", len(entries), len(restEntries), len(rows), len(logs), len(logs))
			}
			for index := range logs {
				if !slices.Equal(entries[index].OtherSymptoms, names) || !slices.Equal(rows[index].OtherSymptoms, names) {
					t.Fatalf("day %d names JSON %v and CSV %v, want the names the export opened with", index, entries[index].OtherSymptoms, rows[index].OtherSymptoms)
				}
			}

			restored := fixture.restore(t, entries, time.UTC)
			var custom []models.SymptomType
			if err := fixture.database.Where("user_id = ? AND is_builtin = ?", restored.ID, false).Order("name").Find(&custom).Error; err != nil {
				t.Fatalf("load the restored symptoms: %v", err)
			}
			got := make([]string, 0, len(custom))
			for _, symptom := range custom {
				got = append(got, symptom.Name)
			}
			if !slices.Equal(got, names) {
				t.Fatalf("restored %d custom symptoms %v, want the %d exported ones", len(got), got, len(names))
			}
			again, _ := collectParts(t, openExportDays(t, fixture.exports, &restored, first.AddDate(1, 0, 0)).NextJSONEntries)
			for index := range again {
				if !slices.Equal(again[index].OtherSymptoms, names) {
					t.Fatalf("restored day %d names %v, want %v", index, again[index].OtherSymptoms, names)
				}
			}
		})
	}
}

func TestASymptomRenamedDuringAnExportKeepsOneName(t *testing.T) {
	assertASymptomRenamedDuringAnExportKeepsOneName(t, newDayServiceIntegration)
}

func TestASymptomRenamedDuringAnExportKeepsOneNamePostgres(t *testing.T) {
	assertASymptomRenamedDuringAnExportKeepsOneName(t, newDayServicePostgresIntegration)
}

// What else can happen to the catalogue between two parts. A new symptom comes
// under its own name; one that took a name the file already uses ends the
// export, since a restore would make the two symptoms one.
func TestExportDaysFollowTheCatalogueBetweenParts(t *testing.T) {
	const oldID, newID = 5, 9
	first := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	user := &models.User{ID: 42, Role: models.RoleOwner}
	hidden := first

	for name, testCase := range map[string]struct {
		later    []models.SymptomType
		lastDay  []uint
		want     []string
		wantRead int
		wantErr  error
	}{
		"hidden":                    {[]models.SymptomType{{ID: oldID, Name: "First", ArchivedAt: &hidden}}, []uint{oldID}, []string{"First"}, 1, nil},
		"merged away or removed":    {nil, []uint{oldID}, []string{"First"}, 1, nil},
		"created":                   {[]models.SymptomType{{ID: oldID, Name: "First"}, {ID: newID, Name: "New"}}, []uint{oldID, newID}, []string{"First", "New"}, 2, nil},
		"created and not used":      {[]models.SymptomType{{ID: oldID, Name: "Second"}, {ID: newID, Name: "First"}}, []uint{oldID}, []string{"First"}, 1, nil},
		"created under a used name": {[]models.SymptomType{{ID: oldID, Name: "Second"}, {ID: newID, Name: "first"}}, []uint{newID}, nil, 2, errExportSymptomNameReused},
		"an id the account lacks":   {[]models.SymptomType{{ID: oldID, Name: "First"}}, []uint{oldID, newID}, []string{"First"}, 2, nil},
	} {
		t.Run(name, func(t *testing.T) {
			reader := &stubExportDayReader{}
			for index := range daysPerPart + 1 {
				reader.logs = append(reader.logs, models.DailyLog{Date: first.AddDate(0, 0, index), SymptomIDs: []uint{oldID}})
			}
			catalogue := &stubExportSymptomReader{symptoms: []models.SymptomType{{ID: oldID, Name: "First"}}}
			days := openExportDays(t, NewExportService(reader, catalogue), user, first)
			if _, err := days.NextJSONEntries(t.Context()); err != nil {
				t.Fatalf("first part: %v", err)
			}

			catalogue.symptoms = testCase.later
			reader.logs[daysPerPart].SymptomIDs = testCase.lastDay
			entries, err := days.NextJSONEntries(t.Context())
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("second part error = %v, want %v", err, testCase.wantErr)
			}
			if testCase.wantErr == nil && (len(entries) != 1 || !slices.Equal(entries[0].OtherSymptoms, testCase.want)) {
				t.Fatalf("second part = %+v, want one day naming %v", entries, testCase.want)
			}
			assertExportOwnerObserved(t, "symptom reader", catalogue.ownerIDs, testCase.wantRead, user.ID)
		})
	}
}

// A catalogue that cannot be read ends the export; it never leaves names out.
func TestExportDaysFailWhenTheCatalogueCannotBeRead(t *testing.T) {
	first := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	user := &models.User{ID: 42, Role: models.RoleOwner}
	reader := &stubExportDayReader{logs: []models.DailyLog{{Date: first}}}
	catalogue := &stubExportSymptomReader{err: context.DeadlineExceeded}
	service := NewExportService(reader, catalogue)
	if _, err := service.OpenDays(t.Context(), user, nil, nil, first, time.UTC); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("OpenDays() error = %v, want the catalogue read's", err)
	}

	catalogue.err = nil
	days := openExportDays(t, service, user, first)
	catalogue.err = context.DeadlineExceeded
	reader.logs[0].SymptomIDs = []uint{9}
	if _, err := days.NextJSONEntries(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("NextJSONEntries() error = %v, want the catalogue read's", err)
	}
}
