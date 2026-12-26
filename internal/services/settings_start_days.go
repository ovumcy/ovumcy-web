package services

import (
	"context"
	"errors"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ErrSettingsStartDaysChanged refuses a correction of the period start that
// would remove or un-mark a day of the old start which is no longer what it was
// when the page was rendered. Nothing is written.
var ErrSettingsStartDaysChanged = errors.New("days at the old period start changed since they were shown")

// startDaysShown fingerprints what a correction of the stored start would take
// away around it: the old start's mark, its row when that would be left bare,
// and the run its own fill wrote (planPeriodStartMove). The run is read over the
// longest period, not the stored length, so a saved setting does not change it.
// The render and the write that checks it both call this. logs may come without
// the text of the notes.
func startDaysShown(logs []models.DailyLog, storedStart *time.Time) string {
	content := struct {
		Start     string
		Marked    bool
		Uncertain bool
		Bare      bool
		Filled    []string
	}{Start: storedPeriodStartKey(storedStart)}
	if content.Start == "" {
		return ShownDigest(content)
	}
	start := dateOnly(*storedStart)
	for _, entry := range logs {
		if CalendarDayKey(dateOnly(entry.Date)) != content.Start {
			continue
		}
		content.Marked, content.Uncertain = entry.CycleStart, entry.IsUncertain
		content.Bare = isBareLoggedStartDay(entry)
		break
	}
	for _, entry := range oldStartFillRun(logs, start, filledRunLimit+1, nil) {
		content.Filled = append(content.Filled, CalendarDayKey(dateOnly(entry.Date)))
	}
	return ShownDigest(content)
}

// PageStartDays is the fingerprint a cycle settings save carries of the days at
// the old start, and what its page holds after the save.
type PageStartDays struct {
	Sent string
	// Next is set by a save whose page showed the days as they were: the same
	// form can correct the start again without a reload.
	Next string
}

// StartDaysShown is startDaysShown over the owner's stored days, for the
// Settings page. It is empty where no day-log reader is wired.
func (service *SettingsService) StartDaysShown(ctx context.Context, userID uint, storedStart *time.Time) (string, error) {
	if service.dayLogs == nil {
		return "", nil
	}
	logs, err := service.dayLogs.FetchAllLogsForUser(ctx, userID)
	if err != nil {
		return "", err
	}
	return startDaysShown(logs, storedStart), nil
}

// saveCycleSettingsShowing is saveCycleSettings for a page that says what it was
// shown of the days at the old start. A caller that does not say which start it
// was shown gives an instruction, which nothing it saw is held against.
func (service *SettingsService) saveCycleSettingsShowing(ctx context.Context, userID uint, settings CycleSettingsUpdate) error {
	page := settings.StartDays
	if page == nil || page.Sent == "" || settings.LastPeriodStartShown == nil || service.dayLogs == nil {
		return service.saveCycleSettings(ctx, userID, settings)
	}
	stored, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return err
	}
	current, err := service.StartDaysShown(ctx, userID, stored.LastPeriodStart)
	if err != nil {
		return err
	}
	settings.startDaysHold = page.Sent == current
	settings.startDaysJudged = true
	if err := service.saveCycleSettings(ctx, userID, settings); err != nil || !settings.startDaysHold {
		return err
	}
	stored, err = service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return err
	}
	page.Next, err = service.StartDaysShown(ctx, userID, stored.LastPeriodStart)
	return err
}
