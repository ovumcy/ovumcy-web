package services

import (
	"math"
	"strconv"
	"strings"
)

// The ring is the at-a-glance form of the same cycle the ribbon draws: phase
// arcs read off the ribbon's own cells, a thin band hugging their outer edge
// for the fertile window (inside, it crowded the day number) and a dot on
// today. It never derives a day of its own, so the two cannot disagree, and
// what it cannot draw — a start window running past the cycle's end, the
// recorded days — stays on the ribbon and in the summary.
const (
	dashboardCycleRingCenter        = 60.0
	dashboardCycleRingRadius        = 48.0
	dashboardCycleRingFertileRadius = 55.0
	// dashboardCycleRingTickRadius is where the scale ticks start, just inside
	// the arcs' inner edge (radius 48 minus half the stroke).
	dashboardCycleRingTickRadius = 42.0
	// dashboardCycleRingStroke is the arcs' stroke width (the stylesheet's
	// stroke-width on .dashboard-cycle-ring-arc); the round caps add half of
	// it to each end of a dash.
	dashboardCycleRingStroke = 6.5
	// dashboardCycleRingGap separates two phase arcs, in viewBox units: the
	// stroke (the two caps) plus the gap that shows.
	dashboardCycleRingGap = 10.0
)

type DashboardCycleHeroRing struct {
	Visible bool
	Arcs    []DashboardCycleHeroArc
	Fertile DashboardCycleHeroArc
	// WindowDots are the days the next period may start on, inside the ring's
	// span: small dots on the ring's track where no phase arc is drawn, so the
	// gap at 12 o'clock reads as "the cycle may end anywhere here".
	WindowDots []DashboardCycleHeroMarker
	// TickPath is one path of a short tick per cell, just inside the arcs (a
	// longer one every fifth day): the ring's scale, decoration only.
	TickPath string
	Marker   DashboardCycleHeroMarker
	// TodayOnRing is false when today falls past the cycle length the ring
	// spans; the ribbon and the summary still place it.
	TodayOnRing bool
}

type DashboardCycleHeroArc struct {
	Phase      string
	DashArray  string
	DashOffset string
	// Short is true when the arc's own days are narrower than a round-capped
	// dash plus its gap (a long cycle): it is drawn with butt caps so its caps
	// never reach into a neighbour.
	Short bool
}

func (arc DashboardCycleHeroArc) Present() bool { return arc.DashArray != "" }

type DashboardCycleHeroMarker struct {
	X string
	Y string
}

func dashboardCycleHeroRingFor(days []DashboardCycleHeroDay, cycleLength int, currentDay int) DashboardCycleHeroRing {
	ringDays := min(cycleLength, len(days))
	if ringDays <= 0 {
		return DashboardCycleHeroRing{}
	}
	ring := DashboardCycleHeroRing{Visible: true, TickPath: dashboardCycleRingTicks(ringDays)}
	outer := 2 * math.Pi * dashboardCycleRingRadius
	for start := 0; start < ringDays; {
		end := start
		if days[start].IsStartWindow {
			// Drawn as a dot, not as part of a phase arc.
			ring.WindowDots = append(ring.WindowDots, dashboardCycleRingPoint(start, ringDays))
			start++
			continue
		}
		for end+1 < ringDays && days[end+1].Phase == days[start].Phase && !days[end+1].IsStartWindow {
			end++
		}
		ring.Arcs = append(ring.Arcs, dashboardCycleRingArc(days[start].Phase, start, end, ringDays, outer, dashboardCycleRingGap))
		start = end + 1
	}

	fertileStart, fertileEnd := -1, -1
	for index := range ringDays {
		if days[index].IsFertile {
			if fertileStart < 0 {
				fertileStart = index
			}
			fertileEnd = index
		}
	}
	if fertileStart >= 0 {
		ring.Fertile = dashboardCycleRingArc("", fertileStart, fertileEnd, ringDays, 2*math.Pi*dashboardCycleRingFertileRadius, 0)
	}

	if currentDay >= 1 && currentDay <= ringDays {
		ring.TodayOnRing = true
		ring.Marker = dashboardCycleRingPoint(currentDay-1, ringDays)
	}
	return ring
}

// dashboardCycleRingTicks draws the scale ticks, in the unrotated frame the
// markers use (the SVG's own, not the rotated arc group's).
func dashboardCycleRingTicks(ringDays int) string {
	var path strings.Builder
	for index := range ringDays {
		length := 1.6
		if index%5 == 0 {
			length = 2.8
		}
		angle := -math.Pi/2 + (float64(index)+0.5)/float64(ringDays)*2*math.Pi
		outerRadius := dashboardCycleRingTickRadius
		innerRadius := outerRadius - length
		path.WriteString("M" + dashboardCycleRingFloat(dashboardCycleRingCenter+outerRadius*math.Cos(angle)) + " " + dashboardCycleRingFloat(dashboardCycleRingCenter+outerRadius*math.Sin(angle)))
		path.WriteString("L" + dashboardCycleRingFloat(dashboardCycleRingCenter+innerRadius*math.Cos(angle)) + " " + dashboardCycleRingFloat(dashboardCycleRingCenter+innerRadius*math.Sin(angle)))
	}
	return path.String()
}

// dashboardCycleRingPoint is the centre of cell index (0-based) on the ring.
func dashboardCycleRingPoint(index, ringDays int) DashboardCycleHeroMarker {
	angle := -math.Pi/2 + (float64(index)+0.5)/float64(ringDays)*2*math.Pi
	return DashboardCycleHeroMarker{
		X: dashboardCycleRingFloat(dashboardCycleRingCenter + dashboardCycleRingRadius*math.Cos(angle)),
		Y: dashboardCycleRingFloat(dashboardCycleRingCenter + dashboardCycleRingRadius*math.Sin(angle)),
	}
}

// dashboardCycleRingArc draws cells [start, end] (0-based) of ringDays on a
// circle of the given circumference, starting at 12 o'clock once the SVG group
// rotates it by -90°.
func dashboardCycleRingArc(phase string, start, end, ringDays int, circumference float64, gap float64) DashboardCycleHeroArc {
	perDay := circumference / float64(ringDays)
	span := perDay * float64(end-start+1)
	// With round caps a dash shows as dash+stroke long, so the gap that shows
	// is gap-stroke. An arc whose own days are narrower than the gap would
	// need a negative dash and its caps would reach into its neighbours (a
	// cycle past ~60 days): it is drawn with butt caps instead, as long as the
	// gap that should show leaves it, centred on its days and never longer
	// than them.
	dash := span - gap
	short := false
	if gap > 0 && dash < 0 {
		short = true
		dash = min(max(span-(gap-dashboardCycleRingStroke), 0.5), span)
		gap = span - dash
	}
	return DashboardCycleHeroArc{
		Phase:      phase,
		DashArray:  dashboardCycleRingFloat(dash) + " " + dashboardCycleRingFloat(circumference-dash),
		DashOffset: dashboardCycleRingFloat(-(perDay*float64(start) + gap/2)),
		Short:      short,
	}
}

func dashboardCycleRingFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}
