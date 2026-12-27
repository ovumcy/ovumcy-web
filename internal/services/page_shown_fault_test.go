package services

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The production day-log repository reads the symptoms on the transaction's own
// connection; without this every page write that ticks a symptom is refused.
var _ symptomLister = (*db.DailyLogRepository)(nil)

type symptomListStub struct {
	DayLogRepository
	symptoms []models.SymptomType
	err      error
}

func (stub symptomListStub) ListSymptoms(context.Context, uint) ([]models.SymptomType, error) {
	return stub.symptoms, stub.err
}

func TestASymptomWhoseNameCannotBeReadIsNotTicked(t *testing.T) {
	page := &PageDayShown{Sent: "a.b.c.d", Symptoms: map[uint]string{7: SymptomNameShown("Cramps")}}
	check := func(logs DayLogRepository, written ...uint) error {
		return (&DayService{logs: logs}).refuseRenamedSymptoms(context.Background(), 1, page, nil, written)
	}
	logs, _, _ := newTopUpService(false, 5)
	if err := check(logs.logs, 7); !errors.Is(err, errSymptomNamesUnsupported) {
		t.Fatalf("a repository without the read: %v", err)
	}
	if err := check(symptomListStub{err: errShownRead}, 7); !errors.Is(err, ErrDayEntryLoadFailed) {
		t.Fatalf("a failed read: %v", err)
	}
	names := symptomListStub{symptoms: []models.SymptomType{{ID: 7, Name: "Cramps"}, {ID: 8, Name: "Nausea"}}}
	if err := check(names, 7, 99); err != nil {
		t.Fatalf("a shown name, and a symptom that no longer exists: %v", err)
	}
	if err := check(names, 8); !errors.Is(err, ErrDaySymptomRenamed) {
		t.Fatalf("a symptom the page does not name: %v", err)
	}
	names.symptoms = append(names.symptoms, models.SymptomType{ID: 9, Name: "Fever"})
	if err := check(names, 7, 8, 9); !errors.Is(err, ErrDaySymptomRenamed) || !slices.Equal(page.Renamed, []uint{8, 9}) {
		t.Fatalf("two of three: %v, named %v", err, page.Renamed)
	}
}

// failsUntilRead runs write with the first, second, … call of one read failing,
// and returns how many of the runs failed before one got through.
func failsUntilRead(t *testing.T, read string, write func(*shownReadFault) error) int {
	t.Helper()
	for nth := 1; nth <= 12; nth++ {
		fault := &shownReadFault{read: read, remaining: nth}
		err := write(fault)
		if !fault.hit {
			if err != nil {
				t.Fatalf("%s: no read failed, yet: %v", read, err)
			}
			return nth - 1
		}
		if err == nil {
			t.Fatalf("%s read %d failed and the write went through", read, nth)
		}
	}
	t.Fatalf("%s: never got through", read)
	return 0
}

func TestADeleteThatCannotReadWhatIsHiddenIsRefused(t *testing.T) {
	ctx := context.Background()
	service, database := newDayServiceIntegration(t)
	user := createDayServiceTestUser(t, database, "hidden-fault@example.com")
	now := time.Now().UTC()
	day := CalendarDay(now.AddDate(0, 0, -30), time.UTC)
	if err := database.Create(&models.DailyLog{UserID: user.ID, Date: day, Flow: models.FlowNone, Mood: 3, SymptomIDs: []uint{}}).Error; err != nil {
		t.Fatalf("seed day: %v", err)
	}
	shown, err := service.dayShownNow(ctx, user.ID, day, now, time.UTC)
	if err != nil {
		t.Fatalf("fingerprint: %v", err)
	}
	repositories := db.NewRepositories(database)
	for read, least := range map[string]int{"settings": 2, "day": 1} {
		if failed := failsUntilRead(t, read, func(fault *shownReadFault) error {
			faulty := NewDayService(shownFaultLogs{repositories.DailyLogs, fault}, shownFaultUsers{repositories.Users, fault})
			_, err := faulty.refuseDeleteOfUnseenDay(ctx, user.ID, day, day.AddDate(0, 0, 1), shown.String(), nil, now, time.UTC)
			return err
		}); failed < least {
			t.Errorf("%s: %d reads failed the delete, want at least %d", read, failed, least)
		}
	}
}

type settingsFaultUsers struct {
	SettingsUserRepository
	fault *shownReadFault
}

func (users settingsFaultUsers) LoadSettingsByID(ctx context.Context, userID uint) (models.User, error) {
	if err := users.fault.on("settings"); err != nil {
		return models.User{}, err
	}
	return users.SettingsUserRepository.LoadSettingsByID(ctx, userID)
}

type settingsFaultLogs struct {
	logs  DayLogRepository
	fault *shownReadFault
}

func (reader settingsFaultLogs) FetchAllLogsForUser(ctx context.Context, userID uint) ([]models.DailyLog, error) {
	if err := reader.fault.on("history"); err != nil {
		return nil, err
	}
	return reader.logs.ListByUser(ctx, userID)
}

// A Settings save that cannot read the days it is to be compared with, or what
// it left of them, fails.
func TestASettingsSaveThatCannotReadTheStartDaysFails(t *testing.T) {
	ctx := context.Background()
	_, database := newDayServiceIntegration(t)
	user := createDayServiceTestUser(t, database, "start-fault@example.com")
	repositories := db.NewRepositories(database)
	service := func(fault *shownReadFault) *SettingsService {
		settings := NewSettingsService(settingsFaultUsers{repositories.Users, fault})
		settings.AttachDayLogReader(settingsFaultLogs{repositories.DailyLogs, fault})
		return settings
	}
	current, err := service(&shownReadFault{}).StartDaysShown(ctx, user.ID, nil)
	if err != nil || current == "" {
		t.Fatalf("fingerprint: %q, %v", current, err)
	}
	none := ""
	for _, read := range []string{"settings", "history"} {
		if failed := failsUntilRead(t, read, func(fault *shownReadFault) error {
			update := CycleSettingsUpdate{Present: CycleSettingsMembers{CycleLength: true}, CycleLength: 30,
				LastPeriodStartShown: &none, StartDays: &PageStartDays{Sent: current}}
			err := service(fault).SaveCycleSettings(ctx, user.ID, update)
			if (err == nil) != (update.StartDays.Next == current) {
				t.Errorf("%s: next %q beside %v", read, update.StartDays.Next, err)
			}
			return err
		}); failed < 2 {
			t.Errorf("%s: %d reads failed the save, want one before it and one after", read, failed)
		}
	}
	if shown, err := NewSettingsService(repositories.Users).StartDaysShown(ctx, user.ID, nil); err != nil || shown != "" {
		t.Fatalf("without a day-log reader: %q, %v", shown, err)
	}
}

type settingsWithoutDays struct{ stubSettingsViewLoader }

func (*settingsWithoutDays) StartDaysShown(context.Context, uint, *time.Time) (string, error) {
	return "", errShownRead
}

// A Settings page that cannot say which days it shows is not rendered: its
// correction of the start would go unchecked.
func TestASettingsPageThatCannotReadTheStartDaysIsNotRendered(t *testing.T) {
	user := models.User{ID: 1, Role: models.RoleOwner}
	view := NewSettingsViewService(&settingsWithoutDays{stubSettingsViewLoader{user: user}}, nil, nil, nil)
	if _, err := view.BuildSettingsPageViewData(context.Background(), &user, "en", SettingsViewInput{}, time.Now(), time.UTC); !errors.Is(err, ErrSettingsViewLoadSettings) {
		t.Fatalf("got %v", err)
	}
}

// The days filled behind the start belong to what the page showed.
func TestTheStartDaysShownIncludeTheFilledOnes(t *testing.T) {
	start := topUpDay(3)
	filled := func(days ...int) (logs []models.DailyLog) {
		for _, day := range days {
			logs = append(logs, models.DailyLog{Date: topUpDay(day), IsPeriod: true, Flow: models.FlowNone, CycleStart: day == 3,
				SymptomIDs: []uint{}, CreatedAt: start, AutoFilled: autoFilledMark(true)})
		}
		return logs
	}
	if startDaysShown(filled(3, 4), &start) == startDaysShown(filled(3, 4, 5), &start) {
		t.Fatal("one more filled day left the fingerprint as it was")
	}
}
