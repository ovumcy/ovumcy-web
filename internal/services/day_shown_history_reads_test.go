package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

type countedHistoryLogs struct {
	DayLogRepository
	reads *int
}

func (logs countedHistoryLogs) ListByUser(ctx context.Context, userID uint) ([]models.DailyLog, error) {
	*logs.reads++
	return logs.DayLogRepository.ListByUser(ctx, userID)
}

// A save fingerprints its day twice while it holds the write lock, and the page
// was rendered from the whole history: the value must be the page's own in every
// state of the day, and the history read only for a day whose period can be
// un-ticked.
func TestADaysFingerprintReadsTheHistoryOnlyForAPeriodToUntick(t *testing.T) {
	ctx := context.Background()
	_, database := newDayServiceIntegration(t)
	repositories := db.NewRepositories(database)
	now := time.Now().UTC()
	day := CalendarDay(now.AddDate(0, 0, -30), time.UTC)
	filled := true

	cases := map[string]struct {
		row   *models.DailyLog
		start *time.Time
		reads int
	}{
		"no row":                           {reads: 0},
		"no row on the stored start":       {start: &day, reads: 1},
		"a row without a period":           {row: &models.DailyLog{Mood: 3, Notes: "stored"}, reads: 0},
		"such a row on the stored start":   {row: &models.DailyLog{Mood: 3}, start: &day, reads: 0},
		"a period day":                     {row: &models.DailyLog{IsPeriod: true, CycleStart: true}, reads: 1},
		"a period day on the stored start": {row: &models.DailyLog{IsPeriod: true}, start: &day, reads: 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			user := createDayServiceTestUser(t, database, "history-reads-"+t.Name()+"@example.com")
			if err := database.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{"last_period_start": tc.start, "auto_period_fill": true}).Error; err != nil {
				t.Fatalf("store the start: %v", err)
			}
			rows := []models.DailyLog{{Date: day.AddDate(0, 0, -28), IsPeriod: true}}
			for after := 1; after <= 3; after++ {
				rows = append(rows, models.DailyLog{Date: day.AddDate(0, 0, after), IsPeriod: true, AutoFilled: &filled})
			}
			if tc.row != nil {
				stored := *tc.row
				stored.Date = day
				rows = append(rows, stored)
			}
			for index := range rows {
				// One stamp, as the onboarding fill writes: the days after a
				// logged start are its own, and un-ticking it clears them.
				rows[index].CreatedAt = now
				rows[index].UserID, rows[index].Flow, rows[index].SymptomIDs = user.ID, models.FlowNone, []uint{}
				if err := database.Create(&rows[index]).Error; err != nil {
					t.Fatalf("seed: %v", err)
				}
			}

			settings, err := repositories.Users.LoadSettingsByID(ctx, user.ID)
			if err != nil {
				t.Fatalf("load settings: %v", err)
			}
			history, err := repositories.DailyLogs.ListByUser(ctx, user.ID)
			if err != nil {
				t.Fatalf("list days: %v", err)
			}
			entry, _, err := repositories.DailyLogs.FindByUserAndDayRange(ctx, user.ID, day, day.AddDate(0, 0, 1))
			if err != nil {
				t.Fatalf("load day: %v", err)
			}
			rendered := DayShownFor(&settings, history, entry, day, now, time.UTC)

			reads := 0
			service := NewDayService(countedHistoryLogs{repositories.DailyLogs, &reads}, repositories.Users)
			current, err := service.dayShownNow(ctx, user.ID, day, now, time.UTC)
			if err != nil {
				t.Fatalf("fingerprint: %v", err)
			}
			if current != rendered {
				t.Errorf("fingerprint %+v, the page holds %+v", current, rendered)
			}
			if reads != tc.reads {
				t.Errorf("the whole history was read %d times, want %d", reads, tc.reads)
			}
		})
	}
}
