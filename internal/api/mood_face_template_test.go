package api

import (
	"bytes"
	"html/template"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/ovumcy/ovumcy-web/internal/templates"
)

func renderMoodFace(t *testing.T, value int) string {
	t.Helper()
	source, err := templates.Files.ReadFile("components/mood_faces.html")
	if err != nil {
		t.Fatalf("read mood faces component: %v", err)
	}
	component := template.Must(template.New("faces").Parse(string(source)))
	var rendered bytes.Buffer
	if err := component.ExecuteTemplate(&rendered, "mood_face", value); err != nil {
		t.Fatalf("execute mood_face %d: %v", value, err)
	}
	return rendered.String()
}

// Every step of the scale draws its own face, inline and hidden from
// assistive technology (the control names the step), and fetches nothing.
func TestEveryMoodStepDrawsADistinctInlineFace(t *testing.T) {
	t.Parallel()

	seen := map[string]int{}
	for _, step := range services.DayMoodScale().Steps {
		face := renderMoodFace(t, step)
		if !strings.HasPrefix(face, "<svg ") {
			t.Fatalf("mood step %d: expected an inline svg, got %q", step, face)
		}
		for _, want := range []string{`aria-hidden="true"`, `focusable="false"`} {
			if !strings.Contains(face, want) {
				t.Fatalf("mood step %d: face lacks %s", step, want)
			}
		}
		for _, banned := range []string{"href", "url(", "<image", "<text"} {
			if strings.Contains(face, banned) {
				t.Fatalf("mood step %d: face carries %q", step, banned)
			}
		}
		if previous, duplicate := seen[face]; duplicate {
			t.Fatalf("mood steps %d and %d draw the same face", previous, step)
		}
		seen[face] = step
	}

	for _, offScale := range []int{services.MinDayMood - 1, services.MaxDayMood + 1} {
		if face := renderMoodFace(t, offScale); face != "" {
			t.Fatalf("off-scale mood %d drew %q, want nothing", offScale, face)
		}
	}
}
