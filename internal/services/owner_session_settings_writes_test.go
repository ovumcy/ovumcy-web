package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// boundSettingsService is the settings service as bootstrap wires it: the
// preference writes clear-data resets on database's real transaction runner.
func boundSettingsService(database *gorm.DB) *SettingsService {
	repositories := db.NewRepositories(database)
	service := NewSettingsService(repositories.Users)
	service.AttachDayLogReader(NewDayService(repositories.DailyLogs, repositories.Users))
	service.BindOwnerSessionTx(func(ctx context.Context, fn func(DayLogRepository) error) error {
		return repositories.DailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error {
			return fn(tx)
		})
	}, func(tx DayLogRepository) SettingsUserRepository {
		return repositories.Users.OnTransactionOf(tx.(*db.DailyLogRepository))
	})
	return service
}

type settingsWrite struct {
	name  string
	write func(ctx context.Context, service *SettingsService, userID uint) error
}

var ownerSessionSettingsWrites = []settingsWrite{
	{"cycle settings", func(ctx context.Context, service *SettingsService, userID uint) error {
		return service.SaveCycleSettings(ctx, userID, CycleSettingsUpdate{Present: CycleSettingsMembers{CycleLength: true}, CycleLength: 33})
	}},
	{"period start", func(ctx context.Context, service *SettingsService, userID uint) error {
		start := time.Date(2026, time.March, 3, 0, 0, 0, 0, time.UTC)
		return service.SaveCycleSettings(ctx, userID, CycleSettingsUpdate{LastPeriodStartSet: true, LastPeriodStart: &start})
	}},
	{"usage goal", func(ctx context.Context, service *SettingsService, userID uint) error {
		_, err := service.SaveUsageGoal(ctx, userID, models.UsageGoalAvoid)
		return err
	}},
	{"tracking", func(ctx context.Context, service *SettingsService, userID uint) error {
		_, err := service.SaveTrackingSettings(ctx, userID, TrackingSettingsUpdate{TrackBBT: true, TemperatureUnit: "c"})
		return err
	}},
	{"timezone", func(ctx context.Context, service *SettingsService, userID uint) error {
		_, err := service.PersistTimezone(ctx, userID, "", "Europe/Berlin")
		return err
	}},
	{"reminder lead days", func(ctx context.Context, service *SettingsService, userID uint) error {
		_, err := service.SaveReminderLeadDays(ctx, userID, 0, MaxReminderLeadDays)
		return err
	}},
	{"once tip", func(ctx context.Context, service *SettingsService, userID uint) error {
		return service.MarkOnceTipShown(ctx, userID, OnceTipSexSectionSettings)
	}},
}

func loadOwnerPreferences(t *testing.T, database *gorm.DB, userID uint) models.User {
	t.Helper()
	var owner models.User
	if err := database.Where("id = ?", userID).First(&owner).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	return owner
}

// assertSettingsWritesHonorOwnerSession: each preference save clear-data
// resets, from a session a revocation has since bumped, writes nothing and
// reports the refusal; from the current session it lands.
func assertSettingsWritesHonorOwnerSession(t *testing.T, database *gorm.DB) {
	t.Helper()
	service := boundSettingsService(database)
	userID := createDayServiceTestUser(t, database, "settings-owner-session@example.com").ID
	seededStart := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	if err := database.Exec(`UPDATE users SET auth_session_version = 2, last_period_start = ? WHERE id = ?`, seededStart, userID).Error; err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	before := loadOwnerPreferences(t, database, userID)

	stale := WithOwnerSession(context.Background(), userID, 1)
	for _, write := range ownerSessionSettingsWrites {
		if err := write.write(stale, service, userID); !errors.Is(err, ErrAuthSessionVersionChanged) {
			t.Fatalf("%s: expected the revoked session's save to be refused, got %v", write.name, err)
		}
	}
	after := loadOwnerPreferences(t, database, userID)
	if after.CycleLength != before.CycleLength || after.UsageGoal != before.UsageGoal || after.TrackBBT != before.TrackBBT ||
		after.Timezone != before.Timezone || after.ReminderLeadDays != before.ReminderLeadDays || after.ShownSexSettingsTip != before.ShownSexSettingsTip {
		t.Fatalf("expected the refused saves to write nothing, before %+v after %+v", before, after)
	}

	current := WithOwnerSession(context.Background(), userID, 2)
	for _, write := range ownerSessionSettingsWrites {
		if err := write.write(current, service, userID); err != nil {
			t.Fatalf("%s: expected the current session's save to land, got %v", write.name, err)
		}
	}
	after = loadOwnerPreferences(t, database, userID)
	if after.CycleLength != 33 || after.UsageGoal != models.UsageGoalAvoid || !after.TrackBBT ||
		after.Timezone != "Europe/Berlin" || after.ReminderLeadDays != MaxReminderLeadDays || !after.ShownSexSettingsTip {
		t.Fatalf("expected the current session's saves to land, got %+v", after)
	}
}

func TestSettingsWritesHonorOwnerSessionOnSQLite(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	assertSettingsWritesHonorOwnerSession(t, database)
}

func TestSettingsWritesHonorOwnerSessionOnPostgres(t *testing.T) {
	_, database := newDayServicePostgresIntegration(t)
	assertSettingsWritesHonorOwnerSession(t, database)
}

// TestCheckedTxRefusesASettingsWriteItsHandleCannotMake: a checked transaction
// whose handle yields no user repository refuses the save instead of writing
// through the base repository beside the transaction.
func TestCheckedTxRefusesASettingsWriteItsHandleCannotMake(t *testing.T) {
	handle := &checkedOnlyTxLogs{}
	runner := func(ctx context.Context, fn func(DayLogRepository) error) error { return fn(handle) }
	for name, txUsers := range map[string]func(DayLogRepository) SettingsUserRepository{
		"no binder":          nil,
		"binder yields none": func(DayLogRepository) SettingsUserRepository { return nil },
	} {
		service := NewSettingsService(nil)
		service.BindOwnerSessionTx(runner, txUsers)
		for _, write := range ownerSessionSettingsWrites {
			if err := write.write(ownerCtx(1), service, 1); !errors.Is(err, errOwnerTxHandleUnsupported) {
				t.Fatalf("%s / %s: expected the save to be refused, got %v", name, write.name, err)
			}
		}
	}
}
