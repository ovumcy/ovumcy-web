package services

import (
	"sort"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A reading taken far from the owner's usual time is noted on the chart's
// table, so the owner can judge it (and exclude it by hand). The note is
// display only: it never changes detection and never excludes a reading.
const (
	// bbtUsualTimeMinimumOthers is how many OTHER timed readings in the
	// charted cycle a usual time needs; with fewer there is no usual time.
	bbtUsualTimeMinimumOthers = 3
	// bbtFarFromUsualMinutes is the distance from the usual time, around the
	// clock, at which a reading is noted.
	bbtFarFromUsualMinutes = 60
)

// annotateCurrentCycleBBTDetails sets the measurement details on the charted
// points: the new-thermometer marker, and the far-from-usual note with the
// reading's time and the usual one. A point's usual time is the median of the
// times of the cycle's other charted readings. It reads the same walk and the
// same latest-reading rule as collectCurrentCycleBBTPoints.
func annotateCurrentCycleBBTDetails(points []StatsBBTChartPointViewData, logs []models.DailyLog, cycleStart time.Time, today time.Time, location *time.Location) {
	timeByIndex := make(map[int]int)
	for _, logEntry := range sortDailyLogs(filterLogsNotAfter(logs, today)) {
		localDay := CalendarDay(logEntry.Date, location)
		if localDay.Before(cycleStart) || localDay.After(today) || logEntry.BBT == nil || !IsValidDayBBT(logEntry.BBT) {
			continue
		}
		index := CalendarDaysBetween(cycleStart, localDay)
		if index < 0 || index >= len(points) || !points[index].HasValue {
			continue
		}
		details := normalizeDayBBTDetails(logEntry.BBT, storedDayBBTDetails(logEntry))
		points[index].NewThermometer = details.NewThermometer
		delete(timeByIndex, index)
		if details.TimeMinutes != nil {
			timeByIndex[index] = *details.TimeMinutes
		}
	}

	for index, minutes := range timeByIndex {
		others := make([]int, 0, len(timeByIndex)-1)
		for otherIndex, otherMinutes := range timeByIndex {
			if otherIndex != index {
				others = append(others, otherMinutes)
			}
		}
		if len(others) < bbtUsualTimeMinimumOthers {
			continue
		}
		usual := circularMedianMinutes(others)
		if circularMinuteDistance(minutes, usual) < bbtFarFromUsualMinutes {
			continue
		}
		points[index].FarFromUsual = true
		points[index].TimeText = FormatDayBBTTime(&minutes)
		points[index].UsualTimeText = FormatDayBBTTime(&usual)
	}
}

// circularMinuteDistance is the distance between two minutes of the day
// around the clock: 23:50 and 00:10 are twenty minutes apart.
func circularMinuteDistance(a int, b int) int {
	diff := (a - b) % minutesPerDay
	if diff < 0 {
		diff = -diff
	}
	if diff > minutesPerDay/2 {
		diff = minutesPerDay - diff
	}
	return diff
}

// circularMedianMinutes is the median of minutes of the day read around the
// clock. The times are unwrapped around the one closest to all the others (so
// readings either side of midnight sit together), and the ordinary median of
// their offsets from it is taken; an even count averages the middle two.
func circularMedianMinutes(minutes []int) int {
	anchor, bestSpread := minutes[0], -1
	for _, candidate := range minutes {
		spread := 0
		for _, other := range minutes {
			spread += circularMinuteDistance(candidate, other)
		}
		if bestSpread < 0 || spread < bestSpread {
			anchor, bestSpread = candidate, spread
		}
	}

	offsets := make([]int, 0, len(minutes))
	for _, value := range minutes {
		offset := (value - anchor) % minutesPerDay
		if offset < -minutesPerDay/2 {
			offset += minutesPerDay
		} else if offset >= minutesPerDay/2 {
			offset -= minutesPerDay
		}
		offsets = append(offsets, offset)
	}
	sort.Ints(offsets)
	middle := len(offsets) / 2
	median := offsets[middle]
	if len(offsets)%2 == 0 {
		median = (offsets[middle-1] + offsets[middle]) / 2
	}
	return ((anchor+median)%minutesPerDay + minutesPerDay) % minutesPerDay
}
