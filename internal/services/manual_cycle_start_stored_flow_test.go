package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// A manual cycle start re-saves the day from its stored values, so a flow
// stored un-normalised (' Light ') must be read through DayFlow, not raw: a raw
// read fails IsValidDayFlow and silently turns the day's flow to none.
func assertManualCycleStartKeepsAStoredUnnormalisedFlow(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB), email string) {
	t.Helper()

	service, database := setup(t)
	user := createDayServiceTestUser(t, database, email)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("last_period_start", time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)).Error; err != nil {
		t.Fatalf("set settings baseline: %v", err)
	}

	targetDay := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)
	entry := models.DailyLog{UserID: user.ID, Date: targetDay, Flow: models.FlowNone}
	if err := database.Create(&entry).Error; err != nil {
		t.Fatalf("create log: %v", err)
	}
	if err := database.Exec("UPDATE daily_logs SET flow = ? WHERE id = ?", " Light ", entry.ID).Error; err != nil {
		t.Fatalf("store un-normalised flow: %v", err)
	}

	if err := service.MarkCycleStartManually(context.Background(), user.ID, targetDay, targetDay, time.UTC, ManualCycleStartOptions{}); err != nil {
		t.Fatalf("MarkCycleStartManually returned error: %v", err)
	}

	updated := models.DailyLog{}
	if err := database.First(&updated, entry.ID).Error; err != nil {
		t.Fatalf("load updated log: %v", err)
	}
	if !updated.CycleStart || !updated.IsPeriod {
		t.Fatalf("expected the day marked as a period cycle start, got cycle_start=%v is_period=%v", updated.CycleStart, updated.IsPeriod)
	}
	if updated.Flow != models.FlowLight {
		t.Fatalf("expected the stored flow kept as %q, got %q", models.FlowLight, updated.Flow)
	}
}

// A hand-edited stored value outside the day vocabulary (mood 9, BBT 99 °C, an
// unknown cycle factor, padded sex activity) must not turn a manual cycle start
// into a refusal: the payload reads each field the way a partial day write
// does, dropping what is invalid and keeping the rest.
func assertManualCycleStartTreatsHandEditedValuesAsAPartialWrite(t *testing.T, setup func(*testing.T) (*DayService, *gorm.DB), email string) {
	t.Helper()

	service, database := setup(t)
	user := createDayServiceTestUser(t, database, email)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("last_period_start", time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)).Error; err != nil {
		t.Fatalf("set settings baseline: %v", err)
	}

	targetDay := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)
	entry := models.DailyLog{UserID: user.ID, Date: targetDay, Flow: models.FlowNone, Notes: "keep this note", CycleFactorKeys: []string{models.CycleFactorStress, "not_a_factor"}}
	if err := database.Create(&entry).Error; err != nil {
		t.Fatalf("create log: %v", err)
	}
	if err := database.Exec("UPDATE daily_logs SET mood = ?, bbt = ?, sex_activity = ? WHERE id = ?", 9, 99.0, " Protected ", entry.ID).Error; err != nil {
		t.Fatalf("store hand-edited values: %v", err)
	}

	if err := service.MarkCycleStartManually(context.Background(), user.ID, targetDay, targetDay, time.UTC, ManualCycleStartOptions{}); err != nil {
		t.Fatalf("MarkCycleStartManually returned error: %v", err)
	}

	updated := models.DailyLog{}
	if err := database.First(&updated, entry.ID).Error; err != nil {
		t.Fatalf("load updated log: %v", err)
	}
	if !updated.CycleStart || !updated.IsPeriod {
		t.Fatalf("expected the day marked as a period cycle start, got cycle_start=%v is_period=%v", updated.CycleStart, updated.IsPeriod)
	}
	if updated.Mood != 0 || updated.BBT != nil {
		t.Fatalf("expected the out-of-range mood and BBT dropped, got mood=%d bbt=%v", updated.Mood, updated.BBT)
	}
	if updated.SexActivity != models.SexActivityProtected || updated.Notes != "keep this note" {
		t.Fatalf("expected the valid fields kept, got sex_activity=%q notes=%q", updated.SexActivity, updated.Notes)
	}
	if len(updated.CycleFactorKeys) != 1 || updated.CycleFactorKeys[0] != models.CycleFactorStress {
		t.Fatalf("expected only the known cycle factor kept, got %#v", updated.CycleFactorKeys)
	}
}

func TestManualCycleStartTreatsHandEditedValuesAsAPartialWriteSQLite(t *testing.T) {
	assertManualCycleStartTreatsHandEditedValuesAsAPartialWrite(t, newDayServiceIntegration, "manual-cycle-start-hand-edit-sqlite@example.com")
}

func TestManualCycleStartTreatsHandEditedValuesAsAPartialWritePostgres(t *testing.T) {
	assertManualCycleStartTreatsHandEditedValuesAsAPartialWrite(t, newDayServicePostgresIntegration, "manual-cycle-start-hand-edit-postgres@example.com")
}

func TestManualCycleStartKeepsAStoredUnnormalisedFlowSQLite(t *testing.T) {
	assertManualCycleStartKeepsAStoredUnnormalisedFlow(t, newDayServiceIntegration, "manual-cycle-start-flow-sqlite@example.com")
}

func TestManualCycleStartKeepsAStoredUnnormalisedFlowPostgres(t *testing.T) {
	assertManualCycleStartKeepsAStoredUnnormalisedFlow(t, newDayServicePostgresIntegration, "manual-cycle-start-flow-postgres@example.com")
}
