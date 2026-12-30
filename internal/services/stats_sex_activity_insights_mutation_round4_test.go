package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestMR4TheSexActivitySummaryShowsFromItsMinimumOfLoggedDays(t *testing.T) {
	user := sexActivityOwner(7)
	logs, now := sexActivityInsightLogs(t, user.ID)
	for index := range logs {
		if logs[index].SexActivity == models.SexActivityProtected {
			logs[index].SexActivity = models.SexActivityNone
			break
		}
	}
	insight, ok := buildSexActivityInsightForTest(user, logs, now)
	if !ok || insight.TotalDays != minimumSexActivityLoggedDays {
		t.Fatalf("summary shown = %t over %d days, want it shown over exactly %d", ok, insight.TotalDays, minimumSexActivityLoggedDays)
	}
}

// A cycle that ends on the first day of a week still reached that week.
func TestMR4TheLongestCyclesLastDayHasItsWeek(t *testing.T) {
	for _, first := range []int{1, 8, 15, 22} {
		buckets := newSexActivityBuckets(first)
		if len(buckets) == 0 || buckets[len(buckets)-1].DayStart != first {
			t.Errorf("a cycle of %d days gets the weeks %+v, want the last to start on day %d", first, buckets, first)
		}
	}
}

func TestMR4EachCycleDayFallsIntoItsOwnWeek(t *testing.T) {
	buckets := newSexActivityBuckets(sexActivityOpenBucketStart)
	for index, bucket := range buckets {
		last := bucket.DayEnd
		if last == 0 {
			last = bucket.DayStart + 20
		}
		for day := bucket.DayStart; day <= last; day++ {
			if got := sexActivityBucketIndex(day); got != index {
				t.Errorf("cycle day %d is counted in week %d, want %d (days %d-%d)", day, got, index, bucket.DayStart, bucket.DayEnd)
			}
		}
	}
}
