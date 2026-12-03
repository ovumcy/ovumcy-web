package services

import (
	"context"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Cycle starts on day 0, 28, 63 and 91: three completed cycles (28, 35, 28
// days) and a running fourth. Sex days sit in each completed cycle, one in the
// running cycle and one before the first start; only the completed ones count.
func sexActivityInsightLogs(t *testing.T, userID uint) ([]models.DailyLog, time.Time) {
	t.Helper()
	origin := mustParseStatsServiceDay(t, "2026-01-01")
	day := func(offset int) time.Time { return origin.AddDate(0, 0, offset) }
	logs := []models.DailyLog{
		{UserID: userID, Date: day(-5), SexActivity: models.SexActivityUnprotected},
		{UserID: userID, Date: day(0), IsPeriod: true, CycleStart: true},
		{UserID: userID, Date: day(2), SexActivity: models.SexActivityProtected},
		{UserID: userID, Date: day(28), IsPeriod: true, CycleStart: true},
		{UserID: userID, Date: day(37), SexActivity: models.SexActivityUnprotected},
		{UserID: userID, Date: day(58), SexActivity: models.SexActivityUnprotected},
		{UserID: userID, Date: day(63), IsPeriod: true, CycleStart: true},
		{UserID: userID, Date: day(78), SexActivity: models.SexActivityProtected},
		{UserID: userID, Date: day(80), SexActivity: models.SexActivityNone},
		{UserID: userID, Date: day(91), IsPeriod: true, CycleStart: true},
		{UserID: userID, Date: day(93), SexActivity: models.SexActivityProtected},
	}
	return logs, day(95)
}

func sexActivityOwner(id uint) *models.User {
	return &models.User{ID: id, Role: models.RoleOwner, CycleLength: 28, PeriodLength: 5}
}

func buildSexActivityInsightForTest(user *models.User, logs []models.DailyLog, now time.Time) (StatsSexActivityInsight, bool) {
	return BuildSexActivityInsight(user, logs, time.UTC, BoundaryContextFor(user, now))
}

func TestSexActivityInsightCountsLoggedDaysByCycleDayInCompletedCyclesOnly(t *testing.T) {
	user := sexActivityOwner(7)
	logs, now := sexActivityInsightLogs(t, user.ID)

	insight, ok := buildSexActivityInsightForTest(user, logs, now)
	if !ok {
		t.Fatal("insight withheld with three completed cycles and four logged days")
	}
	if insight.CycleCount != 3 || insight.TotalDays != 4 || insight.ProtectedDays != 2 || insight.UnprotectedDays != 2 {
		t.Fatalf("totals = cycles %d, days %d, protected %d, unprotected %d; want 3, 4, 2, 2",
			insight.CycleCount, insight.TotalDays, insight.ProtectedDays, insight.UnprotectedDays)
	}

	want := []StatsSexActivityBucket{
		{DayStart: 1, DayEnd: 7, Protected: 1, Total: 1, Percentage: 25},
		{DayStart: 8, DayEnd: 14, Unprotected: 1, Total: 1, Percentage: 25},
		{DayStart: 15, DayEnd: 21, Protected: 1, Total: 1, Percentage: 25},
		{DayStart: 22, DayEnd: 28},
		{DayStart: 29, Unprotected: 1, Total: 1, Percentage: 25},
	}
	if len(insight.Buckets) != len(want) {
		t.Fatalf("buckets = %+v, want %+v", insight.Buckets, want)
	}
	for index := range want {
		if insight.Buckets[index] != want[index] {
			t.Errorf("bucket %d = %+v, want %+v", index, insight.Buckets[index], want[index])
		}
	}
}

func TestSexActivityBucketsStopAtTheLongestCompletedCycle(t *testing.T) {
	cases := []struct {
		longest int
		want    []int
	}{
		{longest: 18, want: []int{1, 8, 15}},
		{longest: 28, want: []int{1, 8, 15, 22}},
		{longest: 29, want: []int{1, 8, 15, 22, 29}},
	}
	for _, testCase := range cases {
		buckets := newSexActivityBuckets(testCase.longest)
		got := make([]int, 0, len(buckets))
		for _, bucket := range buckets {
			got = append(got, bucket.DayStart)
		}
		if len(got) != len(testCase.want) {
			t.Errorf("longest %d: bucket starts %v, want %v", testCase.longest, got, testCase.want)
			continue
		}
		for index := range got {
			if got[index] != testCase.want[index] {
				t.Errorf("longest %d: bucket starts %v, want %v", testCase.longest, got, testCase.want)
				break
			}
		}
	}
}

func TestSexActivityInsightWithholdsBelowTheDataFloor(t *testing.T) {
	user := sexActivityOwner(7)
	logs, now := sexActivityInsightLogs(t, user.ID)

	t.Run("two completed cycles", func(t *testing.T) {
		// Without the first start, three sex days still fall in completed
		// cycles: only the cycle floor can withhold the insight.
		var trimmed []models.DailyLog
		for _, entry := range logs {
			if entry.CycleStart && entry.Date.Equal(mustParseStatsServiceDay(t, "2026-01-01")) {
				continue
			}
			trimmed = append(trimmed, entry)
		}
		if _, ok := buildSexActivityInsightForTest(user, trimmed, now); ok {
			t.Fatal("insight rendered from two completed cycles")
		}
	})

	t.Run("two logged days", func(t *testing.T) {
		var trimmed []models.DailyLog
		dropped := 0
		for _, entry := range logs {
			if entry.SexActivity == models.SexActivityProtected && dropped < 2 {
				dropped++
				continue
			}
			trimmed = append(trimmed, entry)
		}
		if _, ok := buildSexActivityInsightForTest(user, trimmed, now); ok {
			t.Fatal("insight rendered from fewer than three logged days in completed cycles")
		}
	})
}

func TestSexActivityInsightIsOwnerScoped(t *testing.T) {
	logs, now := sexActivityInsightLogs(t, 7)

	t.Run("another owner's rows are not counted", func(t *testing.T) {
		if _, ok := buildSexActivityInsightForTest(sexActivityOwner(8), logs, now); ok {
			t.Fatal("owner 8 got an insight built from owner 7's rows")
		}
	})

	t.Run("a foreign row mixed in is skipped", func(t *testing.T) {
		mixed := append([]models.DailyLog{}, logs...)
		mixed = append(mixed, models.DailyLog{UserID: 8, Date: now.AddDate(0, 0, -40), SexActivity: models.SexActivityProtected})
		insight, ok := buildSexActivityInsightForTest(sexActivityOwner(7), mixed, now)
		if !ok || insight.TotalDays != 4 {
			t.Fatalf("total days = %d (ok %v), want 4: a row of owner 8 was counted", insight.TotalDays, ok)
		}
	})

	t.Run("a zero user id is refused, not a wildcard", func(t *testing.T) {
		zeroLogs, _ := sexActivityInsightLogs(t, 0)
		if _, ok := buildSexActivityInsightForTest(sexActivityOwner(0), zeroLogs, now); ok {
			t.Fatal("a user with id 0 got an insight")
		}
	})

	t.Run("a non-owner role gets nothing", func(t *testing.T) {
		user := sexActivityOwner(7)
		user.Role = "viewer"
		if _, ok := buildSexActivityInsightForTest(user, logs, now); ok {
			t.Fatal("a non-owner role got an insight")
		}
		if sexActivityPanelVisible(user) {
			t.Fatal("the panel shows for a non-owner role")
		}
	})
}

func TestSexActivityInsightIsAbsentWhenTheOwnerHidesTheSection(t *testing.T) {
	user := sexActivityOwner(7)
	user.HideSexChip = true
	logs, now := sexActivityInsightLogs(t, user.ID)

	if _, ok := buildSexActivityInsightForTest(user, logs, now); ok {
		t.Fatal("insight rendered while the owner hides the sex section")
	}
	if sexActivityPanelVisible(user) {
		t.Fatal("the panel (or its empty state) shows while the owner hides the sex section")
	}
}

func TestBuildStatsPageViewDataCarriesEachOwnersSexActivityInsight(t *testing.T) {
	logsA, now := sexActivityInsightLogs(t, 11)
	logsB, _ := sexActivityInsightLogs(t, 22)
	logsB = logsB[:len(logsB)-4] // owner 22 keeps only two completed-cycle sex days
	reader := &stubStatsDayReader{logsByOwner: map[uint][]models.DailyLog{11: logsA, 22: logsB}}
	service := NewStatsService(reader, &stubStatsSymptomReader{})

	viewA, err := service.BuildStatsPageViewData(context.Background(), sexActivityOwner(11), "en", "Cycle %d", now, time.UTC, 12)
	if err != nil {
		t.Fatalf("owner 11: %v", err)
	}
	if !viewA.ShowSexActivityPanel || !viewA.HasSexActivityInsight || viewA.SexActivityInsight.TotalDays != 4 {
		t.Fatalf("owner 11: panel %v, insight %v, days %d; want true, true, 4",
			viewA.ShowSexActivityPanel, viewA.HasSexActivityInsight, viewA.SexActivityInsight.TotalDays)
	}

	viewB, err := service.BuildStatsPageViewData(context.Background(), sexActivityOwner(22), "en", "Cycle %d", now, time.UTC, 12)
	if err != nil {
		t.Fatalf("owner 22: %v", err)
	}
	if !viewB.ShowSexActivityPanel || viewB.HasSexActivityInsight {
		t.Fatalf("owner 22: panel %v, insight %v; want the empty state (true, false)", viewB.ShowSexActivityPanel, viewB.HasSexActivityInsight)
	}
}
