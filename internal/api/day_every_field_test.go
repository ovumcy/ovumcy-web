package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Every day field is named by hand in several places: the columns the locking
// read selects, the request types and the partial write, the day answer and the
// two rendered day forms. The tests in this file walk models.DailyLog by
// reflection, so a field added to it fails until it is described here and then
// fails in every place that does not name it. What the account hides and the
// export files are walked the same way in the services package.

// everyDayField describes one day field for the HTTP surface.
type everyDayField struct {
	wire string
	// sent is a value that differs from an empty day's, as a client sends it.
	sent any
	// column is what the row holds afterwards, written out by hand.
	column any
	// parent is the model field without which this one is not kept.
	parent string
	// hideable says an account setting can take the field out of the day forms.
	hideable bool
	// noInput, noAnswerDifference and noControl exempt the field from one group;
	// each is the reason, and each is checked to still be needed.
	noInput            string
	noAnswerDifference string
	noControl          string
}

const everyDayDerivedMucus = "derived from mucus_sensation and mucus_appearance"

func everyDayFields(symptomID uint) map[string]everyDayField {
	return map[string]everyDayField{
		"IsPeriod": {wire: "is_period", sent: true, column: true},
		"CycleStart": {wire: "cycle_start", sent: true, column: true, parent: "IsPeriod",
			noInput:   "set by marking a cycle start, never stated as a value of the day",
			noControl: "a button of its own and an inline question mark it"},
		"IsUncertain": {wire: "is_uncertain", sent: true, column: true, parent: "IsPeriod",
			noInput:   "set by the answer given while marking a cycle start",
			noControl: "asked only while marking a cycle start"},
		"Flow":            {wire: "flow", sent: "heavy", column: "heavy", parent: "IsPeriod"},
		"Mood":            {wire: "mood", sent: 4, column: 4},
		"SexActivity":     {wire: "sex_activity", sent: "protected", column: "protected", hideable: true},
		"BBT":             {wire: "bbt", sent: 36.55, column: 36.55, hideable: true},
		"BBTExcluded":     {wire: "bbt_excluded", sent: true, column: true, parent: "BBT", hideable: true},
		"BBTTimeMinutes":  {wire: "bbt_time", sent: "06:45", column: 405, parent: "BBT", hideable: true},
		"BBTSite":         {wire: "bbt_site", sent: "oral", column: "oral", parent: "BBT", hideable: true},
		"NewThermometer":  {wire: "new_thermometer", sent: true, column: true, parent: "BBT", hideable: true},
		"CervicalMucus":   {wire: "cervical_mucus", sent: "eggwhite", column: "eggwhite", hideable: true, noAnswerDifference: everyDayDerivedMucus, noControl: everyDayDerivedMucus},
		"MucusSensation":  {wire: "mucus_sensation", sent: "wet", column: "wet", hideable: true},
		"MucusAppearance": {wire: "mucus_appearance", sent: "stretchy", column: "stretchy", hideable: true},
		"PregnancyTest":   {wire: "pregnancy_test", sent: "negative", column: "negative"},
		"LHTest":          {wire: "lh_test", sent: "positive", column: "positive", hideable: true},
		"CycleFactorKeys": {wire: "cycle_factor_keys", sent: []string{"stress"}, column: []string{"stress"}, hideable: true},
		"SymptomIDs":      {wire: "symptom_ids", sent: []uint{symptomID}, column: []uint{symptomID}},
		"Notes":           {wire: "notes", sent: "every field note", column: "every field note", hideable: true},
	}
}

// everyDayNonData is what a DailyLog holds beside what a person records.
var everyDayNonData = map[string]string{
	"ID":                 "row identity",
	"UserID":             "owner of the row",
	"Date":               "the day's key, taken from the path",
	"AutoFilled":         "provenance of an auto-filled period day",
	"CreatedAt":          "row timestamp",
	"UpdatedAt":          "row timestamp",
	"HasSpottingSymptom": "read-time context, not stored",
	"NoteLeftOut":        "read-time context, not stored",
}

// walkEveryDayField returns the model's day fields in declaration order, and
// fails on a model field neither table knows.
func walkEveryDayField(t *testing.T, fields map[string]everyDayField) []string {
	t.Helper()
	model := reflect.TypeOf(models.DailyLog{})
	var names []string
	for index := range model.NumField() {
		name := model.Field(index).Name
		_, data := fields[name]
		_, other := everyDayNonData[name]
		switch {
		case data == other:
			t.Fatalf("DailyLog.%s must stand in exactly one of everyDayFields and everyDayNonData", name)
		case data:
			names = append(names, name)
		}
	}
	if len(names) != len(fields) || model.NumField() != len(fields)+len(everyDayNonData) {
		t.Fatalf("a table names a field DailyLog does not have")
	}
	return names
}

// setDayColumn puts a column value written in the table into a model field.
func setDayColumn(row *models.DailyLog, name string, value any) {
	target := reflect.ValueOf(row).Elem().FieldByName(name)
	source := reflect.ValueOf(value)
	if target.Kind() == reflect.Pointer {
		pointer := reflect.New(target.Type().Elem())
		pointer.Elem().Set(source.Convert(target.Type().Elem()))
		source = pointer
	}
	target.Set(source)
}

// everyDayColumn spells a model field's content: "" for nothing recorded.
func everyDayColumn(row models.DailyLog, name string) string {
	value := reflect.ValueOf(row).FieldByName(name)
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return ""
		}
		value = value.Elem()
	} else if value.IsZero() || (value.Kind() == reflect.Slice && value.Len() == 0) || value.Interface() == "none" {
		return ""
	}
	return fmt.Sprint(value.Interface())
}

func fullEveryDayRow(fields map[string]everyDayField) models.DailyLog {
	var row models.DailyLog
	for name, field := range fields {
		setDayColumn(&row, name, field.column)
	}
	return row
}

type everyDayScene struct {
	dayShownPage
	fields map[string]everyDayField
	names  []string
}

func newEveryDayScene(t *testing.T, email string) everyDayScene {
	t.Helper()
	page := newDayShownPage(t, email, models.DailyLog{})
	symptom := models.SymptomType{UserID: page.user.ID, Name: "Every field", Icon: "x", Color: "#112233"}
	if err := page.db.Create(&symptom).Error; err != nil {
		t.Fatalf("seed symptom: %v", err)
	}
	fields := everyDayFields(symptom.ID)
	scene := everyDayScene{dayShownPage: page, fields: fields, names: walkEveryDayField(t, fields)}
	scene.showFields(t, true)
	return scene
}

func (scene everyDayScene) showFields(t *testing.T, shown bool) {
	t.Helper()
	if err := scene.db.Model(&models.User{}).Where("id = ?", scene.user.ID).Updates(map[string]any{
		"track_bbt": shown, "track_bbt_details": shown, "track_cervical_mucus": shown, "track_lh_test": shown,
		"hide_sex_chip": !shown, "hide_cycle_factors": !shown, "hide_notes_field": !shown,
	}).Error; err != nil {
		t.Fatalf("set field visibility: %v", err)
	}
}

// seed replaces the account's days with the one row.
func (scene everyDayScene) seed(t *testing.T, row models.DailyLog) {
	t.Helper()
	scene.clear(t)
	row.UserID, row.Date = scene.user.ID, scene.day
	if err := scene.db.Create(&row).Error; err != nil {
		t.Fatalf("seed day: %v", err)
	}
}

func (scene everyDayScene) clear(t *testing.T) {
	t.Helper()
	if err := scene.db.Where("user_id = ?", scene.user.ID).Delete(&models.DailyLog{}).Error; err != nil {
		t.Fatalf("clear days: %v", err)
	}
}

// parentsOf is a row holding only what the field needs in order to be kept.
func (scene everyDayScene) parentsOf(name string) models.DailyLog {
	var row models.DailyLog
	if parent := scene.fields[name].parent; parent != "" {
		setDayColumn(&row, parent, scene.fields[parent].column)
	}
	return row
}

// write sends the values to the day route, as JSON or as a form, and returns
// the status.
func (scene everyDayScene) write(t *testing.T, method string, transport string, values map[string]any) int {
	t.Helper()
	contentType := "application/json"
	var body string
	if transport == "json" {
		encoded, err := json.Marshal(values)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		body = string(encoded)
	} else {
		contentType = "application/x-www-form-urlencoded"
		form := url.Values{}
		for key, value := range values {
			list := reflect.ValueOf(value)
			if list.Kind() != reflect.Slice {
				form.Add(key, fmt.Sprint(value))
				continue
			}
			for index := range list.Len() {
				form.Add(key, fmt.Sprint(list.Index(index).Interface()))
			}
		}
		body = form.Encode()
	}
	request, _ := http.NewRequest(method, "/api/v1/days/"+scene.date, strings.NewReader(body))
	request.Header.Set("Cookie", scene.cookie)
	request.Header.Set("Content-Type", contentType)
	bindDayWriteForTest(t, request, scene.user.ID)
	response, err := scene.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("%s day: %v", method, err)
	}
	_ = response.Body.Close()
	return response.StatusCode
}

// TestEveryDayFieldSurvivesAWriteOfAnotherField is the storage group: the write
// saves back every column of the row its locking read selected.
func TestEveryDayFieldSurvivesAWriteOfAnotherField(t *testing.T) {
	t.Parallel()
	scene := newEveryDayScene(t, "every-field-storage@example.com")
	for _, name := range scene.names {
		field := scene.fields[name]
		other := map[string]any{"mood": 2}
		if name == "Mood" {
			other = map[string]any{"notes": "another field"}
		}
		scene.seed(t, fullEveryDayRow(scene.fields))
		if status := scene.write(t, http.MethodPatch, "json", other); status != http.StatusOK {
			t.Fatalf("storage: %s: writing another field answered %d", field.wire, status)
		}
		if got := everyDayColumn(scene.stored(t), name); got != fmt.Sprint(field.column) {
			t.Errorf("storage: %s (%s): after a write of another field the column holds %q, want %v", name, field.wire, got, field.column)
		}
	}
}

// TestEveryDayFieldIsWrittenByTheAPI is the input group: a full write onto a new
// and onto a stored day, a partial write of the field alone, and the refusal of
// a partial write based on a value that is not the stored one.
func TestEveryDayFieldIsWrittenByTheAPI(t *testing.T) {
	t.Parallel()
	scene := newEveryDayScene(t, "every-field-input@example.com")

	whole := map[string]any{}
	for _, field := range scene.fields {
		if field.noInput == "" {
			whole[field.wire] = field.sent
		}
	}
	for _, stored := range []bool{false, true} {
		scene.clear(t)
		if stored {
			scene.seed(t, models.DailyLog{})
		}
		if status := scene.write(t, http.MethodPut, "json", whole); status != http.StatusOK {
			t.Fatalf("input: full write (stored day %v) answered %d", stored, status)
		}
		row := scene.stored(t)
		for _, name := range scene.names {
			field := scene.fields[name]
			if field.noInput != "" {
				continue
			}
			if got := everyDayColumn(row, name); got != fmt.Sprint(field.column) {
				t.Errorf("input: %s (%s): full write (stored day %v) left %q, want %v", name, field.wire, stored, got, field.column)
			}
		}
	}

	for _, name := range scene.names {
		field := scene.fields[name]
		if field.noInput != "" {
			scene.seed(t, scene.parentsOf(name))
			status := scene.write(t, http.MethodPatch, "json", map[string]any{field.wire: field.sent})
			if got := everyDayColumn(scene.stored(t), name); status != http.StatusOK || got != "" {
				t.Errorf("input: %s (%s): exempt as %q, yet a write answered %d and stored %q", name, field.wire, field.noInput, status, got)
			}
			continue
		}
		for _, transport := range []string{"json", "form"} {
			scene.seed(t, scene.parentsOf(name))
			status := scene.write(t, http.MethodPatch, transport, map[string]any{field.wire: field.sent})
			if got := everyDayColumn(scene.stored(t), name); status != http.StatusOK || got != fmt.Sprint(field.column) {
				t.Errorf("input: %s (%s): %s partial write answered %d and stored %q, want %v", name, field.wire, transport, status, got, field.column)
			}
			scene.seed(t, scene.parentsOf(name))
			status = scene.write(t, http.MethodPatch, transport, map[string]any{field.wire: field.sent, "base_" + field.wire: field.sent})
			if got := everyDayColumn(scene.stored(t), name); status != http.StatusConflict || got != "" {
				t.Errorf("input: %s (%s): %s write on an outdated base answered %d and stored %q, want 409 and nothing", name, field.wire, transport, status, got)
			}
		}
	}
}

// TestEveryHideableDayFieldIsHeldWhileHidden: a form of an account that hides a
// field neither clears it nor is told that a new value of it was saved.
func TestEveryHideableDayFieldIsHeldWhileHidden(t *testing.T) {
	t.Parallel()
	scene := newEveryDayScene(t, "every-field-hidden@example.com")
	scene.showFields(t, false)
	for _, name := range scene.names {
		field := scene.fields[name]
		if field.noInput != "" || name == "IsPeriod" {
			continue
		}
		scene.seed(t, fullEveryDayRow(scene.fields))
		// A form that states the period and nothing else: a shown field is
		// cleared by it, a hidden one is kept.
		status := scene.write(t, http.MethodPut, "form", map[string]any{"is_period": true})
		got := everyDayColumn(scene.stored(t), name)
		if status != http.StatusOK || (got == fmt.Sprint(field.column)) != field.hideable {
			t.Errorf("rules: %s (%s): hideable=%v, yet a full form write answered %d and left %q", name, field.wire, field.hideable, status, got)
		}
		if !field.hideable {
			continue
		}
		scene.seed(t, scene.parentsOf(name))
		status = scene.write(t, http.MethodPatch, "form", map[string]any{field.wire: field.sent, "base_" + field.wire: ""})
		if got := everyDayColumn(scene.stored(t), name); status != http.StatusConflict || got != "" {
			t.Errorf("rules: %s (%s): a new value of the hidden field answered %d and stored %q, want 409 and nothing", name, field.wire, status, got)
		}
	}
}

// TestEveryDayFieldIsInTheDayAnswer is the answer half of the output group.
func TestEveryDayFieldIsInTheDayAnswer(t *testing.T) {
	t.Parallel()
	fields := everyDayFields(7)
	encode := func(row models.DailyLog) string {
		encoded, err := json.Marshal(newDayResponse(row))
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		return string(encoded)
	}
	for _, name := range walkEveryDayField(t, fields) {
		full := fullEveryDayRow(fields)
		// A dependent field goes first, so that it cannot answer for its parent.
		for child, field := range fields {
			if field.parent == name {
				reflect.ValueOf(&full).Elem().FieldByName(child).SetZero()
			}
		}
		emptied := full
		reflect.ValueOf(&emptied).Elem().FieldByName(name).SetZero()
		same := encode(full) == encode(emptied)
		if exempt := fields[name].noAnswerDifference; same != (exempt != "") {
			t.Errorf("output: %s (%s): day answer unchanged without it = %v, exemption %q", name, fields[name].wire, same, exempt)
		}
	}
}

// TestEveryDayFieldHasAControlInBothDayForms is the markup group.
func TestEveryDayFieldHasAControlInBothDayForms(t *testing.T) {
	t.Parallel()
	scene := newEveryDayScene(t, "every-field-markup@example.com")
	for form, page := range map[string]struct{ path, flag string }{
		"calendar":  {path: "/calendar/day/" + scene.date + "?mode=edit", flag: "data-day-editor-form"},
		"dashboard": {path: "/dashboard", flag: "data-dashboard-save-form"},
	} {
		rendered := renderNoJSForm(t, scene.app, page.path, authCookieMap(t, scene.cookie), formWithFlag(page.flag))
		var controls []string
		for _, control := range htmlFindElements(rendered.node, func(node *html.Node) bool {
			return node.Type == html.ElementNode && slices.Contains([]string{"input", "textarea", "select"}, node.Data) && htmlAttr(node, "type") != "hidden"
		}) {
			controls = append(controls, htmlAttr(control, "name"))
		}
		for _, name := range scene.names {
			field := scene.fields[name]
			if has := slices.Contains(controls, field.wire); has == (field.noControl != "") {
				t.Errorf("markup: %s (%s): %s form has a control = %v, exemption %q", name, field.wire, form, has, field.noControl)
			}
		}
	}
}
