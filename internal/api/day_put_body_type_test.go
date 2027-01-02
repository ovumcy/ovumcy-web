package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func putDayAs(t *testing.T, fixture patchMergeFixture, contentType string, body string) *http.Response {
	t.Helper()
	return writeDayAs(t, fixture, http.MethodPut, fixture.path, contentType, body)
}

func writeDayAs(t *testing.T, fixture patchMergeFixture, method string, path string, contentType string, body string) *http.Response {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Cookie", fixture.authCookie)
	request.Header.Set("Accept", "application/json")
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	return mustAppResponse(t, fixture.app, request)
}

// PUT replaces the whole day, so a body the server cannot read as a day must not
// stand for an empty one; PATCH must not call such a body saved, nor create an
// empty row for it. curl -d sends JSON as a form unless told otherwise.
func TestDayWriteRefusesABodyThatStatesNoDay(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		fixture := newPatchMergeFixture(t, strings.ToLower(method)+"-body-type@example.com")
		emptyDay := fixture.day.AddDate(0, 0, 10)
		for name, sent := range map[string]struct{ contentType, body string }{
			"JSON as a form":         {form, `{"mood":3}`},
			"JSON without a type":    {"", `{"mood":3}`},
			"JSON as text":           {"text/plain", `{"mood":3}`},
			"a form as text":         {"text/plain", "mood=3"},
			"an empty form":          {form, ""},
			"nothing at all":         {"", ""},
			"a form of another kind": {form, "csrf_token=x&source=calendar"},
		} {
			t.Run(method+" "+name, func(t *testing.T) {
				for _, path := range []string{fixture.path, "/api/v1/days/" + emptyDay.Format("2006-01-02")} {
					response := writeDayAs(t, fixture, method, path, sent.contentType, sent.body)
					assertStatusCode(t, response, http.StatusUnsupportedMediaType)
					if key := readAPIError(t, response.Body); key != "unsupported_media_type" {
						t.Fatalf("error key %q, want unsupported_media_type", key)
					}
				}
				saved := fixture.stored(t)
				if !saved.IsPeriod || !saved.CycleStart || saved.Flow != models.FlowHeavy || saved.BBT == nil || saved.Notes != "cycle start notes" {
					t.Fatalf("a refused write changed the day: %+v", saved)
				}
				var rows int64
				if err := fixture.database.Model(&models.DailyLog{}).Where("user_id = ?", fixture.user.ID).Count(&rows).Error; err != nil {
					t.Fatalf("count days: %v", err)
				}
				if rows != 3 {
					t.Fatalf("%d stored days after a refused write, want the 3 seeded", rows)
				}
			})
		}
	}
}

// A partial write may state one field, clear one by an empty value, or state
// none: a page form whose day stands as it was, an empty JSON object, and the
// yes to the cycle-start question all name what they are.
func TestPatchDayStillTakesABodyThatSaysWhatItIs(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	for name, sent := range map[string]struct {
		contentType, body string
		mood              int
		notes             string
	}{
		"a form":                            {form, "mood=3", 3, "cycle start notes"},
		"a form that clears a field":        {form, "notes=", 0, ""},
		"a page form without a changed day": {form, "shown_day=&source=calendar", 0, "cycle start notes"},
		"a yes to the cycle-start question": {form, "cycle_start=true", 0, "cycle start notes"},
		"JSON with a character set":         {"application/json; charset=utf-8", `{"mood":3}`, 3, "cycle start notes"},
		"JSON that names nothing":           {"application/json", `{}`, 0, "cycle start notes"},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newPatchMergeFixture(t, "patch-form-type@example.com")
			assertStatusCode(t, writeDayAs(t, fixture, http.MethodPatch, fixture.path, sent.contentType, sent.body), http.StatusOK)
			if saved := fixture.stored(t); saved.Mood != sent.mood || saved.Notes != sent.notes || !saved.IsPeriod || !saved.CycleStart {
				t.Fatalf("stored day %+v, want mood %d, notes %q and the period kept", saved, sent.mood, sent.notes)
			}
		})
	}
}

func TestPutDayStillTakesAFormThatStatesADay(t *testing.T) {
	const boundary = "dayboundary"
	multipart := "--" + boundary + "\r\nContent-Disposition: form-data; name=\"mood\"\r\n\r\n3\r\n--" + boundary + "--\r\n"
	for name, sent := range map[string]struct {
		contentType, body string
		mood              int
	}{
		"a form":                         {"application/x-www-form-urlencoded; charset=UTF-8", "mood=3", 3},
		"a multipart form":               {"multipart/form-data; boundary=" + boundary, multipart, 3},
		"a page form with all unchecked": {"application/x-www-form-urlencoded", "shown_day=&source=calendar", 0},
		"JSON that clears the day":       {"application/json", `{}`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newPatchMergeFixture(t, "put-form-type@example.com")
			assertStatusCode(t, putDayAs(t, fixture, sent.contentType, sent.body), http.StatusOK)
			if saved := fixture.stored(t); saved.Mood != sent.mood || saved.IsPeriod || saved.Notes != "" {
				t.Fatalf("the day was not replaced: %+v", saved)
			}
		})
	}
}
