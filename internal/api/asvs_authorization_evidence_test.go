package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"go/types"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/ovumcy/ovumcy-web/internal/testpackages"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// Evidence for the ASVS 5.0 authorization requirements at the level of single
// fields. docs/security/authorization.md says who sets each stored field and
// whether its owner sees it; these tests hold the document to the stored records
// and the running app to the document.

// authorizationRecords are the stored records the document describes.
var authorizationRecords = []any{
	models.User{}, models.DailyLog{}, models.SymptomType{},
	models.CycleDayReminder{}, models.OIDCIdentity{}, models.AuthSession{},
}

type documentedField struct {
	setBy, shown string
}

func readAuthorizationDocument(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "security", "authorization.md"))
	if err != nil {
		t.Fatalf("read the authorization document: %v", err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func documentSection(t *testing.T, document, heading string) string {
	t.Helper()
	_, section, found := strings.Cut(document, "\n"+heading+"\n")
	if !found {
		t.Fatalf("the authorization document has no section %q", heading)
	}
	section, _, _ = strings.Cut(section, "\n#")
	return section
}

var backquoted = regexp.MustCompile("`([^`]+)`")

func documentedFields(t *testing.T, document, table string) map[string]documentedField {
	t.Helper()
	fields := map[string]documentedField{}
	for line := range strings.Lines(documentSection(t, document, "### `"+table+"`")) {
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 3 {
			continue
		}
		for _, match := range backquoted.FindAllStringSubmatch(cells[0], -1) {
			if _, twice := fields[match[1]]; twice {
				t.Errorf("%s.%s is documented twice", table, match[1])
			}
			fields[match[1]] = documentedField{setBy: strings.TrimSpace(cells[1]), shown: strings.TrimSpace(cells[2])}
		}
	}
	return fields
}

func parsedRecord(t *testing.T, record any) *schema.Schema {
	t.Helper()
	parsed, err := schema.Parse(record, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("parse %T: %v", record, err)
	}
	return parsed
}

// ASVS V8.1.2: the document gives every stored field one rule for who sets it
// and one for whether it is shown, and names every table there is.
func TestASVS_V8_1_2_EveryStoredFieldHasADocumentedRule(t *testing.T) {
	document := readAuthorizationDocument(t)
	described := map[string]bool{}
	for _, record := range authorizationRecords {
		parsed := parsedRecord(t, record)
		described[parsed.Table] = true
		fields := documentedFields(t, document, parsed.Table)
		for _, column := range parsed.DBNames {
			field, found := fields[column]
			if !found {
				t.Errorf("%s.%s has no documented rule", parsed.Table, column)
				continue
			}
			if !strings.HasPrefix(field.setBy, "Owner") && !strings.HasPrefix(field.setBy, "Server") {
				t.Errorf("%s.%s: set by %q, want Owner or Server", parsed.Table, column, field.setBy)
			}
			if !regexp.MustCompile(`^(Yes|No|In part|Indirectly)\b`).MatchString(field.shown) {
				t.Errorf("%s.%s: shown %q, want Yes, No, In part or Indirectly", parsed.Table, column, field.shown)
			}
			delete(fields, column)
		}
		for column := range fields {
			t.Errorf("the document describes %s.%s, which is not stored", parsed.Table, column)
		}
	}
	for _, match := range backquoted.FindAllStringSubmatch(documentSection(t, document, "### Internal Tables"), -1) {
		described[match[1]] = true
	}

	owner := newInputEvidenceOwner(t, "asvs-812@example.com", true)
	tables, err := owner.database.Migrator().GetTables()
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	for _, table := range tables {
		if !described[table] && !strings.HasPrefix(table, "sqlite_") && table != "schema_migrations" {
			t.Errorf("the table %s is not in the document", table)
		}
		delete(described, table)
	}
	for table := range described {
		t.Errorf("the document names the table %s, which does not exist", table)
	}
}

const (
	injectedText = "w655-injected"
	injectedInt  = 777655
	injectedYear = 2031
)

// injectedServerFields is a body that names every field the document says the
// server sets, under its column name and its Go name.
func injectedServerFields(t *testing.T, document string, otherOwner uint) map[string]any {
	t.Helper()
	body := map[string]any{}
	for _, record := range authorizationRecords {
		parsed := parsedRecord(t, record)
		fields := documentedFields(t, document, parsed.Table)
		for _, column := range parsed.DBNames {
			if !strings.HasPrefix(fields[column].setBy, "Server") {
				continue
			}
			field := parsed.LookUpField(column)
			kind := field.FieldType
			if kind.Kind() == reflect.Pointer {
				kind = kind.Elem()
			}
			var value any
			switch {
			case column == "user_id":
				value = otherOwner
			case kind == reflect.TypeFor[time.Time]():
				value = fmt.Sprintf("%d-02-03T00:00:00Z", injectedYear)
			case kind.Kind() == reflect.Bool:
				// onboarding_completed and local_auth_enabled are true on the account
				// under test, every other server-set flag is false.
				value = column != "onboarding_completed" && column != "local_auth_enabled"
			case kind.Kind() == reflect.String:
				value = injectedText
			default:
				value = injectedInt
			}
			body[column], body[field.Name] = value, value
		}
	}
	if len(body) < 60 {
		t.Fatalf("collected %d names of server-set fields; the document lists far more", len(body))
	}
	return body
}

// storedServerFields reads every row of the described tables and returns the
// server-set fields as "table/key/column" → value.
func storedServerFields(t *testing.T, document string, database *gorm.DB) map[string]any {
	t.Helper()
	stored := map[string]any{}
	for _, record := range authorizationRecords {
		parsed := parsedRecord(t, record)
		fields := documentedFields(t, document, parsed.Table)
		rows := reflect.New(reflect.SliceOf(parsed.ModelType))
		if err := database.Find(rows.Interface()).Error; err != nil {
			t.Fatalf("read %s: %v", parsed.Table, err)
		}
		for i := range rows.Elem().Len() {
			row := rows.Elem().Index(i)
			key := row.FieldByName(parsed.PrimaryFields[0].Name).Interface()
			// The server adds the built-in symptoms itself, flag set, on first use.
			symptom, isSymptom := row.Interface().(models.SymptomType)
			builtin := isSymptom && slices.ContainsFunc(models.DefaultBuiltinSymptoms(), func(known models.BuiltinSymptom) bool {
				return known.Name == symptom.Name
			})
			for _, column := range parsed.DBNames {
				if !strings.HasPrefix(fields[column].setBy, "Server") || builtin && column == "is_builtin" {
					continue
				}
				value := row.FieldByName(parsed.LookUpField(column).Name)
				if value.Kind() == reflect.Pointer {
					if value.IsNil() {
						continue
					}
					value = value.Elem()
				}
				stored[fmt.Sprintf("%s/%v/%s", parsed.Table, key, column)] = value.Interface()
			}
		}
	}
	return stored
}

// requireNothingInjected fails when a server-set field holds the injected value
// and did not before.
func requireNothingInjected(t *testing.T, what string, injected, before, after map[string]any) {
	t.Helper()
	for place, value := range after {
		previous, existed := before[place]
		if existed && reflect.DeepEqual(previous, value) {
			continue
		}
		column := place[strings.LastIndex(place, "/")+1:]
		taken := false
		switch value := value.(type) {
		case time.Time:
			taken = value.Year() == injectedYear
		default:
			taken = fmt.Sprint(value) == fmt.Sprint(injected[column])
		}
		if taken {
			t.Errorf("%s: %s took the value the request named (%v)", what, place, value)
		}
	}
}

func merged(base map[string]any, extra map[string]any) map[string]any {
	body := maps.Clone(base)
	maps.Copy(body, extra)
	return body
}

func formOf(body map[string]any) string {
	form := url.Values{}
	for name, value := range body {
		form.Set(name, fmt.Sprint(value))
	}
	return form.Encode()
}

func jsonOf(t *testing.T, body any) string {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode body: %v", err)
	}
	return string(encoded)
}

type injectedWrite struct {
	route, path string
	body        map[string]any
	// form is what the second write, the form, sends in place of these values,
	// so that it has something of its own to store; formPath is where, if not to
	// path.
	form     map[string]any
	formPath string
	// formOnly marks a route that reads the owner's choices from a form alone.
	formOnly bool
}

// storedOwnerFields reads every row of the described tables and returns the
// fields an owner sets, as one text to compare.
func storedOwnerFields(t *testing.T, document string, database *gorm.DB) string {
	t.Helper()
	var stored strings.Builder
	for _, record := range authorizationRecords {
		parsed := parsedRecord(t, record)
		fields := documentedFields(t, document, parsed.Table)
		rows := reflect.New(reflect.SliceOf(parsed.ModelType))
		if err := database.Order(parsed.PrimaryFieldDBNames[0]).Find(rows.Interface()).Error; err != nil {
			t.Fatalf("read %s: %v", parsed.Table, err)
		}
		for i := range rows.Elem().Len() {
			for _, column := range parsed.DBNames {
				if strings.HasPrefix(fields[column].setBy, "Owner") {
					value := reflect.Indirect(rows.Elem().Index(i).FieldByName(parsed.LookUpField(column).Name))
					fmt.Fprintf(&stored, "%s/%d/%s=%v\n", parsed.Table, i, column, value)
				}
			}
		}
	}
	return stored.String()
}

// writesWithoutFields are the signed-in routes that write but take no field to
// store: only a proof of identity, or nothing.
var writesWithoutFields = []string{
	"POST /logout",
	"POST /api/v1/onboarding/complete",
	"POST /api/v1/symptoms/:id/restore",
	"POST /api/v1/users/current/webhook/test",
	"POST /api/v1/users/current/password/step-up",
	"POST /api/v1/users/current/recovery-code",
	"PUT /api/v1/users/current/2fa",
	"POST /api/v1/users/current/data-wipe/validate",
	"POST /api/v1/users/current/data-wipe",
	"POST /api/v1/users/current/data-wipe/step-up",
	"POST /api/v1/users/current/deletion/step-up",
	"POST /api/v1/users/current/oidc/link/step-up",
	"POST /api/v1/users/current/oidc/link/confirm",
	"POST /api/v1/users/current/oidc/link/cancel",
	"POST /api/v1/users/current/sessions/step-up",
}

// ASVS V8.2.3: a request that names a field only the server sets does not
// change it. Every signed-in route that stores fields is sent a valid body plus
// all of those names, as JSON and as a form; the write is accepted, and no
// stored record of any account carries a value the request named.
func TestASVS_V8_2_3_NoWriteSetsAFieldOnlyTheServerSets(t *testing.T) {
	document := readAuthorizationDocument(t)
	owner := newInputEvidenceOwner(t, "asvs-823-owner@example.com", true)
	other := createOnboardingTestUser(t, owner.database, "asvs-823-other@example.com", "StrongPass1", true)
	injected := injectedServerFields(t, document, other.ID)
	covered := map[string]bool{}

	run := func(t *testing.T, sender inputEvidenceOwner, write injectedWrite) {
		method, _, _ := strings.Cut(write.route, " ")
		covered[write.route] = true
		for _, transport := range []string{"JSON", "form"} {
			t.Run(write.route+" "+transport, func(t *testing.T) {
				before, chosenBefore := storedServerFields(t, document, sender.database), storedOwnerFields(t, document, sender.database)
				body := merged(injected, write.body)
				var answer inputEvidenceAnswer
				if transport == "JSON" {
					answer = sender.sendJSON(t, method, write.path, jsonOf(t, body))
				} else {
					answer = sender.sendForm(t, method, cmp.Or(write.formPath, write.path), formOf(merged(body, write.form)))
				}
				requireAccepted(t, write.route, answer)
				if (transport == "form" || !write.formOnly) && storedOwnerFields(t, document, sender.database) == chosenBefore {
					t.Error("the write stored none of the owner's own values, so it proves nothing")
				}
				after := storedServerFields(t, document, sender.database)
				requireNothingInjected(t, write.route, injected, before, after)
			})
		}
	}

	requireAccepted(t, "switch period fill off", owner.sendJSON(t, http.MethodPatch, "/api/v1/users/current/cycle", `{"auto_period_fill":false}`))
	requireAccepted(t, "seed symptom", owner.sendJSON(t, http.MethodPost, "/api/v1/symptoms", `{"name":"Seeded","icon":"x","color":"#112233"}`))
	requireAccepted(t, "seed reminder", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/cycle-day-reminders", "cycle_day=5&remind_at_hour=8&label=seeded"))
	var symptom models.SymptomType
	if err := owner.database.Where("user_id = ? AND name = ?", owner.user.ID, "Seeded").First(&symptom).Error; err != nil {
		t.Fatalf("load seeded symptom: %v", err)
	}
	day, startDay := evidenceDay(-3), evidenceDay(-20)
	const account = "/api/v1/users/current"
	for _, write := range []injectedWrite{
		{route: "PATCH " + account + "/profile", path: account + "/profile", body: map[string]any{"display_name": "Maya"}, form: map[string]any{"display_name": "Nora"}},
		{route: "PATCH " + account + "/interface", path: account + "/interface", body: map[string]any{"language": "de", "theme": "dark"}, form: map[string]any{"language": "fr"}},
		{route: "POST " + account + "/once-tips", path: account + "/once-tips", body: map[string]any{"tip": services.OnceTipDashboardFirstTour}, form: map[string]any{"tip": services.OnceTipSexSectionSettings}},
		{route: "PATCH " + account + "/tracking", path: account + "/tracking", body: map[string]any{"track_bbt": true, "temperature_unit": "c", "week_starts_on": "monday"}, form: map[string]any{"temperature_unit": "f"}},
		{route: "PATCH " + account + "/cycle", path: account + "/cycle", body: map[string]any{"cycle_length": 30, "period_length": 4, "usage_goal": "health", "auto_period_fill": false}, form: map[string]any{"cycle_length": 31}},
		{route: "PATCH " + account + "/reminders", path: account + "/reminders", body: map[string]any{"reminder_lead_days": 5}, form: map[string]any{"reminder_lead_days": 6}},
		{route: "POST " + account + "/timezone", path: account + "/timezone", body: map[string]any{"timezone": "Europe/Paris"}, form: map[string]any{"timezone": "Europe/Rome"}},
		{route: "POST " + account + "/webhook", path: account + "/webhook", body: map[string]any{"webhook_enabled": true, "webhook_url": "https://hook.example.test/topic"}, form: map[string]any{"webhook_url": "https://hook.example.test/other"}},
		{route: "PATCH " + account + "/cycle-day-reminders/:id", path: fmt.Sprintf("%s/cycle-day-reminders/%d", account, owner.reminders(t)[0].ID), body: map[string]any{"cycle_day": 6, "remind_at_hour": 11, "label": "changed"}, form: map[string]any{"cycle_day": 7}},
		{route: "PATCH /api/v1/symptoms/:id", path: fmt.Sprintf("/api/v1/symptoms/%d", symptom.ID), body: map[string]any{"name": "Renamed", "icon": "y", "color": "#445566"}, form: map[string]any{"name": "Renamed again"}},
		{route: "PUT /api/v1/days/:date", path: dayPath(day), body: map[string]any{"is_period": true, "flow": "light", "mood": 3}, form: map[string]any{"mood": 2}},
		{route: "PATCH /api/v1/days/:date", path: dayPath(day), body: map[string]any{"mood": 4}, form: map[string]any{"mood": 5}},
		{route: "POST /api/v1/days/:date/cycle-start", path: dayPath(startDay) + "/cycle-start", body: map[string]any{"replace_existing": true}, formPath: dayPath(evidenceDay(-60)) + "/cycle-start"},
		{route: "POST " + account + "/calendar-feed", path: account + "/calendar-feed", body: map[string]any{"calendar_feed_period_span": true}, formOnly: true},
		{route: "POST " + account + "/calendar-feed/rotate", path: account + "/calendar-feed/rotate", body: map[string]any{"calendar_feed_fertile_window": true}, formOnly: true},
	} {
		run(t, owner, write)
	}

	// These refuse a duplicate, so each transport sends its own values.
	for path, bodies := range map[string]map[string]map[string]any{
		"/api/v1/symptoms": {
			"JSON": {"name": "First made", "icon": "z", "color": "#778899"},
			"form": {"name": "Second made", "icon": "z", "color": "#778899"},
		},
		account + "/cycle-day-reminders": {
			"JSON": {"cycle_day": 9, "remind_at_hour": 10, "label": "made"},
			"form": {"cycle_day": 12, "remind_at_hour": 10, "label": "made"},
		},
	} {
		covered["POST "+path] = true
		for transport, fields := range bodies {
			before, chosenBefore := storedServerFields(t, document, owner.database), storedOwnerFields(t, document, owner.database)
			body := merged(injected, fields)
			var answer inputEvidenceAnswer
			if transport == "JSON" {
				answer = owner.sendJSON(t, http.MethodPost, path, jsonOf(t, body))
			} else {
				answer = owner.sendForm(t, http.MethodPost, path, formOf(body))
			}
			requireAccepted(t, path+" "+transport, answer)
			if storedOwnerFields(t, document, owner.database) == chosenBefore {
				t.Errorf("%s %s stored nothing, so it proves nothing", path, transport)
			}
			requireNothingInjected(t, path+" "+transport, injected, before, storedServerFields(t, document, owner.database))
		}
	}

	// A restore is JSON only; the names go into the file and into its entries.
	covered["POST /api/v1/imports/json"] = true
	before := storedServerFields(t, document, owner.database)
	restored := evidenceDay(-40)
	entry := merged(injected, map[string]any{"date": restored.Format(time.DateOnly), "period": true, "flow": "light", "mood_rating": 2, "other_symptoms": []string{"Restored"}})
	requireAccepted(t, "restore", owner.sendJSON(t, http.MethodPost, "/api/v1/imports/json", jsonOf(t, merged(injected, map[string]any{"entries": []any{entry}}))))
	if owner.storedDay(t, restored).Mood != 2 {
		t.Error("the restore stored nothing, so it proves nothing")
	}
	requireNothingInjected(t, "restore", injected, before, storedServerFields(t, document, owner.database))

	// Saving a day cannot mark a cycle start, and only sign-up names the address.
	markedDay := evidenceDay(-10)
	requireAccepted(t, "day naming a start", owner.sendJSON(t, http.MethodPut, dayPath(markedDay),
		`{"is_period":false,"mood":2,"cycle_start":true,"is_uncertain":true,"date":"2020-01-01"}`))
	if saved := owner.storedDay(t, markedDay); saved.Mood != 2 || saved.CycleStart || saved.IsUncertain {
		t.Errorf("a day save stored start=%t uncertain=%t mood=%d, want false, false, 2", saved.CycleStart, saved.IsUncertain, saved.Mood)
	}

	// Last, since it ends the session the other writes use.
	covered["PUT "+account+"/password"] = true
	before = storedServerFields(t, document, owner.database)
	requireAccepted(t, "password", owner.sendJSON(t, http.MethodPut, account+"/password", jsonOf(t, merged(injected, map[string]any{
		"current_password": "StrongPass1", "new_password": "AnotherStrongPass22", "confirm_password": "AnotherStrongPass22",
	}))))
	requireNothingInjected(t, "password", injected, before, storedServerFields(t, document, owner.database))

	var untouched models.User
	if err := owner.database.First(&untouched, other.ID).Error; err != nil {
		t.Fatalf("load the other account: %v", err)
	}
	if untouched.DisplayName != "" || untouched.CycleLength != other.CycleLength || untouched.PasswordHash != other.PasswordHash || untouched.WebhookURL != "" {
		t.Error("a write that named the other account's id changed that account")
	}
	for _, record := range []any{&models.DailyLog{}, &models.CycleDayReminder{}, &models.SymptomType{}} {
		var rows int64
		if err := owner.database.Model(record).Where("user_id = ?", other.ID).Count(&rows).Error; err != nil {
			t.Fatalf("count %T: %v", record, err)
		}
		if rows != 0 {
			t.Errorf("%d %T row(s) were stored for the other account", rows, record)
		}
	}

	fresh := newInputEvidenceOwner(t, "asvs-823-onboarding@example.com", false)
	freshInjected := merged(injected, map[string]any{"onboarding_completed": true, "OnboardingCompleted": true})
	step1, step2 := "/api/v1/onboarding/steps/1", "/api/v1/onboarding/steps/2"
	covered["POST "+step1], covered["POST "+step2] = true, true
	for transport, answer := range map[string]func() inputEvidenceAnswer{
		"form": func() inputEvidenceAnswer {
			return fresh.sendForm(t, http.MethodPost, step1, formOf(merged(freshInjected, map[string]any{"last_period_start": evidenceDay(-10).Format(time.DateOnly)})))
		},
		"JSON": func() inputEvidenceAnswer {
			return fresh.sendJSON(t, http.MethodPost, step1, jsonOf(t, merged(freshInjected, map[string]any{"last_period_start": evidenceDay(-10).Format(time.DateOnly)})))
		},
	} {
		before := storedServerFields(t, document, fresh.database)
		requireAccepted(t, "step 1 "+transport, answer())
		requireNothingInjected(t, "step 1 "+transport, freshInjected, before, storedServerFields(t, document, fresh.database))
	}
	before = storedServerFields(t, document, fresh.database)
	requireAccepted(t, "step 2", fresh.sendJSON(t, http.MethodPost, step2, jsonOf(t, merged(injected, map[string]any{"cycle_length": 30, "period_length": 4, "usage_goal": "health"}))))
	requireNothingInjected(t, "step 2", injected, before, storedServerFields(t, document, fresh.database))
	if begun := fresh.stored(t); begun.CycleLength != 30 || begun.PeriodLength != 4 || begun.LastPeriodStart == nil {
		t.Errorf("onboarding stored %d/%d and start=%v, so it proves nothing", begun.CycleLength, begun.PeriodLength, begun.LastPeriodStart)
	}

	for _, route := range writesWithoutFields {
		if covered[route] {
			t.Errorf("%s is both sent and listed as storing no field", route)
		}
		covered[route] = true
	}
	for _, match := range backquoted.FindAllStringSubmatch(documentSection(t, document, "### Signed-in Owner"), -1) {
		method, _, _ := strings.Cut(match[1], " ")
		if (method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch) && !covered[match[1]] {
			t.Errorf("%s is neither sent here nor listed as storing no field", match[1])
		}
		delete(covered, match[1])
	}
	for route := range covered {
		t.Errorf("%s is not a documented signed-in route", route)
	}
}

// Sign-up is the one write that makes an account, so it could set anything.
func TestASVS_V8_2_3_SignUpSetsNoFieldOnlyTheServerSets(t *testing.T) {
	document := readAuthorizationDocument(t)
	owner := newInputEvidenceOwner(t, "asvs-823-existing@example.com", true)
	visitor := owner
	visitor.cookie = ""
	injected := merged(injectedServerFields(t, document, owner.user.ID), map[string]any{
		"onboarding_completed": true, "OnboardingCompleted": true,
	})
	for transport, email := range map[string]string{"JSON": "asvs-823-json@example.com", "form": "asvs-823-form@example.com"} {
		body := merged(injected, map[string]any{"email": email, "password": "AnotherStrongPass22", "confirm_password": "AnotherStrongPass22", "consent": "true"})
		before := storedServerFields(t, document, owner.database)
		var answer inputEvidenceAnswer
		if transport == "JSON" {
			answer = visitor.sendJSON(t, http.MethodPost, "/api/v1/users", jsonOf(t, body))
		} else {
			answer = visitor.sendForm(t, http.MethodPost, "/api/v1/users", formOf(body))
		}
		requireAccepted(t, "sign-up "+transport, answer)
		var created models.User
		if err := owner.database.Where("email = ?", email).First(&created).Error; err != nil {
			t.Fatalf("load the new account: %v", err)
		}
		requireNothingInjected(t, "sign-up "+transport, injected, before, storedServerFields(t, document, owner.database))
		if created.Role != models.RoleOwner || !created.LocalAuthEnabled {
			t.Errorf("sign-up %s made an account with role %q, local sign-in %t", transport, created.Role, created.LocalAuthEnabled)
		}
	}
}

// ASVS V8.2.3: what the document marks as not shown is in no answer the owner
// can load, by value or as a named member.
func TestASVS_V8_2_3_NoAnswerShowsAFieldMarkedAsNotShown(t *testing.T) {
	document := readAuthorizationDocument(t)
	const email = "asvs-823-hidden@example.com"
	owner := newInputEvidenceOwner(t, email, true)
	requireAccepted(t, "seed day", owner.sendJSON(t, http.MethodPut, dayPath(evidenceDay(-3)), `{"is_period":true,"flow":"light"}`))
	requireAccepted(t, "seed reminder", owner.sendForm(t, http.MethodPost, "/api/v1/users/current/cycle-day-reminders", "cycle_day=5&remind_at_hour=8&label=seeded"))
	if err := owner.database.Create(&models.OIDCIdentity{UserID: owner.user.ID, Issuer: "https://idp.example.test", Subject: "x", CreatedAt: time.Now()}).Error; err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if err := owner.database.Model(&models.User{}).Where("id = ?", owner.user.ID).Update("auth_session_version", 871234000).Error; err != nil {
		t.Fatalf("seed session version: %v", err)
	}
	owner.cookie = loginAndExtractAuthCookie(t, owner.app, email, "StrongPass1")

	hidden := map[string]string{"users.auth_session_version": "871234000", "auth_sessions.session_version": "871234000"}
	number := 871234001
	// A name one record hides and another shows (created_at) is judged by value alone.
	shownElsewhere := map[string]bool{}
	for _, record := range authorizationRecords {
		parsed := parsedRecord(t, record)
		for column, field := range documentedFields(t, document, parsed.Table) {
			place := parsed.Table + "." + column
			if !strings.HasPrefix(field.shown, "No") {
				shownElsewhere[column] = true
			}
			// A sign-in that is listed is never one that was revoked.
			if !strings.HasPrefix(field.shown, "No") || hidden[place] != "" || place == "auth_sessions.revoked_at" {
				continue
			}
			kind := parsed.LookUpField(column).FieldType
			if kind.Kind() == reflect.Pointer {
				kind = kind.Elem()
			}
			var value any
			switch {
			case kind == reflect.TypeFor[time.Time]():
				value, hidden[place] = time.Date(2391, 4, 5, 0, 0, 0, 0, time.UTC), "2391"
			case kind.Kind() == reflect.String:
				value = "w655-hidden-" + column
				hidden[place] = value.(string)
			case kind.Kind() == reflect.Bool:
				hidden[place] = `"` + column + `"`
				continue
			default:
				value, hidden[place] = number, fmt.Sprint(number)
				number++
			}
			ownerColumn := "user_id"
			if parsed.Table == "users" {
				ownerColumn = "id"
			}
			seeded := owner.database.Table(parsed.Table).Where(ownerColumn+" = ?", owner.user.ID).Update(column, value)
			if seeded.Error != nil || seeded.RowsAffected == 0 {
				t.Fatalf("seed %s: %d rows, %v", place, seeded.RowsAffected, seeded.Error)
			}
		}
	}
	if len(hidden) < 20 {
		t.Fatalf("seeded %d hidden fields; the document lists more", len(hidden))
	}

	dated := regexp.MustCompile(`\b2391\b`)
	loaded := 0
	for _, match := range backquoted.FindAllStringSubmatch(documentSection(t, document, "### Signed-in Owner"), -1) {
		method, route, _ := strings.Cut(match[1], " ")
		if method != http.MethodGet {
			continue
		}
		target := strings.ReplaceAll(route, ":date", evidenceDay(-3).Format(time.DateOnly))
		answer := owner.send(t, method, target, "", "")
		if answer.status >= http.StatusInternalServerError || answer.status == http.StatusUnauthorized {
			t.Fatalf("%s answered %d: %s", match[1], answer.status, answer.body)
		}
		if answer.status == http.StatusOK {
			loaded++
		}
		for place, value := range hidden {
			_, column, _ := strings.Cut(place, ".")
			shown := strings.Contains(answer.body, value)
			if value == "2391" {
				shown = dated.MatchString(answer.body)
			}
			if shown || !shownElsewhere[column] && strings.Contains(answer.body, `"`+column+`":`) {
				t.Errorf("%s shows %s", match[1], place)
			}
		}
	}
	if loaded < 14 {
		t.Fatalf("only %d pages and API answers loaded", loaded)
	}
	if !strings.Contains(owner.send(t, http.MethodGet, "/settings", "", "").body, email) {
		t.Fatal("the settings page does not show the address, so nothing here shows the pages render the account")
	}
	if _, found := reflect.TypeFor[services.LinkedOIDCIdentity]().FieldByName("Subject"); found {
		t.Error("the list of linked identities carries the provider's subject")
	}
}

// ASVS V8.2.3: no request body is decoded into a stored record, so a field
// added to one is not settable until an input type names it.
func TestASVS_V8_2_3_NoRequestBodyIsDecodedIntoAStoredRecord(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	calls := applicationCalls(t, loadTreeEvidence(t))
	decoders := map[string]bool{}
	isDecoder := func(site applicationSite) bool {
		if site.callee.Pkg() == nil {
			return false
		}
		name, path := site.callee.Name(), site.callee.Pkg().Path()
		switch path {
		case "encoding/json":
			return name == "Unmarshal" || name == "Decode"
		case fiberPackagePath:
			receiver := site.callee.Signature().Recv()
			return receiver != nil && strings.HasSuffix(receiver.Type().String(), ".Bind") && len(site.call.Args) == 1
		}
		return decoders[site.callee.FullName()]
	}
	// A function that hands its own any-typed parameter to a decoder is one too.
	for grown := true; grown; {
		grown = false
		for _, site := range calls {
			if !isDecoder(site) {
				continue
			}
			target := site.pkg.TypesInfo.TypeOf(site.call.Args[len(site.call.Args)-1])
			if _, open := target.Underlying().(*types.Interface); !open {
				continue
			}
			_, function, _ := strings.Cut(site.function, " ")
			for _, declared := range calls {
				if declared.callee.Name() == function && declared.callee.Pkg() == site.pkg.Types && !decoders[declared.callee.FullName()] {
					decoders[declared.callee.FullName()], grown = true, true
				}
			}
		}
	}
	decoded := 0
	for _, site := range calls {
		if !isDecoder(site) {
			continue
		}
		decoded++
		for _, argument := range site.call.Args {
			if record := storedRecordIn(site.pkg.TypesInfo.TypeOf(argument), map[types.Type]bool{}); record != "" {
				t.Errorf("%s decodes into %s, which holds the stored record %s", site.at, types.ExprString(argument), record)
			}
		}
	}
	if decoded < 30 {
		t.Fatalf("found only %d decodes: the sweep does not see them", decoded)
	}
	for _, wrapper := range []string{"bindRequestBody", "bindDayJSONUnderPrefix"} {
		if !decoders[modulePath+"/internal/api."+wrapper] {
			t.Errorf("%s was not recognised as a decoder", wrapper)
		}
	}
}
