package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A history that supports no statement gives the page no statements section.
func TestMR4APageWithoutStatementsHasNoStatementsSection(t *testing.T) {
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	start := now.AddDate(0, 0, -8).Truncate(24 * time.Hour)
	logs := []models.DailyLog{{UserID: 7, Date: start, IsPeriod: true, CycleStart: true}}
	service := NewStatsService(&stubStatsDayReader{logsForRange: logs, logsForAll: logs}, &stubStatsSymptomReader{})
	user := &models.User{ID: 7, Role: models.RoleOwner, CycleLength: 28, PeriodLength: 5, LastPeriodStart: &start}

	page, err := service.BuildStatsPageViewData(context.Background(), user, "en", "Cycle %d", now, time.UTC, 12)
	if err != nil {
		t.Fatalf("BuildStatsPageViewData: %v", err)
	}
	if len(page.Statements) != 0 || page.HasStatements {
		t.Fatalf("statements = %+v, section shown = %t; want none and no section", page.Statements, page.HasStatements)
	}
}
