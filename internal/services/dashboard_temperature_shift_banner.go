package services

import (
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// DashboardTemperatureShiftBanner describes a confirmed thermal shift after the
// fact (WEB-578): the first elevated day and how many readings since then
// stayed above the coverline. It is a statement about recorded temperatures —
// never a fertility status, never a projection — and renders beside the page's
// estimate qualifier and medical disclaimer.
type DashboardTemperatureShiftBanner struct {
	Show          bool
	Since         time.Time
	ReadingsAbove int
}

// BuildDashboardTemperatureShiftBanner shows the banner exactly where the
// dashboard names a confirmed ovulation day: both read
// ConfirmedCurrentCycleShift, whose gate is the confirmed day's own.
func BuildDashboardTemperatureShiftBanner(user *models.User, logs []models.DailyLog, stats CycleStats, today time.Time, location *time.Location) DashboardTemperatureShiftBanner {
	if !IsOwnerUser(user) {
		return DashboardTemperatureShiftBanner{}
	}
	shift, ok := ConfirmedCurrentCycleShift(user, logs, stats, today, location)
	if !ok {
		return DashboardTemperatureShiftBanner{}
	}
	return DashboardTemperatureShiftBanner{
		Show:          true,
		Since:         shift.FirstHighDate,
		ReadingsAbove: shift.ReadingsAboveCoverline,
	}
}
