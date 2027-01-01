package services

import "testing"

// TestStatsChartNumbersComeFromThePredictionWindow pins the numbers that
// describe the cycle-length chart to the statistics of the last
// cyclePredictionWindow cycles, however many cycles are plotted, and the count
// that names the window to the cards where it leaves a plotted cycle out.
func TestStatsChartNumbersComeFromThePredictionWindow(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		// lengths are all completed cycles; the last plotted of them are drawn.
		lengths  []int
		unseen   int
		min, max int
		average  float64
		window   int
	}{
		{name: "no cycles"},
		{name: "single cycle", lengths: []int{31}, min: 31, max: 31, average: 31},
		{name: "extremes at the ends", lengths: []int{40, 29, 30, 21}, min: 21, max: 40, average: 30},
		{name: "exactly the window", lengths: []int{28, 365, 28, 15, 128, 30}, min: 15, max: 365, average: 99},
		{name: "one older cycle plotted", lengths: []int{365, 28, 28, 15, 128, 28, 31}, min: 15, max: 128, average: 43, window: 6},
		{name: "the newest cycle not plotted yet", lengths: []int{28, 30, 35}, unseen: 1, min: 28, max: 35, average: 31, window: 3},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			var stats CycleStats
			populateObservedCycleStats(&stats, testCase.lengths, nil)
			chart := buildStatsChartViewData("", testCase.lengths[:len(testCase.lengths)-testCase.unseen], stats)
			if chart.RangeMin != testCase.min || chart.RangeMax != testCase.max {
				t.Errorf("range %d..%d, want %d..%d", chart.RangeMin, chart.RangeMax, testCase.min, testCase.max)
			}
			if chart.Baseline != testCase.average || chart.HasBaseline != (testCase.average > 0) {
				t.Errorf("baseline %v (drawn: %v), want %v", chart.Baseline, chart.HasBaseline, testCase.average)
			}
			if chart.NumbersWindow != testCase.window {
				t.Errorf("window %d, want %d", chart.NumbersWindow, testCase.window)
			}
		})
	}
}

// TestStatsChartWithoutPlottedCyclesDrawsNoReferenceLine keeps the configured
// cycle length, which the statistics hold until a cycle completes, out of a
// chart with nothing to compare it with.
func TestStatsChartWithoutPlottedCyclesDrawsNoReferenceLine(t *testing.T) {
	t.Parallel()

	chart := buildStatsChartViewData("", nil, CycleStats{AverageCycleLength: 28, MedianCycleLength: 28})
	if chart.HasBaseline || chart.Baseline != 0 || chart.NumbersWindow != 0 {
		t.Fatalf("baseline %v (drawn: %v), window %d, want none", chart.Baseline, chart.HasBaseline, chart.NumbersWindow)
	}
}
