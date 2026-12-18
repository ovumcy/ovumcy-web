package api

import (
	"bytes"
	"html/template"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/templates"
)

func TestDayResponseDerivesCervicalMucusFromTheStoredPair(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                      string
		entry                     models.DailyLog
		mucus, sensation, appears string
	}{
		{"raw legacy casing beside a pair", models.DailyLog{CervicalMucus: " NONE ", MucusSensation: models.MucusSensationWet, MucusAppearance: models.MucusAppearanceCreamy},
			models.CervicalMucusEggWhite, models.MucusSensationWet, models.MucusAppearanceCreamy},
		{"legacy-only row", models.DailyLog{CervicalMucus: "Creamy "},
			models.CervicalMucusCreamy, models.MucusSensationNone, models.MucusAppearanceCreamy},
		{"raw none-case with no pair", models.DailyLog{CervicalMucus: " NONE "},
			models.CervicalMucusNone, models.MucusSensationNone, models.MucusAppearanceNone},
	} {
		got := newDayResponse(tc.entry)
		if got.CervicalMucus != tc.mucus || got.MucusSensation != tc.sensation || got.MucusAppearance != tc.appears {
			t.Fatalf("%s: expected %q (%q+%q), got %q (%q+%q)", tc.name, tc.mucus, tc.sensation, tc.appears,
				got.CervicalMucus, got.MucusSensation, got.MucusAppearance)
		}
	}
}

func renderOwnerLogSummary(t *testing.T, messages map[string]string, log models.DailyLog) string {
	t.Helper()
	source, err := templates.Files.ReadFile("components/log_summary.html")
	if err != nil {
		t.Fatalf("read log summary component: %v", err)
	}
	faces, err := templates.Files.ReadFile("components/mood_faces.html")
	if err != nil {
		t.Fatalf("read mood faces component: %v", err)
	}
	component := template.Must(template.Must(template.New("summary").Funcs(newTemplateFuncMap()).Parse(string(source))).Parse(string(faces)))
	var rendered bytes.Buffer
	data := map[string]any{"Messages": messages, "Log": log, "NoDataLabel": "-", "Lang": "en", "TemperatureUnit": "c"}
	if err := component.ExecuteTemplate(&rendered, "owner_log_summary", data); err != nil {
		t.Fatalf("execute log summary: %v", err)
	}
	return rendered.String()
}

func TestOwnerLogSummaryReadsMucusThroughTheStoredPair(t *testing.T) {
	t.Parallel()

	manager, err := i18n.NewManager("en")
	if err != nil {
		t.Fatalf("new i18n manager: %v", err)
	}
	messages := manager.Messages("en")
	sensationLabel := messages["dashboard.mucus_sensation"]
	quiet := models.DailyLog{SexActivity: models.SexActivityNone, PregnancyTest: models.PregnancyTestNone, LHTest: models.LHTestNone}

	empty := quiet
	empty.CervicalMucus = " NONE "
	if rendered := renderOwnerLogSummary(t, messages, empty); strings.Contains(rendered, `data-day-summary-observations`) {
		t.Fatalf("a raw ' NONE ' must not open the observations block, got:\n%s", rendered)
	}

	stale := quiet
	stale.CervicalMucus = models.CervicalMucusNone
	stale.MucusSensation = models.MucusSensationWet
	if rendered := renderOwnerLogSummary(t, messages, stale); !strings.Contains(rendered, sensationLabel) {
		t.Fatalf("a wet sensation under a stale cervical_mucus=none must show, got:\n%s", rendered)
	}
}
