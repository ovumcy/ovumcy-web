package services

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"testing"
)

// circularMedianMinutes is the direct, cubic statement of the usual time that
// usualTimeTable answers: unwrap around the candidate (first in order on a
// tie) with the least total distance to the others, take the ordinary median
// of the offsets, average the middle two on an even count.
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

func referenceAnnotateUsualTimes(points []StatsBBTChartPointViewData, timeByIndex map[int]int) {
	indices := make([]int, 0, len(timeByIndex))
	for index := range timeByIndex {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		minutes := timeByIndex[index]
		others := make([]int, 0, len(indices)-1)
		for _, otherIndex := range indices {
			if otherIndex != index {
				others = append(others, timeByIndex[otherIndex])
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

// TestAnnotateUsualTimesMatchesTheCubicReference drives the bounded table
// and the direct statement over the same timed readings: clustered mornings,
// both sides of midnight, duplicates, ties and scattered far readings.
func TestAnnotateUsualTimesMatchesTheCubicReference(t *testing.T) {
	random := rand.New(rand.NewPCG(595, 1))
	shapes := []func() int{
		func() int { return 390 + random.IntN(60) },
		func() int { return (1410 + random.IntN(60)) % minutesPerDay },
		func() int { return random.IntN(minutesPerDay) },
		func() int { return []int{0, 360, 720, 1080}[random.IntN(4)] },
		func() int { return 400 + 10*random.IntN(3) },
	}
	for trial := range 3000 {
		size := random.IntN(45)
		timeByIndex := make(map[int]int, size)
		for len(timeByIndex) < size {
			shape := shapes[random.IntN(len(shapes))]
			if trial%2 == 0 {
				shape = shapes[trial/2%len(shapes)]
			}
			timeByIndex[random.IntN(60)] = shape()
		}
		got := make([]StatsBBTChartPointViewData, 60)
		want := make([]StatsBBTChartPointViewData, 60)
		annotateUsualTimes(got, timeByIndex)
		referenceAnnotateUsualTimes(want, timeByIndex)
		for index := range want {
			if got[index] != want[index] {
				t.Fatalf("trial %d, times %v: point %d got %+v, want %+v", trial, timeByIndex, index, got[index], want[index])
			}
		}
	}
}

// BenchmarkAnnotateUsualTimes is one cycle of n timed readings, the shape a
// long current cycle on /stats takes; "cubic" is the reference, the cost
// before WEB-595.
func BenchmarkAnnotateUsualTimes(b *testing.B) {
	annotators := map[string]func([]StatsBBTChartPointViewData, map[int]int){
		"table": annotateUsualTimes,
		"cubic": referenceAnnotateUsualTimes,
	}
	for _, name := range []string{"table", "cubic"} {
		for _, size := range []int{100, 400, 1600} {
			b.Run(fmt.Sprintf("%s/readings=%d", name, size), func(b *testing.B) {
				random := rand.New(rand.NewPCG(595, uint64(size)))
				timeByIndex := make(map[int]int, size)
				for index := range size {
					timeByIndex[index] = (390 + random.IntN(90) + 180*random.IntN(2)) % minutesPerDay
				}
				points := make([]StatsBBTChartPointViewData, size)
				b.ResetTimer()
				for range b.N {
					annotators[name](points, timeByIndex)
				}
			})
		}
	}
}
