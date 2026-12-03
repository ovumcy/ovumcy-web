package services

import (
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// minimumSexActivityLoggedDays is how many logged sex days inside completed
// cycles the panel needs before it draws a distribution; below it, one or two
// days would read as a pattern. The cycle count reuses the pattern minimum.
const minimumSexActivityLoggedDays = 3

// sexActivityBucketWidth groups cycle days by week. The buckets are fixed
// calendar ranges of the owner's own cycle day, never a phase: a phase split
// needs an ovulation day, which here would be an estimate, and the panel may
// carry no fertile-window or ovulation overlay.
const sexActivityBucketWidth = 7

// sexActivityOpenBucketStart is the first day of the last, open-ended bucket.
const sexActivityOpenBucketStart = 29

type StatsSexActivityBucket struct {
	DayStart int
	// DayEnd is 0 for the open-ended last bucket.
	DayEnd      int
	Protected   int
	Unprotected int
	Total       int
	// Percentage is this bucket's share of all counted days, for the meter.
	Percentage float64
}

type StatsSexActivityInsight struct {
	Buckets         []StatsSexActivityBucket
	TotalDays       int
	ProtectedDays   int
	UnprotectedDays int
	CycleCount      int
}

// sexActivityPanelVisible reports whether the owner tracks sex activity at
// all: the panel (even its empty state) is absent once the section is hidden.
func sexActivityPanelVisible(user *models.User) bool {
	return IsOwnerUser(user) && user.ID != 0 && TrackingVisibilityForUser(user).ShowSexChip
}

// BuildSexActivityInsight counts the owner's logged sex days by cycle day over
// completed cycles. It reads only logged values and only rows of the session
// owner: a row carrying another or no user id is skipped, never counted.
func BuildSexActivityInsight(user *models.User, logs []models.DailyLog, location *time.Location, ctx BoundaryContext) (StatsSexActivityInsight, bool) {
	if !sexActivityPanelVisible(user) {
		return StatsSexActivityInsight{}, false
	}

	ownLogs := make([]models.DailyLog, 0, len(logs))
	for _, logEntry := range logs {
		if logEntry.UserID == user.ID {
			ownLogs = append(ownLogs, logEntry)
		}
	}

	cycles := buildCompletedCycleSpans(ownLogs, location, ctx)
	if len(cycles) < minimumPhaseInsightCycles {
		return StatsSexActivityInsight{}, false
	}

	longestCycle := 0
	for _, cycle := range cycles {
		longestCycle = max(longestCycle, cycle.CycleLength)
	}
	insight := StatsSexActivityInsight{CycleCount: len(cycles), Buckets: newSexActivityBuckets(longestCycle)}
	for _, logEntry := range ownLogs {
		activity := NormalizeDaySexActivity(logEntry.SexActivity)
		if activity != models.SexActivityProtected && activity != models.SexActivityUnprotected {
			continue
		}
		cycleDay, ok := completedCycleDayNumber(logEntry.Date, cycles, location)
		if !ok {
			continue
		}
		bucket := &insight.Buckets[sexActivityBucketIndex(cycleDay)]
		if activity == models.SexActivityProtected {
			bucket.Protected++
			insight.ProtectedDays++
		} else {
			bucket.Unprotected++
			insight.UnprotectedDays++
		}
		bucket.Total++
		insight.TotalDays++
	}

	if insight.TotalDays < minimumSexActivityLoggedDays {
		return StatsSexActivityInsight{}, false
	}
	for index := range insight.Buckets {
		insight.Buckets[index].Percentage = float64(insight.Buckets[index].Total) * 100 / float64(insight.TotalDays)
	}
	return insight, true
}

// newSexActivityBuckets lists the buckets up to the longest completed cycle: a
// range no completed cycle reached could only ever read zero.
func newSexActivityBuckets(longestCycle int) []StatsSexActivityBucket {
	buckets := make([]StatsSexActivityBucket, 0, sexActivityOpenBucketStart/sexActivityBucketWidth+1)
	for start := 1; start < sexActivityOpenBucketStart && start <= longestCycle; start += sexActivityBucketWidth {
		buckets = append(buckets, StatsSexActivityBucket{DayStart: start, DayEnd: start + sexActivityBucketWidth - 1})
	}
	if longestCycle >= sexActivityOpenBucketStart {
		buckets = append(buckets, StatsSexActivityBucket{DayStart: sexActivityOpenBucketStart})
	}
	return buckets
}

func sexActivityBucketIndex(cycleDay int) int {
	if cycleDay >= sexActivityOpenBucketStart {
		return sexActivityOpenBucketStart / sexActivityBucketWidth
	}
	return (cycleDay - 1) / sexActivityBucketWidth
}
