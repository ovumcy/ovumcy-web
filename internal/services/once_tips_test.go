package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// onceTipRecordingRepo records the one UpdateByID call MarkOnceTipShown makes;
// every other repository method stays the embedded nil and panics if reached.
type onceTipRecordingRepo struct {
	SettingsUserRepository
	userID  uint
	updates map[string]any
	calls   int
	err     error
}

func (repo *onceTipRecordingRepo) UpdateByID(_ context.Context, userID uint, updates map[string]any) error {
	repo.calls++
	repo.userID = userID
	repo.updates = updates
	return repo.err
}

func TestPendingOnceTipsForANilUserHasNone(t *testing.T) {
	if got := PendingOnceTipsFor(nil); got != (PendingOnceTips{}) {
		t.Fatalf("PendingOnceTipsFor(nil) = %+v, want none pending", got)
	}
	got := PendingOnceTipsFor(&models.User{ShownSexSettingsTip: true})
	want := PendingOnceTips{DashboardFirstTour: true, SexSectionSettings: false, CervicalMucusExplainer: true}
	if got != want {
		t.Fatalf("PendingOnceTipsFor = %+v, want %+v", got, want)
	}
}

func TestMarkOnceTipShownWritesExactlyTheTipsOwnColumn(t *testing.T) {
	cases := map[string]string{
		OnceTipDashboardFirstTour:     "shown_dashboard_tour_tip",
		OnceTipSexSectionSettings:     "shown_sex_settings_tip",
		OnceTipCervicalMucusExplainer: "shown_cervical_mucus_tip",
	}
	for tip, column := range cases {
		repo := &onceTipRecordingRepo{}
		if err := NewSettingsService(repo).MarkOnceTipShown(context.Background(), 7, tip); err != nil {
			t.Fatalf("%s: %v", tip, err)
		}
		if repo.calls != 1 || repo.userID != 7 || len(repo.updates) != 1 || repo.updates[column] != true {
			t.Fatalf("%s: wrote %+v for user %d in %d call(s), want {%s: true} for user 7", tip, repo.updates, repo.userID, repo.calls, column)
		}
	}
}

func TestMarkOnceTipShownRefusesAnUnknownTipAndPassesAStoreErrorThrough(t *testing.T) {
	repo := &onceTipRecordingRepo{}
	if err := NewSettingsService(repo).MarkOnceTipShown(context.Background(), 7, "shown_period_tip"); !errors.Is(err, ErrUnknownOnceTip) {
		t.Fatalf("unknown tip: got %v, want ErrUnknownOnceTip", err)
	}
	if repo.calls != 0 {
		t.Fatalf("an unknown tip reached the store (%d call(s))", repo.calls)
	}

	storeErr := errors.New("store down")
	failing := &onceTipRecordingRepo{err: storeErr}
	if err := NewSettingsService(failing).MarkOnceTipShown(context.Background(), 7, OnceTipCervicalMucusExplainer); !errors.Is(err, storeErr) {
		t.Fatalf("store failure: got %v, want it passed through", err)
	}
}
