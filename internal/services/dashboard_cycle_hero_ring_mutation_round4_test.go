package services

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

const (
	ringTestDegrees = 0.05
	ringTestUnits   = 0.02
)

func ringTestNumber(t *testing.T, raw string) float64 {
	t.Helper()
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("%q is not a number: %v", raw, err)
	}
	return value
}

// expectOnRingDay checks that a dot sits on the phase arcs' circle at the middle
// of its cycle day, clockwise from 12 o'clock.
func expectOnRingDay(t *testing.T, name string, dot DashboardCycleHeroMarker, day int, length int) {
	t.Helper()
	right := ringTestNumber(t, dot.X) - dashboardCycleRingCenter
	up := dashboardCycleRingCenter - ringTestNumber(t, dot.Y)
	if radius := math.Hypot(right, up); math.Abs(radius-dashboardCycleRingRadius) > ringTestUnits {
		t.Errorf("%s: %.2f from the centre, want %.2f", name, radius, dashboardCycleRingRadius)
	}
	got := math.Mod(math.Atan2(right, up)*180/math.Pi+360, 360)
	want := 360 * (float64(day) - 0.5) / float64(length)
	if math.Abs(got-want) > ringTestDegrees {
		t.Errorf("%s: at %.2f degrees, want %.2f", name, got, want)
	}
}

// ringArcDegrees reads an arc back as the degrees its dash starts and ends at,
// and requires the dash pattern to go round its circle exactly once.
func ringArcDegrees(t *testing.T, arc DashboardCycleHeroArc, radius float64) (start, end float64) {
	t.Helper()
	parts := strings.Fields(arc.DashArray)
	if len(parts) != 2 {
		t.Fatalf("dash array %q, want a dash and a gap", arc.DashArray)
	}
	dash, rest := ringTestNumber(t, parts[0]), ringTestNumber(t, parts[1])
	circumference := 2 * math.Pi * radius
	if math.Abs(dash+rest-circumference) > ringTestUnits {
		t.Errorf("dash array %q is %.2f long, want the circle's %.2f", arc.DashArray, dash+rest, circumference)
	}
	offset := -ringTestNumber(t, arc.DashOffset)
	return offset / circumference * 360, (offset + dash) / circumference * 360
}

func TestMR4TheRingPutsTodayOnItsOwnDay(t *testing.T) {
	for _, length := range []int{28, 45} {
		days := ringTestDays(length, ringTestPhases, -1)
		for _, day := range []int{1, 2, 14, length} {
			ring := dashboardCycleHeroRingFor(days, length, day)
			if !ring.TodayOnRing {
				t.Fatalf("cycle of %d: day %d is not on the ring", length, day)
			}
			expectOnRingDay(t, "day "+strconv.Itoa(day)+" of "+strconv.Itoa(length), ring.Marker, day, length)
		}
		for _, day := range []int{0, length + 1} {
			if ring := dashboardCycleHeroRingFor(days, length, day); ring.TodayOnRing || ring.Marker != (DashboardCycleHeroMarker{}) {
				t.Errorf("cycle of %d: day %d is drawn at %+v, want no dot", length, day, ring.Marker)
			}
		}
	}
}

func TestMR4TheRingPutsStartWindowDotsOnTheirOwnDays(t *testing.T) {
	ring := dashboardCycleHeroRingFor(ringTestDays(28, ringTestPhases, 25), 28, 3)
	if len(ring.WindowDots) != 3 {
		t.Fatalf("got %d window dots, want 3", len(ring.WindowDots))
	}
	for index, dot := range ring.WindowDots {
		expectOnRingDay(t, "window dot "+strconv.Itoa(index), dot, 26+index, 28)
	}
}

// Each arc is centred on its own days and shorter than them by the gap that
// shows between two phases. Only an arc with no room for round caps is butt-capped.
func TestMR4TheRingArcsCoverTheirOwnDays(t *testing.T) {
	circumference := 2 * math.Pi * dashboardCycleRingRadius
	for _, length := range []int{28, 45, 62} {
		ring := dashboardCycleHeroRingFor(ringTestDays(length, ringTestPhases, -1), length, 3)
		want := []struct {
			phase       string
			first, last int
		}{{"menstrual", 1, 5}, {"follicular", 6, 13}, {"ovulation", 14, 14}, {"luteal", 15, length}}
		if len(ring.Arcs) != len(want) {
			t.Fatalf("cycle of %d: got %d arcs, want %d", length, len(ring.Arcs), len(want))
		}
		for index, arc := range ring.Arcs {
			expected := want[index]
			if arc.Phase != expected.phase {
				t.Errorf("cycle of %d: arc %d is %q, want %q", length, index, arc.Phase, expected.phase)
			}
			start, end := ringArcDegrees(t, arc, dashboardCycleRingRadius)
			middle := 360 * float64(expected.first-1+expected.last) / 2 / float64(length)
			if math.Abs((start+end)/2-middle) > ringTestDegrees {
				t.Errorf("cycle of %d: the %s arc is centred on %.2f degrees, want %.2f", length, arc.Phase, (start+end)/2, middle)
			}
			ownDays := circumference * float64(expected.last-expected.first+1) / float64(length)
			visibleStart, visibleEnd := arcVisibleSpan(t, arc)
			visibleGap := dashboardCycleRingGap - dashboardCycleRingStroke
			if math.Abs(visibleEnd-visibleStart-(ownDays-visibleGap)) > ringTestUnits {
				t.Errorf("cycle of %d: the %s arc shows %.2f long, want %.2f", length, arc.Phase, visibleEnd-visibleStart, ownDays-visibleGap)
			}
			if short := ownDays < dashboardCycleRingGap; arc.Short != short {
				t.Errorf("cycle of %d: the %s arc is short %t, want %t", length, arc.Phase, arc.Short, short)
			}
		}
	}
}

func TestMR4TheRingsFertileBandCoversItsOwnDays(t *testing.T) {
	for _, tc := range []struct{ length, first, last int }{
		{28, 9, 14}, {28, 1, 6}, {28, 23, 28}, {45, 26, 31},
	} {
		days := ringTestDays(tc.length, ringTestPhases, -1)
		for day := tc.first; day <= tc.last; day++ {
			days[day-1].IsFertile = true
		}
		band := dashboardCycleHeroRingFor(days, tc.length, 3).Fertile
		if !band.Present() || band.Short {
			t.Errorf("days %d to %d of %d: band %+v, want one drawn in full", tc.first, tc.last, tc.length, band)
			continue
		}
		start, end := ringArcDegrees(t, band, dashboardCycleRingFertileRadius)
		perDay := 360 / float64(tc.length)
		if wantStart, wantEnd := perDay*float64(tc.first-1), perDay*float64(tc.last); math.Abs(start-wantStart) > ringTestDegrees || math.Abs(end-wantEnd) > ringTestDegrees {
			t.Errorf("days %d to %d of %d: band from %.2f to %.2f degrees, want %.2f to %.2f", tc.first, tc.last, tc.length, start, end, wantStart, wantEnd)
		}
	}
	if band := dashboardCycleHeroRingFor(ringTestDays(28, ringTestPhases, -1), 28, 3).Fertile; band.Present() {
		t.Errorf("no fertile day, yet the band is %+v", band)
	}
}
