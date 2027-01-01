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
	request := httptest.NewRequest(http.MethodPut, fixture.path, strings.NewReader(body))
	request.Header.Set("Cookie", fixture.authCookie)
	request.Header.Set("Accept", "application/json")
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	return mustAppResponse(t, fixture.app, request)
}

// PUT replaces the whole day, so a body the server cannot read as a day must not
// stand for an empty one. curl -d sends JSON as a form unless told otherwise.
func TestPutDayRefusesABodyThatStatesNoDay(t *testing.T) {
	fixture := newPatchMergeFixture(t, "put-body-type@example.com")
	const form = "application/x-www-form-urlencoded"
	for name, sent := range map[string]struct{ contentType, body string }{
		"JSON as a form":         {form, `{"mood":3}`},
		"JSON without a type":    {"", `{"mood":3}`},
		"JSON as text":           {"text/plain", `{"mood":3}`},
		"a form as text":         {"text/plain", "mood=3"},
		"an empty form":          {form, ""},
		"nothing at all":         {"", ""},
		"a form of another kind": {form, "csrf_token=x&source=calendar"},
	} {
		t.Run(name, func(t *testing.T) {
			response := putDayAs(t, fixture, sent.contentType, sent.body)
			assertStatusCode(t, response, http.StatusUnsupportedMediaType)
			if key := readAPIError(t, response.Body); key != "unsupported_media_type" {
				t.Fatalf("error key %q, want unsupported_media_type", key)
			}
			saved := fixture.stored(t)
			if !saved.IsPeriod || !saved.CycleStart || saved.Flow != models.FlowHeavy || saved.BBT == nil || saved.Notes != "cycle start notes" {
				t.Fatalf("a refused write changed the day: %+v", saved)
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
