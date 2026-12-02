package services

import "testing"

// WEB-578 shift exception rules over a flat 36.20 coverline window on cycle
// days 1–6; the candidate rise starts on day 7. Each case lists days 7 onward.
func TestBBTShiftRulesNameWhichRuleConfirmed(t *testing.T) {
	cases := []struct {
		name      string
		rise      []float64
		wantRule  string
		wantFirst int
	}{
		{"standard", []float64{36.30, 36.30, 36.40}, BBTShiftRuleStandard, 7},
		{"standard wins over a fourth reading", []float64{36.30, 36.30, 36.40, 36.30}, BBTShiftRuleStandard, 7},
		{"fourth reading above the coverline", []float64{36.30, 36.30, 36.30, 36.25}, BBTShiftRuleFourthReading, 7},
		{"fourth reading at the coverline fails", []float64{36.30, 36.30, 36.30, 36.20}, "", 0},
		{"dip on day 2", []float64{36.30, 36.20, 36.30, 36.40}, BBTShiftRuleOneDip, 7},
		{"dip on day 3", []float64{36.30, 36.30, 36.10, 36.40}, BBTShiftRuleOneDip, 7},
		{"dip needs the margin on day 4", []float64{36.30, 36.20, 36.30, 36.35}, "", 0},
		{"two dips fail", []float64{36.30, 36.20, 36.20, 36.50}, "", 0},
		{"a dip on the first day is no rise", []float64{36.20, 36.30, 36.30, 36.40}, BBTShiftRuleStandard, 8},
		{"exceptions do not combine", []float64{36.30, 36.20, 36.30, 36.30}, "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored := map[int]float64{}
			for day := 1; day <= 6; day++ {
				stored[day] = 36.20
			}
			for offset, value := range tc.rise {
				stored[7+offset] = value
			}
			recordedDays, dayValues := shiftRulesSeries(stored)
			shift, ok := detectBBTShift(recordedDays, dayValues)
			if tc.wantRule == "" {
				if ok {
					t.Fatalf("expected no shift, got %+v", shift)
				}
				return
			}
			if !ok || shift.Rule != tc.wantRule || shift.FirstHighDay != tc.wantFirst {
				t.Fatalf("got %+v ok=%v, want rule %q from day %d", shift, ok, tc.wantRule, tc.wantFirst)
			}
		})
	}
}

func TestBBTShiftRuleLabelKeyNamesEachRule(t *testing.T) {
	for rule, want := range map[string]string{
		"":                        "",
		BBTShiftRuleStandard:      "stats.bbt_shift_rule_standard",
		BBTShiftRuleFourthReading: "stats.bbt_shift_rule_fourth_reading",
		BBTShiftRuleOneDip:        "stats.bbt_shift_rule_one_dip",
	} {
		if key := (StatsBBTChartViewData{ShiftRule: rule}).ShiftRuleLabelKey(); key != want {
			t.Fatalf("rule %q names %q, want %q", rule, key, want)
		}
	}
}

// An exception needs four calendar-consecutive recorded days: a gap before the
// fourth leaves the rise unconfirmed.
func TestBBTShiftExceptionNeedsAConsecutiveFourthDay(t *testing.T) {
	stored := map[int]float64{1: 36.2, 2: 36.2, 3: 36.2, 4: 36.2, 5: 36.2, 6: 36.2, 7: 36.3, 8: 36.3, 9: 36.3, 11: 36.5}
	if shift, ok := detectBBTShift(shiftRulesSeries(stored)); ok {
		t.Fatalf("expected no shift across a gap, got %+v", shift)
	}
}

func shiftRulesSeries(stored map[int]float64) ([]int, map[int]float64) {
	points := make([]cycleBBTPoint, 0, len(stored))
	for day := 1; day <= 40; day++ {
		if value, ok := stored[day]; ok {
			points = append(points, cycleBBTPoint{CycleDay: day, Value: value})
		}
	}
	return bbtSeriesFromPoints(points)
}
