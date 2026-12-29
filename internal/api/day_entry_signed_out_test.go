package api

import (
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/net/html"
	"gorm.io/gorm"
)

// WEB-657: a day entry typed without JavaScript and saved after the sign-in
// ended used to be answered with the sign-in page, and the text was gone. The
// refusal gives the whole entry back as a form now, to the account it belongs to
// and to no other, and the entry is saved from there after signing in again.

const endedEntryNote = "\nslept badly </textarea><script>alert(1)</script> & more"

// endedEntryScene is a calendar day form opened in a browser without JavaScript.
type endedEntryScene struct {
	settingsSecurityTestContext
	iso     string
	symptom models.SymptomType
	form    noJSForm
}

func newEndedEntryScene(t *testing.T, email string) endedEntryScene {
	t.Helper()
	ctx := newRefusalPageContext(t, email)
	if err := ctx.database.Model(&models.User{}).Where("id = ?", ctx.user.ID).Update("track_bbt", true).Error; err != nil {
		t.Fatalf("track the temperature: %v", err)
	}
	symptom := models.SymptomType{UserID: ctx.user.ID, Name: "Shown name", Icon: "x", Color: "#112233"}
	if err := ctx.database.Create(&symptom).Error; err != nil {
		t.Fatalf("create symptom: %v", err)
	}
	_, iso := noJSDay()
	form := renderNoJSForm(t, ctx.app, "/calendar/day/"+iso+"?mode=edit", authCookieMap(t, ctx.authCookie), formWithFlag("data-day-editor-form"))
	return endedEntryScene{settingsSecurityTestContext: ctx, iso: iso, symptom: symptom, form: form}
}

func (scene endedEntryScene) typed() url.Values {
	return url.Values{
		"notes":       {endedEntryNote},
		"mood":        {"4"},
		"bbt":         {"36.71"},
		"symptom_ids": {strconv.FormatUint(uint64(scene.symptom.ID), 10)},
	}
}

func (scene endedEntryScene) stored(t *testing.T, userID uint) []models.DailyLog {
	t.Helper()
	var logs []models.DailyLog
	if err := scene.database.Where("user_id = ?", userID).Find(&logs).Error; err != nil {
		t.Fatalf("read the days of %d: %v", userID, err)
	}
	return logs
}

// browserAfter is what the browser holds once response has arrived.
func browserAfter(cookies map[string]string, response *http.Response) map[string]string {
	held := map[string]string{}
	for name, value := range cookies {
		held[name] = value
	}
	for _, cookie := range response.Cookies() {
		if cookie.Value == "" || (!cookie.Expires.IsZero() && cookie.Expires.Before(time.Now())) {
			delete(held, cookie.Name)
			continue
		}
		held[cookie.Name] = cookie.Value
	}
	return held
}

func (form noJSForm) signedInAs(t *testing.T, authCookie string) noJSForm {
	t.Helper()
	cookies := map[string]string{}
	for name, value := range form.cookies {
		cookies[name] = value
	}
	for name, value := range authCookieMap(t, authCookie) {
		cookies[name] = value
	}
	form.cookies = cookies
	return form
}

// readRefusedEntry reads the page of an ended session the way a browser does and
// returns the form on it with the note its textarea holds.
func readRefusedEntry(t *testing.T, sent noJSForm, response *http.Response) (noJSForm, string) {
	t.Helper()
	assertStatusCode(t, response, http.StatusUnauthorized)
	body := mustReadBodyString(t, response.Body)
	if contentType := response.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
		t.Fatalf("Content-Type %q, want text/html", contentType)
	}
	document := mustParseHTMLDocument(t, body)
	node := htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "form" && htmlHasAttr(node, "data-refused-entry")
	})
	if node == nil {
		t.Fatalf("the page does not give the entry back: %s", body)
	}
	fields := url.Values{}
	for _, input := range htmlFindElements(node, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "input"
	}) {
		if htmlAttr(input, "type") != "hidden" {
			t.Fatalf("the entry carries a visible input %q", htmlAttr(input, "name"))
		}
		fields.Add(htmlAttr(input, "name"), htmlAttr(input, "value"))
	}
	note := ""
	if textarea := htmlFindElement(node, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "textarea"
	}); textarea != nil {
		if htmlHasAttr(textarea, "readonly") || htmlAttr(textarea, "name") != "notes" {
			t.Fatalf("the note cannot be sent again: %s", body)
		}
		if textarea.FirstChild != nil {
			note = textarea.FirstChild.Data
		}
	}

	if strings.Contains(body, "<script>alert(1)") {
		t.Fatalf("the note is not escaped: %s", body)
	}
	signIn := htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-refused-entry-sign-in")
	})
	if signIn == nil || htmlAttr(signIn, "href") != "/login" || htmlAttr(signIn, "target") != "_blank" {
		t.Fatalf("the page offers no sign-in beside it: %s", body)
	}
	if strings.Contains(body, `action="/lang"`) {
		t.Fatal("the page offers a language switch, which would lose the entry")
	}
	for name, values := range response.Header {
		if strings.Contains(strings.Join(values, " "), "slept") {
			t.Fatalf("header %s carries the note", name)
		}
	}
	for _, cookie := range response.Cookies() {
		if cookie.Name == flashCookieName || cookie.Name == exemptFlashCookieName {
			t.Fatalf("the page sets the flash cookie %q", cookie.Name)
		}
	}
	return noJSForm{action: htmlAttr(node, "action"), fields: fields, cookies: browserAfter(sent.cookies, response), node: node}, note
}

func endSessionsAgo(t *testing.T, database *gorm.DB, userID uint, ago time.Duration) {
	t.Helper()
	result := database.Model(&models.AuthSession{}).Where("user_id = ?", userID).Update("revoked_at", time.Now().UTC().Add(-ago))
	if result.Error != nil || result.RowsAffected == 0 {
		t.Fatalf("end the sessions of %d: %d rows, %v", userID, result.RowsAffected, result.Error)
	}
}

func bumpSessionVersion(t *testing.T, database *gorm.DB, userID uint) {
	t.Helper()
	if err := database.Model(&models.User{}).Where("id = ?", userID).Update("auth_session_version", gorm.Expr("auth_session_version + 1")).Error; err != nil {
		t.Fatalf("move the session version: %v", err)
	}
}

func TestEndedSessionDaySaveIsKeptAndSavedAfterSigningIn(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]func(t *testing.T, scene endedEntryScene){
		"idle": func(t *testing.T, scene endedEntryScene) {
			ageAuthSessions(t, scene.database, scene.user.ID, 31*time.Minute)
		},
		"ended on another device": func(t *testing.T, scene endedEntryScene) {
			endSessionsAgo(t, scene.database, scene.user.ID, time.Hour)
		},
		"ended a moment ago": func(t *testing.T, scene endedEntryScene) {
			endSessionsAgo(t, scene.database, scene.user.ID, time.Second)
		},
		"session version raised": func(t *testing.T, scene endedEntryScene) {
			bumpSessionVersion(t, scene.database, scene.user.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene := newEndedEntryScene(t, "ended-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			end(t, scene)

			response := scene.form.submit(t, scene.app, scene.typed())
			page, note := readRefusedEntry(t, scene.form, response)
			if note != endedEntryNote {
				t.Fatalf("note = %q, want %q", note, endedEntryNote)
			}
			for field, want := range scene.typed() {
				if field != "notes" && !slices.Equal(page.fields[field], want) {
					t.Errorf("%s = %q, want %q", field, page.fields[field], want)
				}
			}
			for _, field := range []string{"shown_day", "shown_symptom", "source", "day_form_account", "_method"} {
				if len(page.fields[field]) == 0 || !slices.Equal(page.fields[field], scene.form.fields[field]) {
					t.Errorf("%s = %q, want the form's %q", field, page.fields[field], scene.form.fields[field])
				}
			}
			if token := page.fields.Get("csrf_token"); token == "" || token == scene.form.fields.Get("csrf_token") {
				t.Errorf("the page repeats the CSRF token it was sent, or has none: %q", token)
			}
			if page.action != "/api/v1/days/"+scene.iso {
				t.Errorf("action = %q", page.action)
			}
			if held := page.cookies[authCookieName]; held != scene.form.cookies[authCookieName] {
				t.Errorf("the browser no longer holds the ended session's cookie, so the next Save has no proof of account")
			}

			// Save again before signing in: the same answer, with what was typed since.
			edited := note + " (edited)"
			second, note := readRefusedEntry(t, page, page.submit(t, scene.app, url.Values{"notes": {edited}}))
			if note != edited {
				t.Fatalf("second refusal: note = %q, want %q", note, edited)
			}
			// The cookie left in the browser opens nothing.
			for _, path := range []string{"/dashboard", "/api/v1/days/" + scene.iso} {
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.Header.Set("Cookie", cookieHeaderFromMap(second.cookies))
				opened := mustAppResponse(t, scene.app, request)
				_ = opened.Body.Close()
				if opened.StatusCode == http.StatusOK {
					t.Fatalf("GET %s answers 200 to the ended session", path)
				}
			}
			if logs := scene.stored(t, scene.user.ID); len(logs) != 0 {
				t.Fatalf("a refused save stored %d days", len(logs))
			}

			again := second.signedInAs(t, loginAndExtractAuthCookieWithCSRF(t, scene.app, scene.user.Email, "StrongPass1"))
			saved := again.submit(t, scene.app, url.Values{"notes": {edited}})
			defer func() { _ = saved.Body.Close() }()
			assertStatusCode(t, saved, http.StatusSeeOther)
			if location := saved.Header.Get("Location"); location != calendarLanding(scene.iso) {
				t.Fatalf("Location = %q, want the calendar day", location)
			}
			logs := scene.stored(t, scene.user.ID)
			if len(logs) != 1 {
				t.Fatalf("%d days stored, want 1", len(logs))
			}
			day := logs[0]
			if day.Notes != strings.TrimSpace(edited) || day.Mood != 4 || day.BBT == nil || *day.BBT != 36.71 || !slices.Equal(day.SymptomIDs, []uint{scene.symptom.ID}) {
				t.Fatalf("stored day = notes %q mood %d bbt %v symptoms %v", day.Notes, day.Mood, day.BBT, day.SymptomIDs)
			}
		})
	}
}

// TestEndedSessionEntryIsRefusedToAnotherAccount: the page stays open while
// somebody else signs in beside it. Its Save writes nothing to either account
// and the answer shows nothing of the entry.
func TestEndedSessionEntryIsRefusedToAnotherAccount(t *testing.T) {
	t.Parallel()

	scene := newEndedEntryScene(t, "ended-first@example.com")
	other := createOnboardingTestUser(t, scene.database, "ended-second@example.com", "StrongPass1", true)
	ageAuthSessions(t, scene.database, scene.user.ID, 31*time.Minute)
	page, note := readRefusedEntry(t, scene.form, scene.form.submit(t, scene.app, scene.typed()))

	response := page.signedInAs(t, loginAndExtractAuthCookieWithCSRF(t, scene.app, other.Email, "StrongPass1")).submit(t, scene.app, url.Values{"notes": {note}})
	body := mustReadBodyString(t, response.Body)
	assertStatusCode(t, response, http.StatusConflict)
	if strings.Contains(body, "slept") || strings.Contains(body, "36.71") {
		t.Fatalf("the other account is shown the entry: %s", body)
	}
	for _, userID := range []uint{scene.user.ID, other.ID} {
		if logs := scene.stored(t, userID); len(logs) != 0 {
			t.Fatalf("account %d has %d days stored", userID, len(logs))
		}
	}

	// Control: the same page saves once its own account signs in.
	own := page.signedInAs(t, loginAndExtractAuthCookieWithCSRF(t, scene.app, scene.user.Email, "StrongPass1")).submit(t, scene.app, url.Values{"notes": {note}})
	_ = own.Body.Close()
	assertStatusCode(t, own, http.StatusSeeOther)
	if first, second := scene.stored(t, scene.user.ID), scene.stored(t, other.ID); len(first) != 1 || len(second) != 0 {
		t.Fatalf("%d days stored for the first account and %d for the other, want 1 and 0", len(first), len(second))
	}
}

// TestSecondRefusalOfAnEndedEntryKeepsTheNote: the save after signing in goes
// through every check of a day save, and its refusal still gives the note back.
func TestSecondRefusalOfAnEndedEntryKeepsTheNote(t *testing.T) {
	t.Parallel()

	scene := newEndedEntryScene(t, "ended-conflict@example.com")
	ageAuthSessions(t, scene.database, scene.user.ID, 31*time.Minute)
	page, note := readRefusedEntry(t, scene.form, scene.form.submit(t, scene.app, scene.typed()))
	if err := scene.database.Model(&scene.symptom).Update("name", "Another name").Error; err != nil {
		t.Fatalf("rename: %v", err)
	}

	response := page.signedInAs(t, loginAndExtractAuthCookieWithCSRF(t, scene.app, scene.user.Email, "StrongPass1")).submit(t, scene.app, url.Values{"notes": {note}})
	body := mustReadBodyString(t, response.Body)
	assertStatusCode(t, response, http.StatusConflict)
	field := htmlFindElement(mustParseHTMLDocument(t, body), func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-refused-note")
	})
	if field == nil || field.FirstChild == nil || field.FirstChild.Data != endedEntryNote {
		t.Fatalf("the second refusal loses the note: %s", body)
	}
}

// TestEndedSessionShowsNoEntryWithoutProofOfAccount: anything short of a cookie
// this server issued for the account every binding names is answered with the
// sign-in page, as before, and the rejected cookie is dropped as before.
func TestEndedSessionShowsNoEntryWithoutProofOfAccount(t *testing.T) {
	t.Parallel()

	cookieFor := func(t *testing.T, user models.User, epoch string, lifetime time.Duration, issued time.Time) string {
		t.Helper()
		authService := services.NewAuthService(nil)
		authService.ConfigureSessionEpoch(epoch)
		token, _, err := authService.BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), user.ID, user.Role, user.AuthSessionVersion, lifetime, issued)
		if err != nil {
			t.Fatalf("build token: %v", err)
		}
		return authCookieName + "=" + sealAuthCookieTokenForTest(t, token)
	}
	idle := func(t *testing.T, scene *endedEntryScene) {
		ageAuthSessions(t, scene.database, scene.user.ID, 31*time.Minute)
	}
	cases := map[string]struct {
		prepare func(t *testing.T, scene *endedEntryScene, other models.User, otherBinding string)
		typed   url.Values
		drop    []string
	}{
		"the cookie names another account": {prepare: func(t *testing.T, scene *endedEntryScene, other models.User, _ string) {
			scene.form = scene.form.signedInAs(t, loginAndExtractAuthCookieWithCSRF(t, scene.app, other.Email, "StrongPass1"))
			ageAuthSessions(t, scene.database, other.ID, 31*time.Minute)
		}},
		"the form names another account": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, binding string) {
			idle(t, scene)
			scene.form.fields.Set(dayFormAccountWireName, binding)
		}},
		"one of two bindings names another account": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, binding string) {
			idle(t, scene)
			scene.form.fields.Add(dayFormAccountWireName, binding)
		}},
		"no binding": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) { idle(t, scene) }, drop: []string{dayFormAccountWireName}},
		"an empty binding": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			idle(t, scene)
			scene.form.fields.Set(dayFormAccountWireName, "")
		}},
		"no cookie": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			delete(scene.form.cookies, authCookieName)
		}},
		"a damaged cookie": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			scene.form.cookies[authCookieName] = scene.form.cookies[authCookieName][:40] + "AAAA"
		}},
		"a session from before a restore": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			scene.form = scene.form.signedInAs(t, cookieFor(t, scene.user, "another-epoch", defaultAuthTokenTTL, time.Now()))
		}},
		"a session past its lifetime": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			scene.form = scene.form.signedInAs(t, cookieFor(t, scene.user, testAuthSessionEpoch, time.Hour, time.Now().Add(-2*time.Hour)))
		}},
		"an account deleted since": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			if err := scene.database.Delete(&models.User{}, scene.user.ID).Error; err != nil {
				t.Fatalf("delete the account: %v", err)
			}
		}},
		"a delete":       {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) { idle(t, scene) }, typed: url.Values{"_method": {"DELETE"}}},
		"a partial save": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) { idle(t, scene) }, typed: url.Values{"_method": {"PATCH"}}},
		"a cycle-start mark": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			idle(t, scene)
			scene.form.action = "/api/v1/days/" + scene.iso + "/cycle-start"
		}, drop: []string{"_method"}},
		"a date that is none": {prepare: func(t *testing.T, scene *endedEntryScene, _ models.User, _ string) {
			idle(t, scene)
			scene.form.action = "/api/v1/days/2026-13-45"
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			slug := strings.ReplaceAll(name, " ", "-")
			scene := newEndedEntryScene(t, "proof-"+slug+"@example.com")
			other := createOnboardingTestUser(t, scene.database, "proof-other-"+slug+"@example.com", "StrongPass1", true)
			binding := renderedDayFormAccount(t, scene.app, loginAndExtractAuthCookieWithCSRF(t, scene.app, other.Email, "StrongPass1"), "/dashboard")
			c.prepare(t, &scene, other, binding)

			typed := scene.typed()
			for field, values := range c.typed {
				typed[field] = values
			}
			response := scene.form.submit(t, scene.app, typed, c.drop...)
			body := mustReadBodyString(t, response.Body)
			response.Body = io.NopCloser(strings.NewReader(body))
			assertSentToSignIn(t, response)
			if strings.Contains(body, "slept") {
				t.Fatalf("the answer shows the entry: %s", body)
			}
			if _, held := browserAfter(scene.form.cookies, response)[authCookieName]; held {
				t.Fatal("the browser keeps the rejected cookie")
			}
		})
	}
}

// TestEndedSessionAnswersEveryOtherRequestAsBefore pins the gate for whoever is
// not a day form without JavaScript: the 401 fragment and envelope byte for byte,
// the redirects, and the rejected cookie dropped.
func TestEndedSessionAnswersEveryOtherRequestAsBefore(t *testing.T) {
	t.Parallel()

	spec := unauthorizedErrorSpec()
	copyKey := services.AuthErrorTranslationKey(spec.Key)
	fragment := httpx.StatusErrorMarkup(mustLocaleMessages(t, i18n.LangEN)[copyKey], copyKey)
	encoded, err := json.Marshal(apiErrorEnvelope(spec))
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	envelope := string(encoded)

	day := "/api/v1/days/{iso}"
	cases := map[string]struct {
		method, path string
		headers      map[string]string
		put          bool
		status       int
		want         string
		location     string
		flash        bool
	}{
		"day save, htmx":               {method: http.MethodPut, path: day, headers: map[string]string{"HX-Request": "true", "Accept": noJSBrowserAccept}, status: http.StatusUnauthorized, want: fragment},
		"day save, htmx form post":     {method: http.MethodPost, put: true, path: day, headers: map[string]string{"HX-Request": "true", "Accept": noJSBrowserAccept}, status: http.StatusUnauthorized, want: fragment},
		"day save, JSON":               {method: http.MethodPut, path: day, headers: map[string]string{"Accept": "application/json"}, status: http.StatusUnauthorized, want: envelope},
		"day save, JSON form post":     {method: http.MethodPost, put: true, path: day, headers: map[string]string{"Accept": "application/json"}, status: http.StatusUnauthorized, want: envelope},
		"day save, form, no Accept":    {method: http.MethodPost, put: true, path: day, status: http.StatusUnauthorized, want: envelope},
		"day save, real verb, browser": {method: http.MethodPut, path: day, headers: map[string]string{"Accept": noJSBrowserAccept}, status: http.StatusUnauthorized, want: envelope},
		"settings form":                {method: http.MethodPost, path: "/api/v1/symptoms", headers: map[string]string{"Accept": noJSBrowserAccept}, status: http.StatusSeeOther, location: "/login", flash: true},
		"API read":                     {method: http.MethodGet, path: day, headers: map[string]string{"Accept": "application/json"}, status: http.StatusUnauthorized, want: envelope},
		"page":                         {method: http.MethodGet, path: "/dashboard", headers: map[string]string{"Accept": noJSBrowserAccept}, status: http.StatusSeeOther, location: "/login"},
		"calendar page":                {method: http.MethodGet, path: "/calendar", headers: map[string]string{"Accept": noJSBrowserAccept}, status: http.StatusSeeOther, location: "/login"},
	}
	for name, c := range cases {
		for _, ended := range []string{"idle", "revoked"} {
			t.Run(name+", "+ended, func(t *testing.T) {
				t.Parallel()
				scene := newEndedEntryScene(t, "others-"+ended+"-"+strings.NewReplacer(" ", "-", ",", "").Replace(name)+"@example.com")
				if ended == "idle" {
					ageAuthSessions(t, scene.database, scene.user.ID, 31*time.Minute)
				} else {
					endSessionsAgo(t, scene.database, scene.user.ID, time.Hour)
				}

				var body io.Reader
				if c.method != http.MethodGet {
					values := cloneFormValues(scene.form.fields)
					for field, typed := range scene.typed() {
						values[field] = typed
					}
					if !c.put {
						values.Del("_method")
					}
					body = strings.NewReader(values.Encode())
				}
				request := httptest.NewRequest(c.method, strings.ReplaceAll(c.path, "{iso}", scene.iso), body)
				if body != nil {
					request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				}
				request.Header.Set("Accept-Language", "en")
				request.Header.Set("Cookie", cookieHeaderFromMap(scene.form.cookies))
				for header, value := range c.headers {
					request.Header.Set(header, value)
				}
				response := mustAppResponse(t, scene.app, request)
				defer func() { _ = response.Body.Close() }()
				got := mustReadBodyString(t, response.Body)
				assertStatusCode(t, response, c.status)
				if location := response.Header.Get("Location"); location != c.location {
					t.Fatalf("Location = %q, want %q", location, c.location)
				}
				if c.want != "" && got != c.want {
					t.Fatalf("body = %q, want %q", got, c.want)
				}
				if strings.Contains(got, "slept") {
					t.Fatalf("the answer shows the entry: %s", got)
				}
				held := browserAfter(scene.form.cookies, response)
				if _, kept := held[authCookieName]; kept {
					t.Fatal("the browser keeps the rejected cookie")
				}
				if _, flash := held[flashCookieName]; flash != c.flash {
					t.Fatalf("flash set = %v, want %v", flash, c.flash)
				}
			})
		}
	}
}

// TestIdleEndThatCannotBeRecordedDropsTheCookie: only the limit refuses such a
// session, so a longer one would open it again. The entry comes back all the
// same; the cookie does not stay.
func TestIdleEndThatCannotBeRecordedDropsTheCookie(t *testing.T) {
	t.Parallel()

	scene := newEndedEntryScene(t, "ended-unrecorded@example.com")
	ageAuthSessions(t, scene.database, scene.user.ID, 31*time.Minute)
	if err := scene.database.Exec("CREATE TRIGGER refuse_the_end BEFORE UPDATE OF revoked_at ON auth_sessions BEGIN SELECT RAISE(ABORT, 'no write'); END").Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	page, note := readRefusedEntry(t, scene.form, scene.form.submit(t, scene.app, scene.typed()))
	if note != endedEntryNote {
		t.Fatalf("note = %q", note)
	}
	if _, held := page.cookies[authCookieName]; held {
		t.Fatal("the browser keeps a cookie whose session is not recorded as ended")
	}
}

// TestSessionEndedDuringADaySaveKeepsTheEntry: the gate let the save through and
// the write found the session ended. The page is the same.
func TestSessionEndedDuringADaySaveKeepsTheEntry(t *testing.T) {
	t.Parallel()

	handler, _, _, owner := newOwnerSessionRefusalHarness(t)
	app := fiber.New()
	app.Use(MethodOverride(handler))
	app.Use(handler.LanguageMiddleware)
	app.Put("/api/v1/days/:date", func(c fiber.Ctx) error {
		stale := owner
		c.Locals(contextUserKey, &stale)
		return handler.failDaySave(c, mapDayUpsertError(services.ErrAuthSessionVersionChanged))
	})
	binding, err := handler.dayFormAccountBinding(&owner)
	if err != nil {
		t.Fatalf("binding: %v", err)
	}
	form := noJSForm{action: "/api/v1/days/2026-10-02", fields: url.Values{"_method": {"PUT"}, dayFormAccountWireName: {binding}}}
	response := form.submit(t, app, url.Values{"notes": {endedEntryNote}, "mood": {"3"}})
	page, note := readRefusedEntry(t, form, response)
	if note != endedEntryNote || page.fields.Get("mood") != "3" {
		t.Fatalf("entry = %q, %v", note, page.fields)
	}
	assertRefusalLeavesTheSessionCookie(t, response, handler)
}

// TestRefusalOtherThanSignedOutShowsNoKeptEntry: the request deadline answers
// after the entry was kept. Its page says nothing of signing in, so it does not
// carry the form that does.
func TestRefusalOtherThanSignedOutShowsNoKeptEntry(t *testing.T) {
	t.Parallel()

	handler, _, _, owner := newOwnerSessionRefusalHarness(t)
	app := fiber.New()
	app.Use(MethodOverride(handler))
	app.Use(handler.LanguageMiddleware)
	app.Use(RequestDeadlineGuard(time.Millisecond, handler))
	kept := false
	app.Put("/api/v1/days/:date", func(c fiber.Ctx) error {
		<-c.Context().Done()
		kept = handler.keepRefusedDayEntry(c, owner.ID)
		return handler.apiError(c, unauthorizedErrorSpec())
	})
	binding, err := handler.dayFormAccountBinding(&owner)
	if err != nil {
		t.Fatalf("binding: %v", err)
	}
	form := noJSForm{action: "/api/v1/days/2026-10-02", fields: url.Values{"_method": {"PUT"}, dayFormAccountWireName: {binding}}}
	response := form.submit(t, app, url.Values{"notes": {endedEntryNote}})
	body := mustReadBodyString(t, response.Body)
	assertStatusCode(t, response, http.StatusServiceUnavailable)
	if !kept {
		t.Fatal("the entry was never kept, so this test proves nothing")
	}
	if strings.Contains(body, "data-refused-entry") || strings.Contains(body, "slept") {
		t.Fatalf("the timeout page carries the entry: %s", body)
	}
}

// TestEndedSessionEntryCarriesEveryFieldOfTheDayForms reads the names off the
// rendered forms, so a field either form gains and the page forgets fails here.
// A name no form has does not come back.
func TestEndedSessionEntryCarriesEveryFieldOfTheDayForms(t *testing.T) {
	t.Parallel()

	for name, page := range map[string]struct{ path, flag string }{
		"calendar":  {path: "/calendar/day/{iso}?mode=edit", flag: "data-day-editor-form"},
		"dashboard": {path: "/dashboard", flag: "data-dashboard-save-form"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene := newEndedEntryScene(t, "ended-fields-"+name+"@example.com")
			if err := scene.database.Model(&models.User{}).Where("id = ?", scene.user.ID).Updates(map[string]any{
				"track_bbt": true, "track_bbt_details": true, "track_cervical_mucus": true, "track_lh_test": true,
				"hide_sex_chip": false, "hide_cycle_factors": false, "hide_notes_field": false,
			}).Error; err != nil {
				t.Fatalf("show every field: %v", err)
			}
			form := renderNoJSForm(t, scene.app, strings.ReplaceAll(page.path, "{iso}", scene.iso), authCookieMap(t, scene.authCookie), formWithFlag(page.flag))

			typed := url.Values{"invented": {"x"}, "base_invented": {"x"}, "csrf": {"x"}}
			names := map[string]bool{}
			for _, control := range htmlFindElements(form.node, func(node *html.Node) bool {
				return node.Type == html.ElementNode && slices.Contains([]string{"input", "textarea", "select", "button"}, node.Data) && htmlAttr(node, "name") != ""
			}) {
				name := htmlAttr(control, "name")
				names[name] = true
				if slices.Contains([]string{"csrf_token", "_method", dayFormAccountWireName}, name) {
					continue
				}
				typed[name] = []string{"sent " + name}
				typed["base_"+name] = []string{"sent base " + name}
			}
			for _, load := range []string{"notes", "bbt", "bbt_time", "mucus_sensation", "lh_test", "cycle_factor_keys", "symptom_ids", "is_period"} {
				if !names[load] {
					t.Fatalf("the %s form renders no %s, so this test proves nothing about it", name, load)
				}
			}
			ageAuthSessions(t, scene.database, scene.user.ID, 31*time.Minute)

			back, note := readRefusedEntry(t, form, form.submit(t, scene.app, typed))
			if note != "sent notes" {
				t.Errorf("note = %q", note)
			}
			for name := range names {
				if name == "notes" {
					continue
				}
				if len(back.fields[name]) == 0 {
					t.Errorf("%s does not come back", name)
				}
				if want := typed.Get(name); want != "" && back.fields.Get(name) != want {
					t.Errorf("%s = %q, want %q", name, back.fields.Get(name), want)
				}
			}
			for _, name := range []string{"base_notes", "base_mood", "base_symptom_ids"} {
				if back.fields.Get(name) != typed.Get(name) {
					t.Errorf("%s = %q, want %q", name, back.fields.Get(name), typed.Get(name))
				}
			}
			for name := range back.fields {
				if strings.Contains(name, "invented") || name == "csrf" {
					t.Errorf("the page repeats the made-up field %q", name)
				}
			}
		})
	}
}

// TestCSRFRefusalOfADaySaveSaysWhereTheTextMayBe: that check runs before
// anything is known of the sender, so the page shows none of the entry. It says
// the entry was not saved; a form that is no day save keeps its page.
func TestCSRFRefusalOfADaySaveSaysWhereTheTextMayBe(t *testing.T) {
	t.Parallel()

	scene := newEndedEntryScene(t, "ended-csrf@example.com")
	hint := template.HTMLEscapeString(englishCopy(t, "form_refusal.entry_browser_back"))

	save := scene.form.submit(t, scene.app, scene.typed(), "csrf_token")
	body := mustReadBodyString(t, save.Body)
	assertStatusCode(t, save, http.StatusForbidden)
	if !strings.Contains(body, hint) || strings.Contains(body, "slept") {
		t.Fatalf("the refused save: %s", body)
	}
	remove := scene.form.submit(t, scene.app, url.Values{"_method": {"DELETE"}}, "csrf_token")
	body = mustReadBodyString(t, remove.Body)
	assertStatusCode(t, remove, http.StatusForbidden)
	if strings.Contains(body, hint) {
		t.Fatalf("a refused delete speaks of an entry: %s", body)
	}
}
