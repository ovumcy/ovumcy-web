package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// A period can hold two starts: the second was marked while it stood apart, and
// a period day entered later joined the two. These tests take such an account
// through the HTTP surface: recorded, exported, restored, exported again.

type cycleStartJourney struct {
	settingsSecurityTestContext
	zone string
}

func newCycleStartJourneys(t *testing.T, postgres bool) func(t *testing.T, email string, zone string) cycleStartJourney {
	t.Helper()
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
		enableCSRF: true,
		postgres:   postgres,
		now:        func() time.Time { return time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC) },
	})
	return func(t *testing.T, email string, zone string) cycleStartJourney {
		t.Helper()
		ctx := settingsSecurityTestContext{app: app, database: database}
		ctx.user = createOnboardingTestUser(t, database, email, "StrongPass1", true)
		if err := database.Model(&ctx.user).Updates(map[string]any{"auto_period_fill": false, "last_period_start": nil}).Error; err != nil {
			t.Fatalf("prepare %s: %v", email, err)
		}
		ctx.authCookie = loginAndExtractAuthCookieWithCSRF(t, app, email, "StrongPass1")
		ctx.csrfCookie, ctx.csrfToken = loadSettingsCSRFContext(t, app, ctx.authCookie)
		return cycleStartJourney{settingsSecurityTestContext: ctx, zone: zone}
	}
}

func (journey cycleStartJourney) send(t *testing.T, method string, path string, contentType string, body string) string {
	t.Helper()
	status, _, raw := journey.answer(t, method, path, contentType, body, nil)
	if status != http.StatusOK {
		t.Fatalf("%s %s = %d: %s", method, path, status, raw)
	}
	return raw
}

// answer sends one request; headers replace the JSON client's own.
func (journey cycleStartJourney) answer(t *testing.T, method string, path string, contentType string, body string, headers map[string]string) (int, http.Header, string) {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", settingsCookieHeader(journey.authCookie, journey.csrfCookie))
	request.Header.Set("X-CSRF-Token", journey.csrfToken)
	sendRequestTimezoneForTest(request, journey.zone)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := mustAppResponse(t, journey.app, request)
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return response.StatusCode, response.Header, string(raw)
}

func (journey cycleStartJourney) recordTwoStartsInOnePeriod(t *testing.T) {
	t.Helper()
	const form = "application/x-www-form-urlencoded"
	journey.send(t, http.MethodPost, "/api/v1/days/2026-03-01/cycle-start", form, "")
	if err := journey.database.Model(&models.User{}).Where("id = ?", journey.user.ID).Update("last_period_start", time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)).Error; err != nil {
		t.Fatalf("store the start: %v", err)
	}
	journey.send(t, http.MethodPost, "/api/v1/days/2026-03-07/cycle-start", form, url.Values{"mark_uncertain": {"true"}}.Encode())
	journey.send(t, http.MethodPut, "/api/v1/days/2026-03-04", "application/json", `{"is_period":true,"flow":"medium"}`)
}

func (journey cycleStartJourney) export(t *testing.T) string {
	t.Helper()
	return journey.send(t, http.MethodGet, "/api/v1/exports/json", "", "")
}

func (journey cycleStartJourney) restore(t *testing.T, file string, want string) {
	t.Helper()
	got := decodeCycleStartJSON(t, journey.send(t, http.MethodPost, "/api/v1/imports/json", "application/json", file))
	if !reflect.DeepEqual(got, decodeCycleStartJSON(t, want)) {
		t.Errorf("restore answered %v, want %s", got, want)
	}
}

func decodeCycleStartJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	payload := decodeExportJSONObject(t, &http.Response{Body: io.NopCloser(strings.NewReader(raw))})
	delete(payload, "exported_at")
	return payload
}

// cycleStartMarks lists the marked days of an export, "?" for an uncertain one.
func cycleStartMarks(t *testing.T, export string) string {
	t.Helper()
	marks := make([]string, 0)
	entries, _ := decodeCycleStartJSON(t, export)["entries"].([]any)
	for _, value := range entries {
		entry := value.(map[string]any)
		mark := fmt.Sprint(entry["date"])
		if entry["is_uncertain"] == true {
			mark += "?"
		}
		if entry["cycle_start"] == true {
			marks = append(marks, mark)
		}
	}
	return strings.Join(marks, " ")
}

func TestARestoreGivesBackEveryCycleStart(t *testing.T) {
	t.Parallel()
	restoreGivesBackEveryCycleStart(t, false)
}

func TestARestoreGivesBackEveryCycleStartPostgres(t *testing.T) {
	restoreGivesBackEveryCycleStart(t, true)
}

func restoreGivesBackEveryCycleStart(t *testing.T, postgres bool) {
	t.Helper()
	newJourney := newCycleStartJourneys(t, postgres)
	const bothStarts = "2026-03-01 2026-03-07?"

	for index, zone := range []string{"UTC", "America/New_York", "Pacific/Apia"} {
		t.Run(zone, func(t *testing.T) {
			source := newJourney(t, fmt.Sprintf("start-source-%d@example.com", index), zone)
			source.recordTwoStartsInOnePeriod(t)
			file := source.export(t)
			if marks := cycleStartMarks(t, file); marks != bothStarts {
				t.Fatalf("recorded starts = %q, want %q", marks, bothStarts)
			}

			target := newJourney(t, fmt.Sprintf("start-target-%d@example.com", index), zone)
			target.restore(t, file, `{"ok":true,"added":3,"skipped":0,"rejected":0,"adjusted":0}`)
			if again := target.export(t); !reflect.DeepEqual(decodeCycleStartJSON(t, again), decodeCycleStartJSON(t, file)) {
				t.Errorf("second export differs\nfirst:  %s\nsecond: %s", file, again)
			}
			target.restore(t, file, `{"ok":true,"added":0,"skipped":3,"rejected":0,"adjusted":0}`)

			const overview = "/api/v1/stats/overview"
			before, after := source.send(t, http.MethodGet, overview, "", ""), target.send(t, http.MethodGet, overview, "", "")
			if before != after {
				t.Errorf("statistics differ\nsource: %s\ntarget: %s", before, after)
			}
			if start := decodeCycleStartJSON(t, after)["last_period_start"]; !strings.HasPrefix(fmt.Sprint(start), "2026-03-01") {
				t.Errorf("last_period_start = %v, want the certain start 2026-03-01", start)
			}
			for _, page := range []string{"/dashboard", "/calendar?month=2026-03", "/stats"} {
				target.send(t, http.MethodGet, page, "", "")
			}
			form := target.send(t, http.MethodGet, "/calendar/day/2026-03-04", "", "")
			if !strings.Contains(form, `data-cycle-start-conflict-date="Mar 1, 2026; Mar 7, 2026 (uncertain)"`) {
				t.Errorf("the day form between the starts does not name both as the starts to replace")
			}
		})
	}

	// The account's own start stays; the file's marks in that period are left
	// out and counted, and every day of the file is there.
	t.Run("over a stored start", func(t *testing.T) {
		source := newJourney(t, "start-source-over@example.com", "UTC")
		source.recordTwoStartsInOnePeriod(t)
		target := newJourney(t, "start-target-over@example.com", "UTC")
		target.send(t, http.MethodPost, "/api/v1/days/2026-03-02/cycle-start", "application/x-www-form-urlencoded", "")
		target.restore(t, source.export(t), `{"ok":true,"added":3,"skipped":0,"rejected":0,"adjusted":2}`)
		export := target.export(t)
		if marks := cycleStartMarks(t, export); marks != "2026-03-02" {
			t.Errorf("starts = %q, want the stored 2026-03-02 alone", marks)
		}
		if entries, _ := decodeCycleStartJSON(t, export)["entries"].([]any); len(entries) != 4 {
			t.Errorf("stored %d days, want 4", len(entries))
		}
	})

	// The file is the answer of a v3.0.1 build to the same journey.
	t.Run("file of v3.0.1", func(t *testing.T) {
		raw, err := os.ReadFile("testdata/export_v3_0_1_two_starts.json")
		if err != nil {
			t.Fatal(err)
		}
		target := newJourney(t, "start-target-v301@example.com", "UTC")
		target.restore(t, string(raw), `{"ok":true,"added":3,"skipped":0,"rejected":0,"adjusted":0}`)
		if marks := cycleStartMarks(t, target.export(t)); marks != bothStarts {
			t.Errorf("starts = %q, want %q", marks, bothStarts)
		}
	})
}
