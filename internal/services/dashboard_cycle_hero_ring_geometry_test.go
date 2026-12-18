package services

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

func ringTestDays(length int, phaseOf func(index int) string, windowFrom int) []DashboardCycleHeroDay {
	days := make([]DashboardCycleHeroDay, length)
	for index := range days {
		days[index] = DashboardCycleHeroDay{Day: index + 1, Phase: phaseOf(index), IsStartWindow: windowFrom >= 0 && index >= windowFrom}
	}
	return days
}

func ringTestPhases(index int) string {
	switch {
	case index < 5:
		return "menstrual"
	case index < 13:
		return "follicular"
	case index == 13:
		return "ovulation"
	default:
		return "luteal"
	}
}

func arcVisibleSpan(t *testing.T, arc DashboardCycleHeroArc) (start, end float64) {
	t.Helper()
	dash, err := strconv.ParseFloat(strings.Fields(arc.DashArray)[0], 64)
	if err != nil {
		t.Fatalf("dash array %q: %v", arc.DashArray, err)
	}
	offset, err := strconv.ParseFloat(arc.DashOffset, 64)
	if err != nil {
		t.Fatalf("dash offset %q: %v", arc.DashOffset, err)
	}
	start = -offset
	end = start + dash
	if !arc.Short {
		start -= dashboardCycleRingStroke / 2
		end += dashboardCycleRingStroke / 2
	}
	return start, end
}

// Round caps add half the stroke to each end of a dash: on a cycle long enough
// that a phase's own days are narrower than the gap, the arcs must still never
// touch (the butt-capped short arcs), whatever the cycle length.
func TestDashboardCycleRingArcsNeverCollideOnLongCycles(t *testing.T) {
	circumference := 2 * math.Pi * dashboardCycleRingRadius
	for _, length := range []int{28, 45, 60, 75, 90} {
		ring := dashboardCycleHeroRingFor(ringTestDays(length, ringTestPhases, -1), length, 3)
		if len(ring.Arcs) != 4 {
			t.Fatalf("length %d: got %d arcs, want 4", length, len(ring.Arcs))
		}
		for index := 1; index < len(ring.Arcs); index++ {
			_, previousEnd := arcVisibleSpan(t, ring.Arcs[index-1])
			start, _ := arcVisibleSpan(t, ring.Arcs[index])
			if start-previousEnd <= 0 {
				t.Errorf("length %d: arcs %d and %d touch or overlap (gap %.2f)", length, index-1, index, start-previousEnd)
			}
		}
		_, lastEnd := arcVisibleSpan(t, ring.Arcs[len(ring.Arcs)-1])
		firstStart, _ := arcVisibleSpan(t, ring.Arcs[0])
		if firstStart+circumference-lastEnd <= 0 {
			t.Errorf("length %d: the last arc runs into the first across 12 o'clock", length)
		}
	}
}

// The days a period may start on inside the ring's span are dots, and take no
// part in a phase arc, so the gap at 12 o'clock opens up.
func TestDashboardCycleRingDrawsStartWindowDaysAsDots(t *testing.T) {
	ring := dashboardCycleHeroRingFor(ringTestDays(28, ringTestPhases, 25), 28, 3)
	if len(ring.WindowDots) != 3 {
		t.Fatalf("got %d window dots, want 3", len(ring.WindowDots))
	}
	if ring.TickPath == "" {
		t.Fatal("expected the scale ticks")
	}
	plain := dashboardCycleHeroRingFor(ringTestDays(28, ringTestPhases, -1), 28, 3)
	if len(plain.WindowDots) != 0 {
		t.Fatalf("no start window, yet %d dots", len(plain.WindowDots))
	}
}
