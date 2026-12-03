package staticassets

import (
	"os"
	"strings"
	"testing"
)

// The /stats cycle-stack legend swatches are the stack's own day cells; the
// band keeps its palette under forced colours, so the swatches must too or the
// key stops matching the rows.
func TestForcedColorsKeepsTheCycleStackLegendSwatchesOnTheBandPalette(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("src/css/input.css")
	if err != nil {
		t.Fatalf("read the source stylesheet: %v", err)
	}
	css := string(raw)
	start := strings.Index(css, "@media (forced-colors: active) {")
	if start < 0 {
		t.Fatal("no forced-colors block")
	}
	block := css[start:]
	index := strings.Index(block, "[data-cycle-stack-legend] .stats-cycle-stack-day")
	if index < 0 {
		t.Fatal("the cycle-stack legend swatches are not in the forced-colors block")
	}
	rule := block[index:]
	rule = rule[:strings.Index(rule, "}")]
	if !strings.Contains(rule, "forced-color-adjust: none") || !strings.Contains(rule, "outline: 1px solid CanvasText") {
		t.Fatalf("the legend swatch rule must keep the palette and an outline, got %q", rule)
	}
}
