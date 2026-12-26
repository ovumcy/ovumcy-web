package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestApplyTrackingSettings(t *testing.T) {
	service := NewSettingsService(nil)
	user := &models.User{
		TrackBBT:           false,
		TrackCervicalMucus: false,
		HideSexChip:        false,
		HideCycleFactors:   false,
		HideNotesField:     false,
		TemperatureUnit:    "",
	}

	// The three section toggles arrive positive: "not shown" is what the
	// inverted columns store as hidden.
	service.ApplyTrackingSettings(user, TrackingSettingsUpdate{
		TrackBBT:           true,
		TrackCervicalMucus: true,
		Visibility: TrackingVisibility{
			ShowSexChip:      false,
			ShowCycleFactors: false,
			ShowNotesField:   false,
		},
		TemperatureUnit: TemperatureUnitFahrenheit,
	})

	if !user.TrackBBT {
		t.Fatal("expected TrackBBT to be enabled")
	}
	if !user.TrackCervicalMucus {
		t.Fatal("expected TrackCervicalMucus to be enabled")
	}
	if !user.HideSexChip {
		t.Fatal("expected HideSexChip to be enabled")
	}
	if !user.HideCycleFactors {
		t.Fatal("expected HideCycleFactors to be enabled")
	}
	if !user.HideNotesField {
		t.Fatal("expected HideNotesField to be enabled")
	}
	if user.TemperatureUnit != TemperatureUnitFahrenheit {
		t.Fatalf("expected TemperatureUnit=%q, got %q", TemperatureUnitFahrenheit, user.TemperatureUnit)
	}
}

func TestSaveTrackingSettings(t *testing.T) {
	repo := &stubSettingsTrackingUserRepo{}
	service := NewSettingsService(repo)

	_, err := service.SaveTrackingSettings(context.Background(), 42, TrackingSettingsUpdate{
		TrackBBT:           true,
		TrackCervicalMucus: true,
		Visibility: TrackingVisibility{
			ShowSexChip:      false,
			ShowCycleFactors: false,
			ShowNotesField:   false,
		},
		TemperatureUnit: TemperatureUnitFahrenheit,
	})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if repo.updatedUserID != 42 {
		t.Fatalf("expected updated user id 42, got %d", repo.updatedUserID)
	}
	if repo.updates["track_bbt"] != true {
		t.Fatalf("expected track_bbt=true, got %#v", repo.updates["track_bbt"])
	}
	if repo.updates["track_cervical_mucus"] != true {
		t.Fatalf("expected track_cervical_mucus=true, got %#v", repo.updates["track_cervical_mucus"])
	}
	if repo.updates["hide_sex_chip"] != true {
		t.Fatalf("expected hide_sex_chip=true, got %#v", repo.updates["hide_sex_chip"])
	}
	if repo.updates["hide_cycle_factors"] != true {
		t.Fatalf("expected hide_cycle_factors=true, got %#v", repo.updates["hide_cycle_factors"])
	}
	if repo.updates["hide_notes_field"] != true {
		t.Fatalf("expected hide_notes_field=true, got %#v", repo.updates["hide_notes_field"])
	}
	if repo.updates["temperature_unit"] != TemperatureUnitFahrenheit {
		t.Fatalf("expected temperature_unit=%q, got %#v", TemperatureUnitFahrenheit, repo.updates["temperature_unit"])
	}
}

func TestSaveTrackingSettingsPropagatesUpdateError(t *testing.T) {
	repo := &stubSettingsTrackingUserRepo{updateErr: errors.New("write failed")}
	service := NewSettingsService(repo)

	if _, err := service.SaveTrackingSettings(context.Background(), 42, TrackingSettingsUpdate{}); err == nil {
		t.Fatal("expected update error")
	}
}

type stubSettingsTrackingUserRepo struct {
	updatedUserID             uint
	updates                   map[string]any
	updateErr                 error
	reminderCalls             int
	reminderUpdatedUserID     uint
	reminderLeadDaysPersisted int
	reminderErr               error
	// Interface-language write: languageRowMatched is what the repository
	// reports back, so a test can drive the zero-row outcome an account deleted
	// mid-request produces. It defaults to false, so a test asserting a
	// successful save has to say so explicitly.
	languageCalls         int
	languageUpdatedUserID uint
	languagePersisted     string
	languageRowMatched    bool
	languageErr           error
}

func (stub *stubSettingsTrackingUserRepo) UpdateDisplayName(context.Context, uint, string) error {
	return nil
}

// UpdateCycleSettingsMovingPeriodStart records the column half exactly as
// UpdateByID does: a save that moves the start writes the same columns.
func (stub *stubSettingsTrackingUserRepo) UpdateCycleSettingsMovingPeriodStart(_ context.Context, userID uint, updates map[string]any, _ models.PeriodStartMove) error {
	stub.updatedUserID = userID
	stub.updates = updates
	return stub.updateErr
}

func (stub *stubSettingsTrackingUserRepo) UpdateUserTimezone(context.Context, uint, string) error {
	return nil
}

func (stub *stubSettingsTrackingUserRepo) UpdateInterfaceLanguage(_ context.Context, userID uint, language string) (bool, error) {
	stub.languageCalls++
	stub.languageUpdatedUserID = userID
	stub.languagePersisted = language
	return stub.languageRowMatched, stub.languageErr
}

func (stub *stubSettingsTrackingUserRepo) UpdateReminderLeadDays(_ context.Context, userID uint, leadDays int) error {
	stub.reminderCalls++
	stub.reminderUpdatedUserID = userID
	stub.reminderLeadDaysPersisted = leadDays
	return stub.reminderErr
}

func (stub *stubSettingsTrackingUserRepo) UpdatePasswordAndRevokeSessions(context.Context, uint, int, string, bool) error {
	return nil
}

func (stub *stubSettingsTrackingUserRepo) UpdatePasswordRecoveryCodeAndRevokeSessions(_ context.Context, _ uint, _ int, _ string, _ string, _ bool, beforeCommit func(sessionVersion int) error) error {
	if beforeCommit != nil {
		return beforeCommit(1)
	}
	return nil
}

func (stub *stubSettingsTrackingUserRepo) UpdateByID(ctx context.Context, userID uint, updates map[string]any) error {
	stub.updatedUserID = userID
	stub.updates = updates
	return stub.updateErr
}

func (stub *stubSettingsTrackingUserRepo) LoadSettingsByID(context.Context, uint) (models.User, error) {
	return models.User{}, nil
}

func (stub *stubSettingsTrackingUserRepo) ClearAllDataAndResetSettings(context.Context, uint, int) error {
	return nil
}

func (stub *stubSettingsTrackingUserRepo) DeleteAccountFromAuthSessionVersion(context.Context, uint, int) error {
	return nil
}

func (stub *stubSettingsTrackingUserRepo) ReplaceUserTimezone(context.Context, uint, string, string) (bool, error) {
	return true, nil
}

func (stub *stubSettingsTrackingUserRepo) ReplaceDisplayName(context.Context, uint, []string, string) (bool, error) {
	return true, nil
}

func (stub *stubSettingsTrackingUserRepo) ReplaceInterfaceLanguage(context.Context, uint, []string, string) (bool, error) {
	return true, nil
}
