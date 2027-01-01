package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A move to another instance goes through the JSON file, so a person's own
// symptoms must come out of it as they were: their icon, their colour, and
// hidden when they were hidden, whether or not a day names them.

func TestARestoreGivesBackTheOwnersSymptoms(t *testing.T) {
	t.Parallel()
	restoreGivesBackTheOwnersSymptoms(t, false)
}

func TestARestoreGivesBackTheOwnersSymptomsPostgres(t *testing.T) {
	restoreGivesBackTheOwnersSymptoms(t, true)
}

func restoreGivesBackTheOwnersSymptoms(t *testing.T, postgres bool) {
	t.Helper()
	newJourney := newCycleStartJourneys(t, postgres)
	const symptoms = "/api/v1/symptoms"

	create := func(journey cycleStartJourney, name string, icon string, color string) uint {
		t.Helper()
		body, err := json.Marshal(map[string]string{"name": name, "icon": icon, "color": color})
		if err != nil {
			t.Fatal(err)
		}
		status, _, raw := journey.answer(t, http.MethodPost, symptoms, "application/json", string(body), nil)
		var created struct {
			ID uint `json:"id"`
		}
		if err := json.Unmarshal([]byte(raw), &created); err != nil || status != http.StatusCreated || created.ID == 0 {
			t.Fatalf("create %q = %d: %s", name, status, raw)
		}
		return created.ID
	}
	// stored lists the account's own symptoms as the database holds them.
	stored := func(journey cycleStartJourney) map[string]string {
		t.Helper()
		var rows []models.SymptomType
		if err := journey.database.Where("user_id = ? AND is_builtin = ?", journey.user.ID, false).Find(&rows).Error; err != nil {
			t.Fatalf("read symptoms: %v", err)
		}
		held := make(map[string]string, len(rows))
		for _, row := range rows {
			held[row.Name] = fmt.Sprintf("%s %s hidden=%t", row.Icon, row.Color, row.ArchivedAt != nil)
		}
		return held
	}

	source := newJourney(t, "own-symptoms-source@example.com", "UTC")
	if _, listed := decodeCycleStartJSON(t, source.export(t))["custom_symptoms"]; listed {
		t.Error("an account without symptoms of its own exports a list of them")
	}
	shown := create(source, "Jaw ache", "🦷", "#112233")
	hidden := create(source, "Hot flush", "🔥", "#AA0011")
	create(source, "Never logged", "🌙", "#445566")
	unusedHidden := create(source, `"entries": []`, "🧩", "#778899")
	source.send(t, http.MethodPut, "/api/v1/days/2026-03-02", "application/json",
		fmt.Sprintf(`{"is_period":false,"flow":"none","symptom_ids":[%d,%d]}`, shown, hidden))
	for _, id := range []uint{hidden, unusedHidden} {
		source.send(t, http.MethodDelete, fmt.Sprintf("%s/%d", symptoms, id), "", "")
	}

	want := map[string]string{
		"Jaw ache":      "🦷 #112233 hidden=false",
		"Hot flush":     "🔥 #AA0011 hidden=true",
		"Never logged":  "🌙 #445566 hidden=false",
		`"entries": []`: "🧩 #778899 hidden=true",
	}
	file := source.export(t)
	for _, export := range []struct{ name, file string }{
		{"every day", file},
		{"a range without a day", source.send(t, http.MethodGet, "/api/v1/exports/json?from=2026-01-01&to=2026-01-02", "", "")},
	} {
		listed := make(map[string]string)
		values, _ := decodeCycleStartJSON(t, export.file)["custom_symptoms"].([]any)
		for _, value := range values {
			symptom := value.(map[string]any)
			if len(symptom) != 4 {
				t.Errorf("%s: a listed symptom has the fields %v, want name, icon, color and hidden", export.name, symptom)
			}
			listed[fmt.Sprint(symptom["name"])] = fmt.Sprintf("%v %v hidden=%v", symptom["icon"], symptom["color"], symptom["hidden"])
		}
		if !reflect.DeepEqual(listed, want) {
			t.Errorf("%s: the file lists %v, want %v", export.name, listed, want)
		}
	}

	target := newJourney(t, "own-symptoms-target@example.com", "UTC")
	target.restore(t, file, `{"ok":true,"added":1,"skipped":0,"rejected":0,"adjusted":0}`)
	if held := stored(target); !reflect.DeepEqual(held, want) {
		t.Errorf("after the restore the account holds %v, want %v", held, want)
	}
	if again := target.export(t); !reflect.DeepEqual(decodeCycleStartJSON(t, again), decodeCycleStartJSON(t, file)) {
		t.Errorf("second export differs\nfirst:  %s\nsecond: %s", file, again)
	}
	target.restore(t, file, `{"ok":true,"added":0,"skipped":1,"rejected":0,"adjusted":0}`)
	if held := stored(target); !reflect.DeepEqual(held, want) {
		t.Errorf("a second restore changed the symptoms to %v, want %v", held, want)
	}

	// What the account already has is its own: the file changes none of it.
	own := newJourney(t, "own-symptoms-kept@example.com", "UTC")
	create(own, "hot  FLUSH", "☀️", "#0F0F0F")
	own.restore(t, file, `{"ok":true,"added":1,"skipped":0,"rejected":0,"adjusted":0}`)
	kept := map[string]string{"hot FLUSH": "☀️ #0F0F0F hidden=false"}
	for name, values := range want {
		if name != "Hot flush" {
			kept[name] = values
		}
	}
	if held := stored(own); !reflect.DeepEqual(held, kept) {
		t.Errorf("a restore beside an own symptom leaves %v, want %v", held, kept)
	}

	// The page that lists them shows the hidden ones among the hidden.
	if page := target.send(t, http.MethodGet, "/settings", "", ""); !strings.Contains(page, "Never logged") {
		t.Error("the settings page does not show a restored symptom")
	}
	if held := stored(newJourney(t, "own-symptoms-neighbour@example.com", "UTC")); len(held) != 0 {
		t.Errorf("another account of the instance got %v", held)
	}
}
