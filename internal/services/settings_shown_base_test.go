package services

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var errShownSettings = errors.New("settings storage unavailable")

// shownSettingsUsers stores one owner; readErr and writeErr fail its calls.
type shownSettingsUsers struct {
	*stubSettingsTrackingUserRepo
	stored   models.User
	readErr  error
	writeErr error
	writes   int
}

func newShownSettingsUsers(stored models.User) *shownSettingsUsers {
	return &shownSettingsUsers{stubSettingsTrackingUserRepo: &stubSettingsTrackingUserRepo{}, stored: stored}
}

func (users *shownSettingsUsers) LoadSettingsByID(context.Context, uint) (models.User, error) {
	return users.stored, users.readErr
}

func (users *shownSettingsUsers) UpdateByID(_ context.Context, _ uint, updates map[string]any) error {
	users.writes++
	users.updates = updates
	return users.writeErr
}

func (users *shownSettingsUsers) UpdateReminderLeadDays(_ context.Context, _ uint, leadDays int) error {
	users.writes++
	if users.writeErr == nil {
		users.stored.ReminderLeadDays = leadDays
	}
	return users.writeErr
}

func (users *shownSettingsUsers) replace(stored *string, from []string, value string) (bool, error) {
	if users.writeErr != nil {
		return false, users.writeErr
	}
	for _, candidate := range from {
		if candidate == *stored {
			users.writes++
			*stored = value
			return true, nil
		}
	}
	return false, nil
}

func (users *shownSettingsUsers) ReplaceDisplayName(_ context.Context, _ uint, from []string, name string) (bool, error) {
	return users.replace(&users.stored.DisplayName, from, name)
}

func (users *shownSettingsUsers) ReplaceInterfaceLanguage(_ context.Context, _ uint, from []string, language string) (bool, error) {
	return users.replace(&users.stored.InterfaceLanguage, from, language)
}

func TestSettleShownSetting(t *testing.T) {
	shown := func(value string) *string { return &value }
	cases := map[string]struct {
		base         *string
		sent, stored string
		write        bool
		err          error
	}{
		"no base writes as sent":         {nil, "a", "b", true, nil},
		"untouched is left as stored":    {shown("a"), "a", "b", false, nil},
		"changed on the page":            {shown("a"), "b", "a", true, nil},
		"changed to the same both sides": {shown("a"), "b", "b", true, nil},
		"changed differently both sides": {shown("a"), "b", "c", false, ErrSettingsChangedSinceShown},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			write, err := settleShownSetting(tc.base, tc.sent, tc.stored)
			if write != tc.write || !errors.Is(err, tc.err) {
				t.Fatalf("got write=%t err=%v, want write=%t err=%v", write, err, tc.write, tc.err)
			}
		})
	}
}

func TestSaveShownDisplayName(t *testing.T) {
	ctx := context.Background()
	users := newShownSettingsUsers(models.User{DisplayName: "Ann"})
	service := NewSettingsService(users)

	if err := service.SaveShownDisplayName(ctx, 1, "Bea", "Eve"); !errors.Is(err, ErrSettingsChangedSinceShown) || users.stored.DisplayName != "Ann" {
		t.Fatalf("a name stored since: err=%v stored=%q", err, users.stored.DisplayName)
	}
	if err := service.SaveShownDisplayName(ctx, 1, "  Ann ", "Eve"); err != nil || users.stored.DisplayName != "Eve" {
		t.Fatalf("a base as it was sent: err=%v stored=%q", err, users.stored.DisplayName)
	}
	users.writeErr = errShownSettings
	if err := service.SaveShownDisplayName(ctx, 1, "Eve", "Ann"); !errors.Is(err, errShownSettings) {
		t.Fatalf("a failed write: err=%v", err)
	}
}

func TestSaveShownInterfaceLanguage(t *testing.T) {
	ctx := context.Background()
	english, russian := "en", "ru"
	cases := map[string]struct {
		stored, language string
		base             InterfaceLanguageBase
		chosen           bool
		want             string
		err              error
	}{
		"left as shown":                {"ru", "en", InterfaceLanguageBase{Shown: &english}, false, "ru", nil},
		"left as shown, none stored":   {"", "en", InterfaceLanguageBase{Shown: &english}, true, "en", nil},
		"picked":                       {"en", "de", InterfaceLanguageBase{Shown: &english, Stored: &english}, true, "de", nil},
		"picked beside another stored": {"ru", "de", InterfaceLanguageBase{Shown: &english, Stored: &russian}, true, "de", nil},
		"picked on both sides":         {"fr", "de", InterfaceLanguageBase{Shown: &english, Stored: &russian}, false, "fr", ErrSettingsChangedSinceShown},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			users := newShownSettingsUsers(models.User{InterfaceLanguage: tc.stored})
			chosen, err := NewSettingsService(users).SaveShownInterfaceLanguage(ctx, 1, tc.language, tc.base)
			if chosen != tc.chosen || !errors.Is(err, tc.err) || users.stored.InterfaceLanguage != tc.want {
				t.Fatalf("got chosen=%t err=%v stored=%q", chosen, err, users.stored.InterfaceLanguage)
			}
		})
	}

	users := newShownSettingsUsers(models.User{InterfaceLanguage: "en"})
	users.writeErr = errShownSettings
	if _, err := NewSettingsService(users).SaveShownInterfaceLanguage(ctx, 1, "de", InterfaceLanguageBase{Shown: &english}); !errors.Is(err, errShownSettings) {
		t.Fatalf("a failed write: err=%v", err)
	}
}

func TestSaveShownReminderLeadDays(t *testing.T) {
	ctx := context.Background()
	users := newShownSettingsUsers(models.User{ReminderLeadDays: 7})
	service := NewSettingsService(users)

	if err := service.SaveShownReminderLeadDays(ctx, 1, 7, MaxReminderLeadDays+1); !errors.Is(err, ErrReminderLeadDaysOutOfRange) {
		t.Fatalf("out of range: err=%v", err)
	}
	if err := service.SaveShownReminderLeadDays(ctx, 1, 3, 3); !errors.Is(err, ErrSettingsChangedSinceShown) {
		t.Fatalf("a value stored since: err=%v", err)
	}
	if err := service.SaveShownReminderLeadDays(ctx, 1, 3, 7); err != nil || users.writes != 0 {
		t.Fatalf("the stored value: err=%v writes=%d", err, users.writes)
	}
	if err := service.SaveShownReminderLeadDays(ctx, 1, 7, 5); err != nil || users.stored.ReminderLeadDays != 5 {
		t.Fatalf("a change: err=%v stored=%d", err, users.stored.ReminderLeadDays)
	}
	users.readErr = errShownSettings
	if err := service.SaveShownReminderLeadDays(ctx, 1, 5, 4); !errors.Is(err, errShownSettings) || users.stored.ReminderLeadDays != 5 {
		t.Fatalf("a failed read: err=%v stored=%d", err, users.stored.ReminderLeadDays)
	}
}

// A save that says what the page showed must not go through when the stored
// values cannot be read, nor write what the page left alone.
func TestAShownTrackingOrCycleSaveReadsWhatIsStored(t *testing.T) {
	ctx := context.Background()
	no, length := false, 28
	unit, weekStart := "c", "sunday"
	saves := map[string]func(service *SettingsService) error{
		"tracking": func(service *SettingsService) error {
			_, err := service.SaveTrackingSettings(ctx, 1, TrackingSettingsUpdate{
				TemperatureUnit: unit, WeekStartsOn: weekStart,
				Base: TrackingSettingsBase{TrackBBT: &no, TrackLHTest: &no, TrackCervicalMucus: &no, TrackBBTDetails: &no,
					ShowSexChip: &no, ShowCycleFactors: &no, ShowNotesField: &no, ShowHistoricalPhases: &no,
					TemperatureUnit: &unit, WeekStartsOn: &weekStart},
			})
			return err
		},
		"cycle": func(service *SettingsService) error {
			return service.SaveCycleSettings(ctx, 1, CycleSettingsUpdate{Present: CycleSettingsMembers{CycleLength: true}, CycleLength: length,
				Base: CycleSettingsBase{CycleLength: &length}})
		},
	}
	for name, save := range saves {
		t.Run(name, func(t *testing.T) {
			users := newShownSettingsUsers(models.User{TrackBBT: true, CycleLength: 31, PeriodLength: 5})
			if err := save(NewSettingsService(users)); err != nil || users.writes != 0 {
				t.Fatalf("an untouched page: err=%v writes=%d", err, users.writes)
			}
			users.readErr = errShownSettings
			if err := save(NewSettingsService(users)); !errors.Is(err, errShownSettings) || users.writes != 0 {
				t.Fatalf("a failed read: err=%v writes=%d", err, users.writes)
			}
		})
	}
}

// Every member changed on the page reaches its own column, a section in its
// stored, inverted spelling.
func TestAShownTrackingSaveWritesEveryChangedColumn(t *testing.T) {
	no, unit, weekStart := false, "c", "sunday"
	users := newShownSettingsUsers(models.User{TemperatureUnit: "c", WeekStartsOn: "sunday", HideSexChip: true, HideCycleFactors: true, HideNotesField: true})
	saved, err := NewSettingsService(users).SaveTrackingSettings(context.Background(), 1, TrackingSettingsUpdate{
		TrackBBT: true, TemperatureUnit: "f", TrackCervicalMucus: true, TrackLHTest: true, TrackBBTDetails: true,
		Visibility:           TrackingVisibility{ShowSexChip: true, ShowCycleFactors: true, ShowNotesField: true},
		ShowHistoricalPhases: true, WeekStartsOn: "monday",
		Base: TrackingSettingsBase{TrackBBT: &no, TrackLHTest: &no, TrackCervicalMucus: &no, TrackBBTDetails: &no,
			ShowSexChip: &no, ShowCycleFactors: &no, ShowNotesField: &no, ShowHistoricalPhases: &no,
			TemperatureUnit: &unit, WeekStartsOn: &weekStart},
	})
	if err != nil || !saved.TrackBBT || !saved.Visibility.ShowNotesField {
		t.Fatalf("save: err=%v saved=%+v", err, saved)
	}
	want := map[string]any{
		"track_bbt": true, "temperature_unit": "f", "track_cervical_mucus": true, "track_lh_test": true, "track_bbt_details": true,
		"hide_sex_chip": false, "hide_cycle_factors": false, "hide_notes_field": false,
		"show_historical_phases": true, "week_starts_on": "monday",
	}
	if !maps.Equal(users.updates, want) {
		t.Fatalf("columns written: %v, want %v", users.updates, want)
	}
}
