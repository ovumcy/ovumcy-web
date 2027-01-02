package db

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestTwoWritesAtOnceNeverPassAnOwnersLimit leaves one account a single free
// place under each per-owner limit and runs two writes for it side by side, on
// a PostgreSQL server whose operator set REPEATABLE READ as the default. The
// second waits for the first, then has to count what the first stored.
//
// SQLite admits one writer at a time, so the two cannot overlap there.
func TestTwoWritesAtOnceNeverPassAnOwnersLimit(t *testing.T) {
	connect := startRepeatableReadPostgres(t)
	day := func(index int) time.Time { return time.Date(1950, time.January, 1+index, 0, 0, 0, 0, time.UTC) }
	now := time.Date(2026, time.March, 12, 0, 0, 0, 0, time.UTC)

	for _, testCase := range []struct {
		name    string
		table   string
		limit   int
		refused error
		// seed stores count rows; write stores the one numbered index.
		seed  func(t *testing.T, database *gorm.DB, userID uint, count int)
		write func(ctx context.Context, repos *Repositories, userID uint, index int) error
	}{
		{
			name: "stored days", table: "daily_logs", limit: models.MaxStoredDaysPerOwner, refused: services.ErrStoredDayLimit,
			seed: func(t *testing.T, database *gorm.DB, userID uint, count int) {
				seedStoredDays(t, database, userID, day(0), count)
			},
			write: func(ctx context.Context, repos *Repositories, userID uint, index int) error {
				days := services.NewDayServiceWithTx(repos.DailyLogs, repos.Users, ownerSessionTxRunner(repos))
				_, err := days.UpsertDayEntryWithAutoFillAt(ctx, userID, day(index), services.DayEntryInput{Flow: models.FlowNone, Mood: 4}, now, time.UTC)
				return err
			},
		},
		{
			name: "custom symptoms", table: "symptom_types", limit: services.MaxCustomSymptomsPerOwner, refused: services.ErrCustomSymptomLimit,
			seed: func(t *testing.T, database *gorm.DB, userID uint, count int) {
				rows := make([]models.SymptomType, 0, count)
				for index := range count {
					rows = append(rows, models.SymptomType{UserID: userID, Name: fmt.Sprintf("held %d", index), Icon: "x", Color: "#FF0000"})
				}
				requireNoErr(t, database.Create(&rows).Error, "seed the symptoms")
			},
			write: func(ctx context.Context, repos *Repositories, userID uint, index int) error {
				symptoms := services.NewSymptomService(repos.Symptoms)
				symptoms.BindOwnerSessionTx(ownerSessionTxRunner(repos), func(tx services.DayLogRepository) services.SymptomRepository {
					return tx.(*DailyLogRepository).SymptomRepository()
				})
				_, err := symptoms.CreateSymptomForUser(ctx, userID, fmt.Sprintf("new %d", index), "", "")
				return err
			},
		},
		{
			name: "cycle-day reminders", table: "cycle_day_reminders", limit: models.CycleDayReminderMaxPerOwner, refused: models.ErrCycleDayReminderLimit,
			seed: func(t *testing.T, database *gorm.DB, userID uint, count int) {
				for index := range count {
					createCycleDayRuleForTest(t, NewRepositories(database).CycleDayReminders, userID, index+1, 9)
				}
			},
			write: func(ctx context.Context, repos *Repositories, userID uint, index int) error {
				return repos.CycleDayReminders.Create(ctx, userID, cycleDayReminderInputForTest(index+1, 9))
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			database := connect(t)
			userID := createDailyLogTestUser(t, database, testCase.table+"@example.com")
			testCase.seed(t, database, userID, testCase.limit-1)
			stored := func() int64 {
				var count int64
				requireNoErr(t, database.Table(testCase.table).Where("user_id = ?", userID).Count(&count).Error, "count the rows")
				return count
			}
			if got := stored(); got != int64(testCase.limit-1) {
				t.Fatalf("seeded %d rows, want one free place under %d", got, testCase.limit)
			}

			write := func(index int) func(*gorm.DB) error {
				return func(database *gorm.DB) error {
					return testCase.write(services.WithOwnerSession(context.Background(), userID, 1), NewRepositories(database), userID, index)
				}
			}
			pause := func(database *gorm.DB, hold func(*gorm.DB)) error {
				return database.Callback().Create().Before("gorm:create").Register("pause_insert", func(tx *gorm.DB) {
					if tx.Statement.Table == testCase.table {
						hold(tx)
					}
				})
			}
			firstErr, secondErr := secondWaitsForFirst(t, connect, pause, write(testCase.limit), write(testCase.limit+1))

			requireNoErr(t, firstErr, "the write that takes the last place")
			if !errors.Is(secondErr, testCase.refused) {
				t.Errorf("the write past the limit: err = %v, want %v", secondErr, testCase.refused)
			}
			if got := stored(); got != int64(testCase.limit) {
				t.Errorf("the account stores %d rows, want the limit %d", got, testCase.limit)
			}
		})
	}
}
