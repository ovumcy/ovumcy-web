package services

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// The replace question and the write behind a manual start judge the same
// calendar dates in every zone: a start is cleared, and the stored start moves,
// only after the owner confirmed the replace.

type manualStartFixture struct {
	*exportPartsFixture
	days     *DayService
	location *time.Location
	now      time.Time
}

func newManualStartFixture(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB)) *manualStartFixture {
	t.Helper()
	days, database := setup(t)
	parts := newExportPartsFixture(t, func(*testing.T) (*DayService, *gorm.DB) { return days, database })
	days.runInTx = parts.imports.runInTx
	return &manualStartFixture{exportPartsFixture: parts, days: days, location: time.UTC, now: time.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC)}
}

func (fixture *manualStartFixture) inZone(t *testing.T, zone string) {
	t.Helper()
	location, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatalf("load %s: %v", zone, err)
	}
	fixture.location = location
}

func manualStartEntry(date string, start bool) ExportJSONEntry {
	return ExportJSONEntry{Date: date, Period: true, CycleStart: start, Flow: models.FlowMedium, CycleFactors: []string{}}
}

// restoredOwner is an account whose days and stored start came from a file, the
// only way to hold a day under a date the zone skipped.
func (fixture *manualStartFixture) restoredOwner(t *testing.T, autoFill bool, storedStart string, entries ...ExportJSONEntry) models.User {
	t.Helper()
	owner := fixture.newOwner(t)
	if err := fixture.database.Model(&owner).Updates(map[string]any{"auto_period_fill": autoFill, "period_length": 5}).Error; err != nil {
		t.Fatalf("set period fill: %v", err)
	}
	raw, err := json.Marshal(map[string]any{"last_period_start": storedStart, "entries": entries})
	if err != nil {
		t.Fatalf("marshal file: %v", err)
	}
	result, err := fixture.imports.importAt(ownerCtx(owner.ID), owner.ID, raw, fixture.now, fixture.location)
	if err != nil || result != (ImportResult{Added: len(entries)}) {
		t.Fatalf("restore = %+v, %v", result, err)
	}
	return owner
}

func (fixture *manualStartFixture) day(t *testing.T, date string) time.Time {
	t.Helper()
	day, err := ParseDayDate(date, fixture.location)
	if err != nil {
		t.Fatalf("parse %s: %v", date, err)
	}
	return day
}

func (fixture *manualStartFixture) mark(t *testing.T, owner models.User, date string, options ManualCycleStartOptions) error {
	t.Helper()
	return fixture.days.MarkCycleStartManually(ownerCtx(owner.ID), owner.ID, fixture.day(t, date), fixture.now, fixture.location, options)
}

func (fixture *manualStartFixture) policy(t *testing.T, owner models.User, date string) ManualCycleStartPolicy {
	t.Helper()
	if err := fixture.database.First(&owner, owner.ID).Error; err != nil {
		t.Fatalf("reload owner: %v", err)
	}
	policy, err := fixture.days.ResolveManualCycleStartPolicy(ownerCtx(owner.ID), &owner, fixture.day(t, date), fixture.now, fixture.location)
	if err != nil {
		t.Fatalf("policy for %s: %v", date, err)
	}
	return policy
}

func (fixture *manualStartFixture) assertStarts(t *testing.T, owner models.User, storedStart string, starts ...string) {
	t.Helper()
	if err := fixture.database.First(&owner, owner.ID).Error; err != nil {
		t.Fatalf("reload owner: %v", err)
	}
	if owner.LastPeriodStart == nil || CalendarDayKey(*owner.LastPeriodStart) != storedStart {
		t.Errorf("stored start = %v, want %s", owner.LastPeriodStart, storedStart)
	}
	var marked []models.DailyLog
	if err := fixture.database.Where("user_id = ? AND cycle_start = ?", owner.ID, true).Order("date").Find(&marked).Error; err != nil {
		t.Fatalf("list marked days: %v", err)
	}
	got := make([]string, 0, len(marked))
	for _, entry := range marked {
		got = append(got, CalendarDayKey(entry.Date))
	}
	if !slices.Equal(got, starts) {
		t.Errorf("marked days = %v, want %v", got, starts)
	}
}

func TestAManualStartKeepsTheEarlierStartInEveryZone(t *testing.T) {
	manualStartKeepsTheEarlierStart(t, newDayServiceIntegration)
}

func TestAManualStartKeepsTheEarlierStartInEveryZonePostgres(t *testing.T) {
	manualStartKeepsTheEarlierStart(t, newDayServicePostgresIntegration)
}

// A period on March 1 to 5, then a start on every later day. Up to March 10 the
// day is in the same period and the mark is refused until the replace is
// confirmed; from March 11 it is a period of its own and leaves March 1 alone.
func manualStartKeepsTheEarlierStart(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB)) {
	fixture := newManualStartFixture(t, setup)
	for _, zone := range []string{"UTC", "America/New_York", "America/Sao_Paulo", "Europe/Berlin", "Pacific/Apia"} {
		for target := 6; target <= 16; target++ {
			date := CalendarDayKey(time.Date(2026, time.March, target, 0, 0, 0, 0, time.UTC))
			t.Run(zone+"/"+date, func(t *testing.T) {
				fixture.inZone(t, zone)
				owner := fixture.restoredOwner(t, false, "2026-03-01",
					manualStartEntry("2026-03-01", true), manualStartEntry("2026-03-02", false), manualStartEntry("2026-03-03", false),
					manualStartEntry("2026-03-04", false), manualStartEntry("2026-03-05", false))

				conflict := CycleStartReplaceDates(fixture.policy(t, owner, date).Replaces)
				err := fixture.mark(t, owner, date, ManualCycleStartOptions{MarkUncertain: true})
				if target > 10 {
					if conflict != "" || err != nil {
						t.Fatalf("conflict = %q, mark = %v; want neither", conflict, err)
					}
					fixture.assertStarts(t, owner, "2026-03-01", "2026-03-01", date)
					return
				}
				if conflict != "2026-03-01" || !errors.Is(err, ErrManualCycleStartReplaceRequired) {
					t.Fatalf("conflict = %q, mark = %v; want 2026-03-01 and the replace question", conflict, err)
				}
				fixture.assertStarts(t, owner, "2026-03-01", "2026-03-01")

				if err := fixture.mark(t, owner, date, ManualCycleStartOptions{MarkUncertain: true, ReplaceExisting: true}); err != nil {
					t.Fatalf("confirmed replace: %v", err)
				}
				fixture.assertStarts(t, owner, date, date)
			})
		}
	}
}

func TestAManualStartAsksAboutADateTheZoneSkipped(t *testing.T) {
	manualStartAsksAboutASkippedDate(t, newDayServiceIntegration)
}

func TestAManualStartAsksAboutADateTheZoneSkippedPostgres(t *testing.T) {
	manualStartAsksAboutASkippedDate(t, newDayServicePostgresIntegration)
}

// Pacific/Apia had no 2011-12-30. A start restored under that date is asked
// about, by its own date, from either neighbour, and a gap counts from it.
func manualStartAsksAboutASkippedDate(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB)) {
	fixture := newManualStartFixture(t, setup)
	fixture.inZone(t, "Pacific/Apia")
	fixture.now = time.Date(2012, time.January, 20, 12, 0, 0, 0, time.UTC)
	for _, target := range []string{"2011-12-29", "2011-12-31"} {
		t.Run(target, func(t *testing.T) {
			owner := fixture.restoredOwner(t, false, "2011-12-30", manualStartEntry("2011-12-30", true))

			if conflict := CycleStartReplaceDates(fixture.policy(t, owner, target).Replaces); conflict != "2011-12-30" {
				t.Errorf("conflict = %q, want 2011-12-30", conflict)
			}
			if err := fixture.mark(t, owner, target, ManualCycleStartOptions{MarkUncertain: true}); !errors.Is(err, ErrManualCycleStartReplaceRequired) {
				t.Errorf("mark = %v, want ErrManualCycleStartReplaceRequired", err)
			}
			fixture.assertStarts(t, owner, "2011-12-30", "2011-12-30")
			if err := fixture.mark(t, owner, target, ManualCycleStartOptions{MarkUncertain: true, ReplaceExisting: true}); err != nil {
				t.Fatalf("confirmed replace: %v", err)
			}
			fixture.assertStarts(t, owner, target, target)
		})
	}

	t.Run("gap", func(t *testing.T) {
		owner := fixture.restoredOwner(t, false, "2011-12-30", manualStartEntry("2011-12-30", true))
		policy := fixture.policy(t, owner, "2012-01-13")
		if policy.ShortGapDays != 14 || CalendarDayKey(policy.PreviousStart) != "2011-12-30" {
			t.Fatalf("gap = %d from %v, want 14 from 2011-12-30", policy.ShortGapDays, policy.PreviousStart)
		}
	})
}

func TestAReplaceNeedsConsentToEveryStartItClears(t *testing.T) {
	replaceNeedsConsentToEveryStart(t, newDayServiceIntegration)
}

func TestAReplaceNeedsConsentToEveryStartItClearsPostgres(t *testing.T) {
	replaceNeedsConsentToEveryStart(t, newDayServicePostgresIntegration)
}

// A period with several starts: the question lists all of them, and only an
// answer to that list clears them. A start of the next period is never touched.
func replaceNeedsConsentToEveryStart(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB)) {
	fixture := newManualStartFixture(t, setup)
	uncertain := manualStartEntry("2026-03-07", true)
	uncertain.IsUncertain = true
	for name, second := range map[string]ExportJSONEntry{"two certain": manualStartEntry("2026-03-07", true), "one uncertain": uncertain} {
		for _, zone := range []string{"UTC", "America/New_York", "Pacific/Kiritimati"} {
			t.Run(name+"/"+zone, func(t *testing.T) {
				fixture.inZone(t, zone)
				owner := fixture.restoredOwner(t, false, "2026-03-07",
					manualStartEntry("2026-03-01", true), manualStartEntry("2026-03-04", false), second, manualStartEntry("2026-03-15", true))

				want := []ReplacedCycleStart{
					{Date: time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)},
					{Date: time.Date(2026, time.March, 7, 0, 0, 0, 0, time.UTC), Uncertain: second.IsUncertain},
				}
				if replaces := fixture.policy(t, owner, "2026-03-03").Replaces; !slices.Equal(replaces, want) {
					t.Fatalf("the question names %v, want %v", replaces, want)
				}
				for _, dates := range []string{"", "2026-03-01", "2026-03-07", "2026-03-01,2026-03-07,2026-03-15"} {
					err := fixture.mark(t, owner, "2026-03-03", ManualCycleStartOptions{ReplaceExisting: true, ReplaceDates: dates, MarkUncertain: true})
					if !errors.Is(err, ErrManualCycleStartReplaceRequired) {
						t.Errorf("consent to %q = %v, want ErrManualCycleStartReplaceRequired", dates, err)
					}
					fixture.assertStarts(t, owner, "2026-03-07", "2026-03-01", "2026-03-07", "2026-03-15")
				}
				if err := fixture.mark(t, owner, "2026-03-03", ManualCycleStartOptions{ReplaceExisting: true, ReplaceDates: "2026-03-01,2026-03-07", MarkUncertain: true}); err != nil {
					t.Fatalf("consent to both: %v", err)
				}
				fixture.assertStarts(t, owner, "2026-03-03", "2026-03-03", "2026-03-15")
			})
		}
	}

	// The stored start may be any start of the list, not only the first: a
	// future day never takes its place, whatever the owner agrees to.
	t.Run("future day", func(t *testing.T) {
		fixture.inZone(t, "UTC")
		fixture.now = time.Date(2026, time.March, 9, 12, 0, 0, 0, time.UTC)
		owner := fixture.restoredOwner(t, false, "2026-03-07",
			manualStartEntry("2026-03-01", true), manualStartEntry("2026-03-04", false), uncertain)
		err := fixture.mark(t, owner, "2026-03-10", ManualCycleStartOptions{ReplaceExisting: true, ReplaceDates: "2026-03-01,2026-03-07", MarkUncertain: true})
		if !errors.Is(err, ErrManualCycleStartMarkOnTheDay) {
			t.Errorf("mark = %v, want ErrManualCycleStartMarkOnTheDay", err)
		}
		fixture.assertStarts(t, owner, "2026-03-07", "2026-03-01", "2026-03-07")
	})
}

// The fill behind the mark can join its period to the next one. That start was
// not in the question, so it stays, and so does the stored start.
func TestAManualStartKeepsAStartItsPeriodFillReaches(t *testing.T) {
	fixture := newManualStartFixture(t, newDayServiceIntegration)
	owner := fixture.restoredOwner(t, true, "2026-03-09", manualStartEntry("2026-03-09", true), manualStartEntry("2026-03-10", false))

	if err := fixture.mark(t, owner, "2026-03-01", ManualCycleStartOptions{}); err != nil {
		t.Fatalf("mark: %v", err)
	}
	var periodDays int64
	if err := fixture.database.Model(&models.DailyLog{}).Where("user_id = ? AND is_period = ?", owner.ID, true).Count(&periodDays).Error; err != nil || periodDays != 7 {
		t.Fatalf("period days = %d, %v; want the fill to write March 2 to 5", periodDays, err)
	}
	fixture.assertStarts(t, owner, "2026-03-09", "2026-03-01", "2026-03-09")
}

// A mark whose history cannot be read is not judged, so it writes nothing.
func TestAManualStartWritesNothingWithoutTheHistory(t *testing.T) {
	logs := newDayLogRepositoryStub()
	logs.listErr = errors.New("history unavailable")
	day := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)

	err := NewDayService(logs, &dayUserRepositoryStub{}).MarkCycleStartManually(t.Context(), 10, day, day, time.UTC, ManualCycleStartOptions{})
	if !errors.Is(err, ErrDayEntryLoadFailed) {
		t.Fatalf("mark = %v, want ErrDayEntryLoadFailed", err)
	}
	if len(logs.entries) != 0 {
		t.Fatalf("stored days = %v, want none", logs.entries)
	}
}

// An uncertain start opens no cycle, so it raises no question; a mark beside it
// therefore leaves it as it is.
func TestAManualStartKeepsAnUncertainStartNobodyAskedAbout(t *testing.T) {
	fixture := newManualStartFixture(t, newDayServiceIntegration)
	uncertain := manualStartEntry("2026-02-07", true)
	uncertain.IsUncertain = true
	owner := fixture.restoredOwner(t, false, "2026-01-01", manualStartEntry("2026-01-01", true), uncertain)

	if err := fixture.mark(t, owner, "2026-02-09", ManualCycleStartOptions{MarkUncertain: true}); err != nil {
		t.Fatalf("mark: %v", err)
	}
	fixture.assertStarts(t, owner, "2026-01-01", "2026-01-01", "2026-02-07", "2026-02-09")
}
