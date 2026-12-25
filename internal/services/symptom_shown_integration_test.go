package services

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

func TestSymptomShownWritesOnSQLite(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	assertSymptomShownWrites(t, database)
}

func TestSymptomShownWritesOnPostgres(t *testing.T) {
	_, database := newDayServicePostgresIntegration(t)
	assertSymptomShownWrites(t, database)
}

// assertSymptomShownWrites holds an outdated form against a symptom another
// page changed: what was not touched stays, what was touched over a newer value
// refuses and writes nothing.
func assertSymptomShownWrites(t *testing.T, database *gorm.DB) {
	t.Helper()

	ctx := context.Background()
	user := createDayServiceTestUser(t, database, "symptom-shown@example.com")
	service := NewSymptomService(db.NewRepositories(database).Symptoms)

	created, err := service.CreateSymptomForUser(ctx, user.ID, "Alpha", "A", "#ff0000")
	if err != nil {
		t.Fatalf("create symptom: %v", err)
	}
	shown := func(name string, icon string) SymptomShown {
		return SymptomShown{Name: &name, Icon: &icon}
	}
	outdated := shown("Alpha", "A")

	steps := []struct {
		label      string
		name, icon string
		shown      SymptomShown
		wantErr    error
		wantName   string
		wantIcon   string
	}{
		{"another page renames", "Beta", "A", outdated, nil, "Beta", "A"},
		{"outdated icon change keeps the newer name", "Alpha", "B", outdated, nil, "Beta", "B"},
		{"outdated name change keeps the newer icon", "Gamma", "A", shown("Beta", "A"), nil, "Gamma", "B"},
		{"touched name over a newer one", "Delta", "A", outdated, ErrSymptomChangedElsewhere, "Gamma", "B"},
		{"touched icon over a newer one", "Alpha", "C", outdated, ErrSymptomChangedElsewhere, "Gamma", "B"},
		{"one refused field writes neither", "Gamma", "C", shown("Gamma", "A"), ErrSymptomChangedElsewhere, "Gamma", "B"},
		{"already holding the sent value", "Gamma", "B", outdated, nil, "Gamma", "B"},
		{"no base values writes as sent", "Alpha", "A", SymptomShown{}, nil, "Alpha", "A"},
	}
	for _, step := range steps {
		_, err := service.UpdateSymptomFromPage(ctx, user.ID, created.ID, step.name, step.icon, "", step.shown)
		if !errors.Is(err, step.wantErr) {
			t.Fatalf("%s: error %v, want %v", step.label, err, step.wantErr)
		}
		stored := models.SymptomType{}
		if err := database.First(&stored, created.ID).Error; err != nil {
			t.Fatalf("%s: reload: %v", step.label, err)
		}
		if stored.Name != step.wantName || stored.Icon != step.wantIcon {
			t.Fatalf("%s: stored %q %q, want %q %q", step.label, stored.Name, stored.Icon, step.wantName, step.wantIcon)
		}
	}

	// An untouched outdated name is not judged as a new one, so another symptom
	// having taken it since does not refuse the icon.
	if _, err := service.UpdateSymptomForUser(ctx, user.ID, created.ID, "Epsilon", "A", ""); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := service.CreateSymptomForUser(ctx, user.ID, "Alpha", "A", ""); err != nil {
		t.Fatalf("take the old name: %v", err)
	}
	updated, err := service.UpdateSymptomFromPage(ctx, user.ID, created.ID, "Alpha", "D", "", outdated)
	if err != nil || updated.Name != "Epsilon" || updated.Icon != "D" {
		t.Fatalf("icon change from a page whose name was taken since: %q %q %v", updated.Name, updated.Icon, err)
	}
}
