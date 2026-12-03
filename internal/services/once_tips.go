package services

import (
	"context"
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The once-tips a page shows a single time per account. The id is what the
// page names the tip by (data-once-tip) and what the client posts back.
const (
	OnceTipDashboardFirstTour     = "dashboard-first-tour"
	OnceTipSexSectionSettings     = "sex-section-settings"
	OnceTipCervicalMucusExplainer = "cervical-mucus-explainer"
)

// ErrUnknownOnceTip refuses a tip id outside the fixed set: the id selects a
// column, so nothing a request names reaches the UPDATE unmapped.
var ErrUnknownOnceTip = errors.New("unknown once tip")

// PendingOnceTips is which once-tips a page rendered for user may still reveal.
type PendingOnceTips struct {
	DashboardFirstTour     bool
	SexSectionSettings     bool
	CervicalMucusExplainer bool
}

// PendingOnceTipsFor reads the pending set off the account row. A nil user
// (no session) has none.
func PendingOnceTipsFor(user *models.User) PendingOnceTips {
	if user == nil {
		return PendingOnceTips{}
	}
	return PendingOnceTips{
		DashboardFirstTour:     !user.ShownDashboardTourTip,
		SexSectionSettings:     !user.ShownSexSettingsTip,
		CervicalMucusExplainer: !user.ShownCervicalMucusTip,
	}
}

// MarkOnceTipShown records that userID has been shown tip. Idempotent: a tip
// already marked is written to the same value. The write is scoped to userID
// by the repository (a zero id is refused there). Each tip maps to a literal
// one-column update so the posture sweeps over UpdateByID callers can read the
// keys; a column chosen at runtime is what they refuse.
func (service *SettingsService) MarkOnceTipShown(ctx context.Context, userID uint, tip string) error {
	switch tip {
	case OnceTipDashboardFirstTour, OnceTipSexSectionSettings, OnceTipCervicalMucusExplainer:
	default:
		return ErrUnknownOnceTip
	}
	// The flags are users columns clear-data resets.
	return service.withinOwnerSession(ctx, userID, func(txService *SettingsService) error {
		switch tip {
		case OnceTipDashboardFirstTour:
			return txService.users.UpdateByID(ctx, userID, map[string]any{"shown_dashboard_tour_tip": true})
		case OnceTipSexSectionSettings:
			return txService.users.UpdateByID(ctx, userID, map[string]any{"shown_sex_settings_tip": true})
		default:
			return txService.users.UpdateByID(ctx, userID, map[string]any{"shown_cervical_mucus_tip": true})
		}
	})
}
