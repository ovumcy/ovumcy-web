package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// A recorded positive test pauses predictions whatever its stored spelling:
// a hand-edited 'POSITIVE' or ' Positive ' reads positive everywhere else.
func TestResolvePregnancyPauseReadsAPaddedOrMixedCasePositive(t *testing.T) {
	for _, stored := range []string{"POSITIVE", " Positive ", "positive\t", " Positive"} {
		positive := ppDay(2026, time.March, 10)
		logs := []models.DailyLog{
			{Date: ppDay(2026, time.March, 1), IsPeriod: true, CycleStart: true},
			{Date: positive, PregnancyTest: stored},
		}
		date, paused := ResolvePregnancyPause(logs, BoundaryContext{})
		if !paused || !date.Equal(positive) {
			t.Errorf("stored %q: expected a pause from %s, got paused=%v date=%s", stored, positive, paused, date)
		}
	}
}

func TestDayFlowAndBBTSiteReadTheNormalisedValue(t *testing.T) {
	entry := models.DailyLog{Flow: " Medium ", BBTSite: "ORAL "}
	if got := DayFlow(entry); got != models.FlowMedium {
		t.Errorf("DayFlow: got %q", got)
	}
	if got := DayBBTSite(entry); got != models.BBTSiteOral {
		t.Errorf("DayBBTSite: got %q", got)
	}
	if got := DayFlow(models.DailyLog{Flow: "gushing"}); got != models.FlowNone {
		t.Errorf("DayFlow unknown: got %q", got)
	}
}

// A day with padding outside 052's trim set (EM SPACE, NEL) keeps the
// none/none pair the migration left, and still reads its observation from
// cervical_mucus: a write naming one half keeps the other.
func assertStoredDayFieldsReadNormalised(t *testing.T, service *DayService, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	user := createDayServiceTestUser(t, database, "normalised-reads@example.com")
	start := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	positive := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	mucusDay := time.Date(2026, time.March, 12, 0, 0, 0, 0, time.UTC)
	for _, day := range []time.Time{start, positive, mucusDay} {
		if err := database.Create(&models.DailyLog{UserID: user.ID, Date: day, IsPeriod: day.Equal(start), CycleStart: day.Equal(start)}).Error; err != nil {
			t.Fatalf("create day %s: %v", day, err)
		}
	}
	raw := func(day time.Time, column string, value string) {
		t.Helper()
		if err := database.Exec("UPDATE daily_logs SET "+column+" = ? WHERE user_id = ? AND date = ?", value, user.ID, day).Error; err != nil {
			t.Fatalf("set %s: %v", column, err)
		}
	}
	raw(positive, "pregnancy_test", " POSITIVE ")
	raw(mucusDay, "cervical_mucus", " dry")
	raw(mucusDay, "mucus_sensation", "none")
	raw(mucusDay, "mucus_appearance", "none")

	logs, err := service.FetchLogsForUser(ctx, user.ID, start, mucusDay, time.UTC)
	if err != nil {
		t.Fatalf("fetch logs: %v", err)
	}
	if date, paused := ResolvePregnancyPause(logs, BoundaryContext{}); !paused || !date.Equal(positive) {
		t.Fatalf("stored ' POSITIVE ': expected a pause from %s, got paused=%v date=%s", positive, paused, date)
	}

	saved, err := service.PatchDayEntryWithAutoFillAt(ctx, user.ID, mucusDay,
		DayEntryInput{MucusAppearance: models.MucusAppearanceCreamy}, DayEntryFields{MucusAppearance: true},
		DayEntryBase{}, time.Now(), time.UTC)
	if err != nil {
		t.Fatalf("patch appearance: %v", err)
	}
	if saved.MucusSensation != models.MucusSensationDry || saved.MucusAppearance != models.MucusAppearanceCreamy {
		t.Fatalf("expected the EM SPACE dry kept beside creamy, got %q %q", saved.MucusSensation, saved.MucusAppearance)
	}

	_, err = service.PatchDayEntryWithAutoFillAt(ctx, user.ID, mucusDay,
		DayEntryInput{CervicalMucus: "foo"}, DayEntryFields{CervicalMucus: true},
		DayEntryBase{}, time.Now(), time.UTC)
	if !errors.Is(err, ErrInvalidDayCervicalMucus) {
		t.Fatalf("expected an invalid cervical_mucus refused, got %v", err)
	}
	var kept models.DailyLog
	if err := database.Where("user_id = ? AND date = ?", user.ID, mucusDay).First(&kept).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if kept.MucusSensation != models.MucusSensationDry || kept.MucusAppearance != models.MucusAppearanceCreamy {
		t.Fatalf("a refused write changed the pair: %q %q", kept.MucusSensation, kept.MucusAppearance)
	}
}

func TestStoredDayFieldsReadNormalisedOnSQLite(t *testing.T) {
	service, database := newDayServiceIntegration(t)
	assertStoredDayFieldsReadNormalised(t, service, database)
}

func TestStoredDayFieldsReadNormalisedOnPostgres(t *testing.T) {
	service, database := newDayServicePostgresIntegration(t)
	assertStoredDayFieldsReadNormalised(t, service, database)
}
