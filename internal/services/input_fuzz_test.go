package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// Native fuzz targets for the untrusted-input parsers outside the policy set in
// policy_fuzz_test.go. The ordinary `go test` lane runs each over its seed
// corpus only; `go test -fuzz=<Name>` explores further on demand.

var fuzzTokenSecret = []byte("fuzz-secret-key-0123456789abcdef0123456789")

var fuzzTokenNow = time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)

func FuzzImportPayload(f *testing.F) {
	for _, seed := range []string{
		`{"entries":[]}`,
		`{"entries":[{"date":"2026-02-17","period":true,"flow":"medium","notes":"x"}]}`,
		`{"entries":[{"date":"2026-02-17"},{"date":"2026-02-17"}]}`,
		`{"entries":[{"date":"not-a-date","flow":"torrent","mood":99,"bbt":1000}]}`,
		`{"entries":[{"date":"2026-02-17","period":false,"flow":"heavy","cycle_start":true,"is_uncertain":true}]}`,
		`{"entries":[{"date":"2026-02-17","bbt":36.55,"bbt_time":"25:61","bbt_site":"ear","bbt_excluded":true}]}`,
		`{"entries":[{"date":"2026-02-17","cervical_mucus":"eggwhite","mucus_sensation":"??"}]}`,
		`{"entries":[{"date":"2999-12-31","other_symptoms":["  ","x","X"]}],"last_period_start":"2026-01-01"}`,
		`{"entries":{}}`,
		`{"entries":[1]}`,
		`[]`,
		``,
		`null`,
		`{}`,
		`{"entries":null}`,
		`{"entries":"x"}`,
		`{"entries":[null]}`,
		`{"entries":[]} trailing`,
		`{"entries":[{"date":"2026-02-17"}],"ENTRIES":[{"Date":"2026-02-18"}]}`,
		`{"ſchema":{"entries":[1]},"entrieſ":[{"date":"2026-02-17"}],"LAST_period_start":7}`,
		`{"entries":[{"date":"2026-02-17","cycle_factors":["stress"," STRESS ","",null,"travel"],"other_symptoms":[null,"","a\u0062"]}]}`,
		`{"entries":[{"date":"2026-02-17","cycle_factors":["stress","?","??"]}]}`,
		`{"entries":[{"date":"2026-02-17","other_symptoms":["x"],"Other_Symptoms":["y"]}]}`,
		`{"entries":[{"date":"2026-02-17","other_symptoms":["x"],"other_symptoms":null,"cycle_factors":null}]}`,
		`{"entries":[{"date":"2026-02-17","other_symptoms":["x",1]}]}`,
		`{"entries":[{"date":"2026-02-17","other_symptoms":[["x"]]}]}`,
		`{"entries":[{"date":"2026-02-17","other_symptoms":"x"}]}`,
		`{"entries":[{"date":"2026-02-17","cycle_factors":{"stress":true}}]}`,
		`{"entries":[{"date":"2026-02-17","cycle_factors":["?",{}]}]}`,
		`{"entries":[1],"entries":[{"date":"2026-02-17"}]}`,
		`{"entries":[{"date":"2026-02-17"}],"entries":null}`,
		`{"entries":"x","entries":[{"date":"2026-02-17"}]}`,
		` { "entries" : [ { "date" : "2026-02-17" , "other_symptoms" : [ "a]" , "b\"," , "c  d" , "c d" ] } , null ] } `,
		`{"entries":[{"date":"2026-02-17","other_symptoms":["\\","\"x\"",{"a":[1,2]}],"cycle_factors":[ ]}]}`,
		"{\"entries\":[{\"date\":\"2026-02-17\",\"other_symptoms\":[\"a\xffb\"],\"notes\":\"\xff\"}]}",
		`{"custom_symptoms":[{"name":"Ache","icon":"x","color":"#112233","hidden":true},{"name":" aCHE "},{"name":"<b>","icon":"?","color":"red"}]}`,
		`{"entries":[],"custom_symptoms":[null,{},{"name":"a\u0000"},{"Name":"b","HIDDEN":true,"extra":[1]}]}`,
		`{"custom_symptoms":"x"}`,
		`{"custom_symptoms":null}`,
		`{"custom_symptoms":["x"]}`,
		`{"custom_symptoms":[{"hidden":1}]}`,
		`{"custom_symptoms":[1],"custom_symptoms":[{"name":"a"}]}`,
		`{"custom_symptoms":[{"name":"a","icon":"x"},{"name":"b"}],"custom_symptoms":[{"name":"c"}]}`,
		"{\"custom_symptoms\":[{\"name\":\"a\xff\",\"icon\":\"\xff\",\"color\":\"\xff\"}]}",
	} {
		f.Add([]byte(seed))
	}
	service := &ImportService{}
	f.Fuzz(func(t *testing.T, raw []byte) {
		file, err := decodeImportPayload(raw)
		requireSameAsWholeFileDecode(t, raw, file, err)
		if err != nil {
			if !errors.Is(err, ErrImportMalformed) && !errors.Is(err, ErrImportTooLarge) {
				t.Fatalf("decodeImportPayload returned an unexpected error %v", err)
			}
			return
		}
		named := make(map[string]struct{})
		for _, symptom := range planCustomSymptoms(file.customSymptoms) {
			key := normalizeSymptomNameKey(symptom.Name)
			if _, again := named[key]; again {
				t.Fatalf("symptom %q planned twice", symptom.Name)
			}
			named[key] = struct{}{}
			_, nameErr := normalizeSymptomNameInput(symptom.Name)
			_, iconErr := normalizeSymptomIconInput(symptom.Icon)
			_, colorErr := resolveSymptomColorInput(symptom.Color, "")
			if err := errors.Join(nameErr, iconErr, colorErr); err != nil {
				t.Fatalf("planned a symptom the form refuses: %+v: %v", symptom, err)
			}
		}
		planned, rejected := service.planEntries(file.entries)
		if len(planned)+rejected != len(file.entries) {
			t.Fatalf("planned %d + rejected %d != %d entries", len(planned), rejected, len(file.entries))
		}
		seen := make(map[string]struct{}, len(planned))
		for _, day := range planned {
			key := CalendarDayKey(day.dayStart)
			if _, dup := seen[key]; dup {
				t.Fatalf("day %s planned twice", key)
			}
			seen[key] = struct{}{}
			if day.dayStart.Location() != time.UTC || !day.dayStart.Equal(CalendarDay(day.dayStart, time.UTC)) {
				t.Fatalf("day %v is not a UTC calendar day", day.dayStart)
			}
			if utf8.RuneCountInString(day.input.Notes) > MaxDayNotesLength {
				t.Fatalf("notes kept %d characters", utf8.RuneCountInString(day.input.Notes))
			}
			if !day.input.IsPeriod && (day.input.Flow != models.FlowNone || day.cycleStart || day.isUncertain) {
				t.Fatalf("non-period day kept flow %q cycleStart %v uncertain %v", day.input.Flow, day.cycleStart, day.isUncertain)
			}
			if day.input.Flow != NormalizeDayFlow(day.input.Flow) {
				t.Fatalf("flow %q is out of vocabulary", day.input.Flow)
			}
			if !IsValidDayBBTTimeMinutes(day.input.BBTTimeMinutes) {
				t.Fatalf("bbt time %v is not a minute of the day", *day.input.BBTTimeMinutes)
			}
		}
	})
}

// requireSameAsWholeFileDecode holds the entry-by-entry decode to a plain
// decode of the whole file: the same files are refused, and an accepted one
// gives the same days, words, symptom names and listed symptoms.
func requireSameAsWholeFileDecode(t *testing.T, raw []byte, file decodedImport, err error) {
	t.Helper()
	if errors.Is(err, ErrImportTooLarge) {
		return
	}
	start, entries := file.onboardingStart, file.entries
	var whole struct {
		Entries         []json.RawMessage `json:"entries"`
		CustomSymptoms  []json.RawMessage `json:"custom_symptoms"`
		LastPeriodStart json.RawMessage   `json:"last_period_start"`
	}
	wholeErr := json.Unmarshal(raw, &whole)
	want := make([]ExportJSONEntry, len(whole.Entries))
	for i, entry := range whole.Entries {
		if entryErr := json.Unmarshal(entry, &want[i]); entryErr != nil {
			wholeErr = entryErr
		}
	}
	wantSymptoms := make([]ExportCustomSymptom, len(whole.CustomSymptoms))
	for i, symptom := range whole.CustomSymptoms {
		if symptomErr := json.Unmarshal(symptom, &wantSymptoms[i]); symptomErr != nil {
			wholeErr = symptomErr
		}
	}
	if (err != nil) != (wholeErr != nil) {
		t.Fatalf("%q: decode error %v, a whole-file decode gives %v", raw, err, wholeErr)
	}
	if err != nil {
		return
	}
	if len(entries) != len(want) || !bytes.Equal(start, whole.LastPeriodStart) {
		t.Fatalf("%q: %d entries and start %q, want %d and %q", raw, len(entries), start, len(want), whole.LastPeriodStart)
	}
	if !slices.Equal(file.customSymptoms, wantSymptoms) {
		t.Fatalf("%q: listed symptoms %+v, want %+v", raw, file.customSymptoms, wantSymptoms)
	}
	for i := range want {
		got := entries[i].ExportJSONEntry
		gotFactors, gotValid := NormalizeDayCycleFactorKeys(got.CycleFactors)
		wantFactors, wantValid := NormalizeDayCycleFactorKeys(want[i].CycleFactors)
		if gotValid != wantValid || (wantValid && !slices.Equal(gotFactors, wantFactors)) {
			t.Fatalf("%q: cycle factors %v (valid %v), want %v (valid %v)", raw, gotFactors, gotValid, wantFactors, wantValid)
		}
		var gotNames, wantNames []string
		entries[i].OtherSymptoms.each(func(name string) bool { gotNames = append(gotNames, name); return true })
		wantRefused := false
		for _, name := range want[i].OtherSymptoms {
			name = strings.Join(strings.Fields(name), " ")
			if len(name) > maxNormalizedSymptomBytes {
				wantRefused = true
			} else if name != "" && !slices.Contains(wantNames, name) {
				wantNames = append(wantNames, name)
			}
		}
		if refused := entries[i].OtherSymptoms.refused; refused != wantRefused || !slices.Equal(gotNames, wantNames) {
			t.Fatalf("%q: symptom names %q (refused %v), want %q (refused %v)", raw, gotNames, refused, wantNames, wantRefused)
		}
		got.CycleFactors, got.OtherSymptoms = nil, nil
		want[i].CycleFactors, want[i].OtherSymptoms = nil, nil
		if !reflect.DeepEqual(got, want[i]) {
			t.Fatalf("%q: entry %+v, want %+v", raw, got, want[i])
		}
	}
}

func FuzzSanitizeRedirectPath(f *testing.F) {
	for _, seed := range []string{
		"", "https://evil.example", "//evil.example", "/\\evil.example",
		"/dashboard\r\nSet-Cookie: evil=1", "/ok\nLocation: https://evil", "dashboard",
		"/\t/evil.example", "/dashboard\x00", "/dashboard",
		"/calendar?month=2026-02&day=2026-02-17", " /settings ", "/%2F%2Fevil.example",
	} {
		f.Add(seed)
	}
	const fallback = "/fallback"
	f.Fuzz(func(t *testing.T, raw string) {
		got := SanitizeRedirectPath(raw, fallback)
		if got == fallback {
			return
		}
		if got != strings.TrimSpace(raw) {
			t.Fatalf("SanitizeRedirectPath(%q) = %q, neither the trimmed input nor the fallback", raw, got)
		}
		if len(got) > maxRedirectPathBytes || strings.ContainsAny(got, "\r\n") {
			t.Fatalf("SanitizeRedirectPath(%q) kept %q", raw, got)
		}
		if !strings.HasPrefix(got, "/") || strings.HasPrefix(got, "//") || strings.HasPrefix(got, "/\\") {
			t.Fatalf("SanitizeRedirectPath(%q) kept a non-local path %q", raw, got)
		}
		parsed, err := url.Parse(got)
		if err != nil || parsed.IsAbs() || parsed.Host != "" {
			t.Fatalf("SanitizeRedirectPath(%q) kept %q, which parses to host %q (err %v)", raw, got, parsed.Host, err)
		}
	})
}

func FuzzSanitizeCurrentPathQuery(f *testing.F) {
	for _, seed := range []string{
		"/dashboard", "/dashboard?", "/calendar?month=2026-02",
		"/calendar?month=2026-02&day=2026-02-17&selected=2026-02-17&edit=1",
		"/onboarding?step=2", "/privacy?back=%2Fdashboard", "/login?email=victim%40example.com",
		"/reset-password?token=abcdef", "/calendar?month=", "/privacy?back=%2Fprivacy%3Fback%3D%252F",
		"/privacy?back=//evil.example", "/x#frag?month=2026-02", "/x?%zz=1",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got := SanitizeCurrentPathQuery(raw)
		if strings.Contains(got, "#") {
			t.Fatalf("SanitizeCurrentPathQuery(%q) = %q kept a fragment", raw, got)
		}
		if again := SanitizeCurrentPathQuery(got); again != got {
			t.Fatalf("SanitizeCurrentPathQuery is not idempotent: %q -> %q -> %q", raw, got, again)
		}
		value, ok := SanitizeBackNavigationValue(raw)
		if ok && (!isLocalRoutePathShape(strings.SplitN(value, "?", 2)[0]) || SanitizeRedirectPath(value, "") != value) {
			t.Fatalf("SanitizeBackNavigationValue(%q) accepted %q", raw, value)
		}
	})
}

func FuzzParseDayBBTTime(f *testing.F) {
	for _, seed := range []string{
		"", "  ", "00:00", "06:30", " 23:59 ", "24:00", "12:60", "6:30",
		"06-30", "a6:30", "06:3b", "06:30:00", "٠٦:30",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got, err := ParseDayBBTTime(raw)
		if err != nil {
			if got != nil {
				t.Fatalf("ParseDayBBTTime(%q) returned %d with error %v", raw, *got, err)
			}
			return
		}
		if got == nil {
			if strings.TrimSpace(raw) != "" {
				t.Fatalf("ParseDayBBTTime(%q) read a non-empty value as not recorded", raw)
			}
			return
		}
		if !IsValidDayBBTTimeMinutes(got) {
			t.Fatalf("ParseDayBBTTime(%q) = %d, not a minute of the day", raw, *got)
		}
		if formatted := FormatDayBBTTime(got); formatted != strings.TrimSpace(raw) {
			t.Fatalf("ParseDayBBTTime(%q) = %d formats back as %q", raw, *got, formatted)
		}
	})
}

func FuzzParseAuthSessionToken(f *testing.F) {
	valid, _, err := BuildAuthSessionTokenWithVersionAndSessionID(fuzzTokenSecret, 7, models.RoleOwner, 1, "epoch", time.Hour, fuzzTokenNow)
	if err != nil {
		f.Fatalf("mint seed token: %v", err)
	}
	for _, seed := range []string{
		valid, valid + "x", strings.ToUpper(valid), "", " ", "a.b.c", "....",
		"eyJhbGciOiJub25lIn0.eyJ1aWQiOjF9.",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		claims, err := ParseAuthSessionToken(fuzzTokenSecret, raw, fuzzTokenNow)
		if err != nil {
			if claims != nil {
				t.Fatalf("ParseAuthSessionToken returned claims beside error %v", err)
			}
			return
		}
		if claims.UserID == 0 || claims.SessionVersion < 1 || claims.Epoch == "" || claims.SessionID == "" {
			t.Fatalf("ParseAuthSessionToken(%q) accepted incomplete claims %+v", raw, claims)
		}
	})
}

func FuzzParsePasswordResetToken(f *testing.F) {
	valid, err := BuildPasswordResetToken(fuzzTokenSecret, 7, "$2a$10$storedhashstoredhashstoredhashstoredhashstoredhashstor", 1, "epoch", PasswordResetTokenPurposeRecovery, time.Hour, fuzzTokenNow)
	if err != nil {
		f.Fatalf("mint seed token: %v", err)
	}
	for _, seed := range []string{valid, valid[:len(valid)-1], "", "a.b.c", "eyJhbGciOiJub25lIn0.e30."} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		claims, err := ParsePasswordResetToken(fuzzTokenSecret, raw, fuzzTokenNow)
		if err != nil {
			if claims != nil {
				t.Fatalf("ParsePasswordResetToken returned claims beside error %v", err)
			}
			return
		}
		if claims.UserID == 0 {
			t.Fatalf("ParsePasswordResetToken(%q) accepted claims without a user", raw)
		}
	})
}
