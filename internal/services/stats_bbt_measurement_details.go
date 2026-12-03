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
	annotateUsualTimes(points, timeByIndex)
}

// annotateUsualTimes notes the readings far from the usual time of the
// cycle's other timed readings. A point's usual time is the circular median
// (usualTimeTable) of the others taken in cycle-day order; the work is bounded
// by the minutes of the day, not by the cycle's length.
func annotateUsualTimes(points []StatsBBTChartPointViewData, timeByIndex map[int]int) {
	if len(timeByIndex)-1 < bbtUsualTimeMinimumOthers {
		return
	}
	indices := make([]int, 0, len(timeByIndex))
	for index := range timeByIndex {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	minutesByRank := make([]int, len(indices))
	for rank, index := range indices {
		minutesByRank[rank] = timeByIndex[index]
	}
	table := newUsualTimeTable(minutesByRank)
	for rank, index := range indices {
		minutes := minutesByRank[rank]
		usual := table.usualWithout(minutes, rank)
		if circularMinuteDistance(minutes, usual) < bbtFarFromUsualMinutes {
			continue
		}
		points[index].FarFromUsual = true
		points[index].TimeText = FormatDayBBTTime(&minutes)
		points[index].UsualTimeText = FormatDayBBTTime(&usual)
	}
}

// usualTimeTable gives the circular median of a set of minutes of the day
// with one of them left out. The times are unwrapped around the one closest
// to all the others (so readings either side of midnight sit together; a tie
// goes to the earliest-ranked), and the ordinary median of their offsets from
// it is taken; an even count averages the middle two.
type usualTimeTable struct {
	total    int
	distinct []int
	counts   [minutesPerDay]int
	first    [minutesPerDay]int
	second   [minutesPerDay]int
	spread   [minutesPerDay]int
	cache    map[[2]int]int
}

func newUsualTimeTable(minutesByRank []int) *usualTimeTable {
	table := &usualTimeTable{total: len(minutesByRank), cache: make(map[[2]int]int)}
	for rank, minutes := range minutesByRank {
		switch table.counts[minutes] {
		case 0:
			table.first[minutes] = rank
			table.distinct = append(table.distinct, minutes)
		case 1:
			table.second[minutes] = rank
		}
		table.counts[minutes]++
	}
	for _, candidate := range table.distinct {
		for _, other := range table.distinct {
			table.spread[candidate] += table.counts[other] * circularMinuteDistance(candidate, other)
		}
	}
	return table
}

// usualWithout is the usual time of every minute but the one at rank, whose
// value is left. Leaving out a value's first occurrence moves that value's
// rank to its second one.
func (table *usualTimeTable) usualWithout(left int, rank int) int {
	leftFirst := 0
	if rank == table.first[left] {
		leftFirst = 1
	}
	key := [2]int{left, leftFirst}
	if usual, ok := table.cache[key]; ok {
		return usual
	}

	anchor, bestSpread, bestRank := -1, 0, 0
	for _, candidate := range table.distinct {
		count, candidateRank := table.counts[candidate], table.first[candidate]
		if candidate == left {
			count--
			if leftFirst == 1 {
				candidateRank = table.second[candidate]
			}
		}
		if count == 0 {
			continue
		}
		spread := table.spread[candidate] - circularMinuteDistance(candidate, left)
		if anchor < 0 || spread < bestSpread || (spread == bestSpread && candidateRank < bestRank) {
			anchor, bestSpread, bestRank = candidate, spread, candidateRank
		}
	}

	size := table.total - 1
	lowPosition, highPosition := (size-1)/2, size/2
	low, high, seen := 0, 0, 0
	for offset := -minutesPerDay / 2; offset < minutesPerDay/2 && seen <= highPosition; offset++ {
		value := ((anchor+offset)%minutesPerDay + minutesPerDay) % minutesPerDay
		count := table.counts[value]
		if value == left {
			count--
		}
		if seen <= lowPosition && lowPosition < seen+count {
			low = offset
		}
		if highPosition < seen+count {
			high = offset
		}
		seen += count
	}
	median := high
	if size%2 == 0 {
		median = (low + high) / 2
	}
	usual := ((anchor+median)%minutesPerDay + minutesPerDay) % minutesPerDay
	table.cache[key] = usual
	return usual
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
