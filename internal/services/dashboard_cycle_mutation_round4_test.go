package services

import "testing"

// A length that rounds to zero is unknown, never the shorter one.
func TestMR4AnUnknownLengthNeverMeasuresTheOverdueCycle(t *testing.T) {
	stats := CycleStats{MedianCycleLength: 35, AverageCycleLength: 0.3}
	if got := dashboardCycleOverdueLength(nil, stats); got != 35 {
		t.Fatalf("measured against %d days, want the known 35", got)
	}
}

func TestMR4ACycleOfUnknownLengthIsNeverOutOfDate(t *testing.T) {
	if DashboardCycleDayLooksStale(5, 0) {
		t.Fatal("cycle day 5 reads as past a length nobody knows")
	}
}
