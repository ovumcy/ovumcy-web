package services

import (
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A page's save is checked twice before it is written: against what is stored
// now, and, once that holds, for a period that fits the cycle beside it.
func TestMR4SettlingAPagesCycleSettings(t *testing.T) {
	shown := 5
	settle := func(storedPeriod int, period int) error {
		update := CycleSettingsUpdate{Present: CycleSettingsMembers{PeriodLength: true}, PeriodLength: period, Base: CycleSettingsBase{PeriodLength: &shown}}
		return settleCycleSettings(&update, models.User{CycleLength: 20, PeriodLength: storedPeriod})
	}
	if err := settle(5, 6); err != nil {
		t.Errorf("a length that fits: %v", err)
	}
	if err := settle(4, 6); !errors.Is(err, ErrSettingsChangedSinceShown) {
		t.Errorf("a length stored since: %v", err)
	}
	if err := settle(5, 14); !errors.Is(err, ErrSettingsPeriodLengthIncompatible) {
		t.Errorf("a length the stored cycle has no room for: %v", err)
	}
}

// A partial save states the start with a date. A blank one says nothing about
// it, and must not reach the stored start.
func TestMR4OnlyADateInAPatchStatesTheStart(t *testing.T) {
	shown := "2026-02-08"
	for raw, want := range map[string]bool{"2026-02-10": true, "": false, "  ": false} {
		resolved := NewSettingsService(nil).ResolveCycleSettingsPatch(&models.User{CycleLength: 28, PeriodLength: 5}, CycleSettingsPatch{LastPeriodStart: &raw, LastPeriodStartShown: &shown})
		if resolved.LastPeriodStartSet != want || (resolved.LastPeriodStartShown != nil) != want {
			t.Errorf("%q: the start is stated: %t, want %t", raw, resolved.LastPeriodStartSet, want)
		}
	}
}
