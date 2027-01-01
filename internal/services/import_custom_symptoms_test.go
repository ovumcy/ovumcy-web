package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// ownSymptoms lists an account's custom symptoms as the database holds them.
func ownSymptoms(t *testing.T, database *gorm.DB, userID uint) map[string]string {
	t.Helper()
	var rows []models.SymptomType
	if err := database.Where("user_id = ? AND is_builtin = ?", userID, false).Find(&rows).Error; err != nil {
		t.Fatalf("read symptoms: %v", err)
	}
	held := make(map[string]string, len(rows))
	for _, row := range rows {
		held[row.Name] = fmt.Sprintf("%s %s hidden=%t", row.Icon, row.Color, row.ArchivedAt != nil)
	}
	return held
}

// The list is untrusted like the days: each of its symptoms meets the rules of
// the symptom form, and one the rules refuse leaves the rest of the file alone.
func TestARestoreHoldsTheListedSymptomsToTheFormsRules(t *testing.T) {
	long := strings.Repeat("x", 41)
	for _, test := range []struct {
		name, file string
		want       map[string]string
		result     ImportResult
	}{
		{"no list", `{"entries":[{"date":"2026-04-01","other_symptoms":["Ache"]}]}`,
			map[string]string{"Ache": "✨ #E8799F hidden=false"}, ImportResult{Added: 1}},
		{"null", `{"entries":[{"date":"2026-04-01"}],"custom_symptoms":null}`, map[string]string{}, ImportResult{Added: 1}},
		{"no days at all", `{"custom_symptoms":[{"name":"Ache","icon":"🦷","color":"#abcdef","hidden":true}]}`,
			map[string]string{"Ache": "🦷 #ABCDEF hidden=true"}, ImportResult{}},
		{"a day that names it in another spelling", `{"entries":[{"date":"2026-04-01","other_symptoms":["ACHE"]}],"custom_symptoms":[{"name":" jaw  ache "},{"name":"Ache","icon":"🦷","color":"#112233"}]}`,
			map[string]string{"jaw ache": "✨ #E8799F hidden=false", "Ache": "🦷 #112233 hidden=false"}, ImportResult{Added: 1}},
		{"a repeated name keeps the first", `{"custom_symptoms":[{"name":"Ache","icon":"🦷","color":"#112233"},{"name":"aCHE","icon":"🔥","color":"#445566","hidden":true}]}`,
			map[string]string{"Ache": "🦷 #112233 hidden=false"}, ImportResult{}},
		{"a built-in name", `{"custom_symptoms":[{"name":"Cramps","icon":"🦷","color":"#112233","hidden":true},{"name":"Спазмы","hidden":true},{"name":"Ache"}]}`,
			map[string]string{"Ache": "✨ #E8799F hidden=false"}, ImportResult{}},
		{"names the rules refuse", `{"custom_symptoms":[null,{},{"name":""},{"name":"  "},{"name":"<b>"},{"name":"` + long + `"},{"name":"Ache"}]}`,
			map[string]string{"Ache": "✨ #E8799F hidden=false"}, ImportResult{}},
		{"an icon and a colour the rules refuse", `{"custom_symptoms":[{"name":"One","icon":"<i>","color":"red"},{"name":"Two","icon":"?","color":"#12345","hidden":true},{"name":"Three","icon":"` + long + `","color":"#112233"}]}`,
			map[string]string{"One": "✨ #E8799F hidden=false", "Two": "✨ #E8799F hidden=true", "Three": "✨ #112233 hidden=false"}, ImportResult{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, database := newDayServiceIntegration(t)
			user := createDayServiceTestUser(t, database, "import-list@example.com")
			service := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms, "Спазмы"))

			result, err := service.ImportJSON(ownerCtx(user.ID), user.ID, []byte(test.file), time.UTC)
			if err != nil || result != test.result {
				t.Fatalf("restore gave %+v, %v; want %+v", result, err, test.result)
			}
			if held := ownSymptoms(t, database, user.ID); !reflect.DeepEqual(held, test.want) {
				t.Errorf("the account holds %v, want %v", held, test.want)
			}
			var builtins []models.SymptomType
			if err := database.Where("user_id = ? AND is_builtin = ? AND archived_at IS NOT NULL", user.ID, true).Find(&builtins).Error; err != nil || len(builtins) != 0 {
				t.Errorf("the file hid built-in symptoms %v (%v)", builtins, err)
			}
		})
	}
}

// A list that is no list of symptoms, or is past the bound on a file's lists,
// refuses the file as a wrong list of days does; nothing of it is stored.
func TestARestoreRefusesAFileWithAWrongSymptomList(t *testing.T) {
	for _, test := range []struct {
		name, list string
		want       error
	}{
		{"a word", `"x"`, ErrImportMalformed},
		{"an object", `{}`, ErrImportMalformed},
		{"names alone", `["Ache"]`, ErrImportMalformed},
		{"a number for a name", `[{"name":1}]`, ErrImportMalformed},
		{"a word for hidden", `[{"name":"Ache","hidden":"yes"}]`, ErrImportMalformed},
		{"more than a file may list", `[` + strings.Repeat(`{},`, MaxImportEntries) + `{}]`, ErrImportTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, database := newDayServiceIntegration(t)
			user := createDayServiceTestUser(t, database, "import-wrong-list@example.com")
			service := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms))

			raw := `{"entries":[{"date":"2026-04-01"}],"custom_symptoms":` + test.list + `}`
			if _, err := service.ImportJSON(ownerCtx(user.ID), user.ID, []byte(raw), time.UTC); !errors.Is(err, test.want) {
				t.Errorf("restore gave %v, want %v", err, test.want)
			}
			if days, held := storedDayCount(t, database, user.ID), ownSymptoms(t, database, user.ID); days != 0 || len(held) != 0 {
				t.Errorf("a refused file left %d days and the symptoms %v", days, held)
			}
		})
	}
}

// The listed symptoms and those only a day names fill the same 200 places, the
// hidden ones included, and one more refuses the file whole.
func TestListedSymptomsCountTowardTheOwnersLimit(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	service := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms))
	restore := func(email string, listed int) (map[string]string, int64, error) {
		t.Helper()
		user := createDayServiceTestUser(t, database, email)
		list := make([]ExportCustomSymptom, 0, listed)
		for index, name := range customSymptomNames("listed", listed) {
			list = append(list, ExportCustomSymptom{Name: name, Hidden: index%2 == 0})
		}
		raw, err := json.Marshal(map[string]any{
			"entries":         []ExportJSONEntry{{Date: "2026-04-01", OtherSymptoms: []string{"listed-0000", "only on the day"}}},
			"custom_symptoms": list,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
		return ownSymptoms(t, database, user.ID), storedDayCount(t, database, user.ID), err
	}

	if held, days, err := restore("list-fits@example.com", MaxCustomSymptomsPerOwner-1); err != nil || len(held) != 200 || days != 1 {
		t.Errorf("a file that fills the account left %d symptoms and %d days, %v; want 200 and 1", len(held), days, err)
	}
	if held, days, err := restore("list-over@example.com", MaxCustomSymptomsPerOwner); !errors.Is(err, ErrImportTooManyCustomSymptoms) || len(held) != 0 || days != 0 {
		t.Errorf("a file past the limit left %d symptoms and %d days, %v; want none and ErrImportTooManyCustomSymptoms", len(held), days, err)
	}
	if held, days, err := restore("list-alone-over@example.com", MaxCustomSymptomsPerOwner+1); !errors.Is(err, ErrImportTooManyCustomSymptoms) || len(held) != 0 || days != 0 {
		t.Errorf("a file whose list alone is past the limit left %d symptoms and %d days, %v; want none and ErrImportTooManyCustomSymptoms", len(held), days, err)
	}
}

// failingSymptomHider cannot hide, the way a failed UPDATE reaches the restore.
type failingSymptomHider struct{ ImportSymptomReconciler }

func (failingSymptomHider) ArchiveSymptomForUser(context.Context, uint, uint, time.Time) error {
	return fmt.Errorf("%w: disk I/O error", ErrArchiveSymptomFailed)
}

// A symptom that cannot be hidden must not stay behind in view: a later restore
// of the file would find it there and leave it so.
func TestARestoreThatCannotHideASymptomLeavesNothing(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	symptomService := NewSymptomService(db.NewRepositories(database).Symptoms)
	user := createDayServiceTestUser(t, database, "import-hide-fails@example.com")
	service := newImportServiceIntegration(t, database, symptomService)
	bind := service.symptomsInTx
	raw := []byte(`{"entries":[{"date":"2026-04-01"}],"last_period_start":"2026-04-01","custom_symptoms":[{"name":"Shown"},{"name":"Hidden","hidden":true}]}`)

	service.BindSymptomsInTx(func(tx DayLogRepository) ImportSymptomReconciler { return failingSymptomHider{bind(tx)} })
	if _, err := service.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC); !errors.Is(err, ErrImportWriteFailed) {
		t.Fatalf("restore gave %v, want ErrImportWriteFailed", err)
	}
	var account models.User
	if err := database.First(&account, user.ID).Error; err != nil {
		t.Fatal(err)
	}
	if days, held := storedDayCount(t, database, user.ID), ownSymptoms(t, database, user.ID); days != 0 || len(held) != 0 || account.LastPeriodStart != nil {
		t.Errorf("a failed restore left %d days, the symptoms %v and the start %v", days, held, account.LastPeriodStart)
	}

	service.BindSymptomsInTx(bind)
	if _, err := service.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC); err != nil {
		t.Fatalf("the next restore: %v", err)
	}
	want := map[string]string{"Shown": "✨ #E8799F hidden=false", "Hidden": "✨ #E8799F hidden=true"}
	if held := ownSymptoms(t, database, user.ID); !reflect.DeepEqual(held, want) {
		t.Errorf("the account holds %v, want %v", held, want)
	}
}

// The list speaks for itself: it is restored also where the account already has
// every day of the file, and the day stays as it is.
func TestARestoreCreatesListedSymptomsBesideDaysItSkips(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	user := createDayServiceTestUser(t, database, "import-list-skipped-days@example.com")
	day := models.DailyLog{UserID: user.ID, Date: time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC), Notes: "original", CycleFactorKeys: []string{}}
	if err := database.Create(&day).Error; err != nil {
		t.Fatal(err)
	}
	service := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms))

	raw := `{"entries":[{"date":"2026-04-10","other_symptoms":["Listed","Ghost ache"]}],"custom_symptoms":[{"name":"Listed","icon":"🦷","color":"#112233"}]}`
	result, err := service.ImportJSON(ownerCtx(user.ID), user.ID, []byte(raw), time.UTC)
	if err != nil || result != (ImportResult{Skipped: 1}) {
		t.Fatalf("restore gave %+v, %v; want one skipped day", result, err)
	}
	if held, want := ownSymptoms(t, database, user.ID), map[string]string{"Listed": "🦷 #112233 hidden=false"}; !reflect.DeepEqual(held, want) {
		t.Errorf("the account holds %v, want %v", held, want)
	}
	var stored models.DailyLog
	if err := database.First(&stored, day.ID).Error; err != nil || stored.Notes != "original" || len(stored.SymptomIDs) != 0 {
		t.Errorf("the skipped day became %+v (%v)", stored, err)
	}
}
