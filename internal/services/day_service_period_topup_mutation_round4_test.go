package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The stored start is where the owner says the period began. Ticking that day
// opens the period and continues none, so the empty days between it and a lone
// earlier period day stay empty.
func TestMR4TickingTheStoredStartFillsNoDayBeforeIt(t *testing.T) {
	service, logs, users := newTopUpService(true, 5)
	start := topUpDay(13)
	users.settings.LastPeriodStart = &start
	seedTopUpRow(logs, 10, models.DailyLog{IsPeriod: true, Flow: models.FlowMedium})

	markTopUpPeriodDay(t, service, 13, 13)

	requireTopUpPeriodRow(t, logs, 13)
	requireTopUpNoRow(t, logs, 11, 12)
}
