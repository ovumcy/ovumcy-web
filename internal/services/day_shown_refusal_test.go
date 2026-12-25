package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

var errShownRead = errors.New("shown-day read unavailable")

// shownReadFault fails the nth call of one read; zero fails none.
type shownReadFault struct {
	read      string
	remaining int
	hit       bool
}

func (fault *shownReadFault) on(read string) error {
	if fault.read != read || fault.remaining == 0 {
		return nil
	}
	fault.remaining--
	if fault.remaining > 0 {
		return nil
	}
	fault.hit = true
	return errShownRead
}

type shownFaultLogs struct {
	DayLogRepository
	fault *shownReadFault
}

func (logs shownFaultLogs) ListByUser(ctx context.Context, userID uint) ([]models.DailyLog, error) {
	if err := logs.fault.on("history"); err != nil {
		return nil, err
	}
	return logs.DayLogRepository.ListByUser(ctx, userID)
}

func (logs shownFaultLogs) FindByUserAndDayRangeForUpdate(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) (models.DailyLog, bool, error) {
	if err := logs.fault.on("day"); err != nil {
		return models.DailyLog{}, false, err
	}
	return logs.DayLogRepository.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
}

type shownFaultUsers struct {
	DayUserRepository
	fault *shownReadFault
}

func (users shownFaultUsers) LoadSettingsByID(ctx context.Context, userID uint) (models.User, error) {
	if err := users.fault.on("settings"); err != nil {
		return models.User{}, err
	}
	return users.DayUserRepository.LoadSettingsByID(ctx, userID)
}

// A write or delete from a page must not go through when it cannot read what
// the page is to be compared with. Every read is failed in turn.
func TestAShownDayThatCannotBeReadRefusesTheWrite(t *testing.T) {
	ctx := context.Background()
	_, database := newDayServiceIntegration(t)
	user := createDayServiceTestUser(t, database, "shown-fault@example.com")
	repositories := db.NewRepositories(database)
	now := time.Now().UTC()
	day := CalendarDay(now.AddDate(0, 0, -30), time.UTC)
	payload := DayEntryInput{Flow: "none", SymptomIDs: []uint{}}

	seed := func() {
		t.Helper()
		if err := database.Where("user_id = ?", user.ID).Delete(&models.DailyLog{}).Error; err != nil {
			t.Fatalf("reset days: %v", err)
		}
		row := models.DailyLog{UserID: user.ID, Date: day, IsPeriod: true, Flow: models.FlowNone, Notes: "stored", SymptomIDs: []uint{}}
		if err := database.Create(&row).Error; err != nil {
			t.Fatalf("seed day: %v", err)
		}
	}

	operations := map[string]func(service *DayService) error{
		"full write": func(service *DayService) error {
			_, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, payload, &PageDayShown{Sent: "a.b.c"}, now, time.UTC)
			return err
		},
		"partial write": func(service *DayService) error {
			_, err := service.PatchDayEntryWithAutoFillAt(ctx, user.ID, day, payload, DayEntryFields{IsPeriod: true}, DayEntryBase{Shown: &PageDayShown{Sent: "a.b.c"}}, now, time.UTC)
			return err
		},
		"delete": func(service *DayService) error {
			return service.DeleteShownDayEntry(ctx, user.ID, day, "a.b.c", now, time.UTC)
		},
	}
	for name, operation := range operations {
		for _, read := range []string{"history", "day", "settings"} {
			for nth := 1; nth <= 8; nth++ {
				// The stored day is a period day the sent value does not
				// match, so every operation here is one to refuse.
				seed()
				fault := &shownReadFault{read: read, remaining: nth}
				service := NewDayService(shownFaultLogs{repositories.DailyLogs, fault}, shownFaultUsers{repositories.Users, fault})
				if err := operation(service); err == nil {
					t.Errorf("%s: went through with read %d of the %s failing", name, nth, read)
				}
				var rows []models.DailyLog
				if err := database.Where("user_id = ?", user.ID).Find(&rows).Error; err != nil || len(rows) != 1 || !rows[0].IsPeriod {
					t.Errorf("%s: read %d of the %s failing wrote: %d rows (%v)", name, nth, read, len(rows), err)
				}
			}
		}
	}

	// An accepted save over the shown day is never answered without the next
	// value: failing to read it fails the save.
	for nth := 1; nth <= 8; nth++ {
		seed()
		logs, err := repositories.DailyLogs.ListByUser(ctx, user.ID)
		if err != nil {
			t.Fatalf("list days: %v", err)
		}
		entry, _, err := repositories.DailyLogs.FindByUserAndDayRange(ctx, user.ID, day, day.AddDate(0, 0, 1))
		if err != nil {
			t.Fatalf("fetch day: %v", err)
		}
		page := PageDayShown{Sent: DayShownFor(&user, logs, entry, day, now, time.UTC).String()}
		fault := &shownReadFault{read: "history", remaining: nth}
		service := NewDayService(shownFaultLogs{repositories.DailyLogs, fault}, repositories.Users)
		_, err = service.PatchDayEntryWithAutoFillAt(ctx, user.ID, day, DayEntryInput{Mood: 3}, DayEntryFields{Mood: true}, DayEntryBase{Shown: &page}, now, time.UTC)
		if err == nil && page.Next == "" {
			t.Errorf("save accepted without the next value, history read %d failing", nth)
		}
	}
}

func TestAShownDayRefusalOnAFullWriteAndADamagedValue(t *testing.T) {
	ctx := context.Background()
	service, database := newDayServiceIntegration(t)
	user := createDayServiceTestUser(t, database, "shown-full@example.com")
	now := time.Now().UTC()
	day := CalendarDay(now.AddDate(0, 0, -30), time.UTC)
	period := DayEntryInput{IsPeriod: true, Flow: "none", SymptomIDs: []uint{}}
	if _, err := service.UpsertDayEntryWithAutoFillAt(ctx, user.ID, day, period, now, time.UTC); err != nil {
		t.Fatalf("seed day: %v", err)
	}
	logs, err := service.logs.ListByUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	entry, err := service.FetchLogByDate(ctx, user.ID, day, time.UTC)
	if err != nil {
		t.Fatalf("fetch day: %v", err)
	}
	shown := DayShownFor(&user, logs, entry, day, now, nil)
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", user.ID).Update("cycle_start", true).Error; err != nil {
		t.Fatalf("mark elsewhere: %v", err)
	}

	// Content seen as current, the un-tick question not: the box is asked again.
	current, err := service.dayShownNow(ctx, user.ID, day, now, time.UTC)
	if err != nil {
		t.Fatalf("fingerprint: %v", err)
	}
	page := PageDayShown{Sent: DayShown{Content: current.Content, PeriodOff: shown.PeriodOff, Details: current.Details}.String()}
	untick := DayEntryInput{Flow: "none", SymptomIDs: []uint{}}
	if _, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, untick, &page, now, nil); !errors.Is(err, ErrDayPeriodOffChanged) {
		t.Fatalf("outdated un-tick by a full write: %v", err)
	}

	// A day with no row yet is written as usual from a page that shows it.
	empty := day.AddDate(0, 0, -10)
	logs, err = service.logs.ListByUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	blank := PageDayShown{Sent: DayShownFor(&user, logs, models.DailyLog{}, empty, now, time.UTC).String()}
	if _, err := service.UpsertShownDayEntryAt(ctx, user.ID, empty, untick, &blank, now, time.UTC); err != nil {
		t.Fatalf("full write of a day with no row: %v", err)
	}

	invalid := DayEntryInput{Flow: "bogus"}
	if _, err := service.UpsertShownDayEntryAt(ctx, user.ID, day, invalid, &page, now, time.UTC); !errors.Is(err, ErrInvalidDayFlow) {
		t.Fatalf("invalid flow: %v", err)
	}
	if err := service.DeleteShownDayEntry(ctx, user.ID, day, "damaged", now, time.UTC); !errors.Is(err, ErrDayDeleteChanged) {
		t.Fatalf("delete with a damaged value: %v", err)
	}
	if got := ShownDigest(make(chan int)); got != "" {
		t.Fatalf("content that cannot be encoded gave the fingerprint %q", got)
	}
}
