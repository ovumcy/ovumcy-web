package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/net/html"
)

// An outdated symptom form sends both the name and the icon it showed, plus the
// base values beside them. Only what the person changed may be written.
func TestSettingsSymptomOutdatedForm(t *testing.T) {
	ctx := newSettingsSymptomsHTMXTestContext(t, "symptom-outdated-form@example.com")

	symptom := models.SymptomType{UserID: ctx.user.ID, Name: "Alpha", Icon: "🔥", Color: "#FF0000"}
	if err := ctx.database.Create(&symptom).Error; err != nil {
		t.Fatalf("create symptom: %v", err)
	}
	path := "/api/v1/symptoms/" + strconv.FormatUint(uint64(symptom.ID), 10)

	page := func(name string, icon string, baseName string, baseIcon string) url.Values {
		return url.Values{
			"csrf_token": {ctx.csrfToken},
			"name":       {name},
			"icon":       {icon},
			"base_name":  {baseName},
			"base_icon":  {baseIcon},
		}
	}
	send := func(form url.Values, headers map[string]string) (int, string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		request.Header.Set("Cookie", joinCookieHeader(ctx.authCookie, cookiePair(ctx.csrfCookie)))
		bindDayWriteForTest(t, request, ctx.user.ID)
		response, err := ctx.app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("update symptom: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		return response.StatusCode, string(body)
	}
	assertStored := func(label string, name string, icon string) {
		t.Helper()
		stored := models.SymptomType{}
		if err := ctx.database.First(&stored, symptom.ID).Error; err != nil {
			t.Fatalf("%s: reload: %v", label, err)
		}
		if stored.Name != name || stored.Icon != icon {
			t.Fatalf("%s: stored %q %q, want %q %q", label, stored.Name, stored.Icon, name, icon)
		}
	}
	// assertRow reads the redrawn card: its header, what its fields hold and
	// what they count as shown.
	assertRow := func(label string, body string, title string, name string, baseName string, icon string, baseIcon string) {
		t.Helper()
		document := mustParseHTMLDocument(t, body)
		row := htmlElementByAttr(document, "data-symptom-id", strconv.FormatUint(uint64(symptom.ID), 10))
		if row == nil {
			t.Fatalf("%s: no card in the answer", label)
		}
		values := map[string]string{}
		header := ""
		var walk func(*html.Node)
		walk = func(node *html.Node) {
			if node.Type == html.ElementNode && node.Data == "input" {
				values[htmlAttr(node, "name")] = htmlAttr(node, "value")
			}
			if node.Type == html.ElementNode && node.Data == "p" && node.FirstChild != nil && header == "" {
				header = node.FirstChild.Data
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		}
		walk(row)
		got := []string{header, values["name"], values["base_name"], values["icon"], values["base_icon"]}
		want := []string{title, name, baseName, icon, baseIcon}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: card holds %q, want %q", label, got, want)
		}
	}

	rendered := performSettingsSymptomsHTMXRequest(t, ctx, http.MethodPatch, path, page("Alpha", "🔥", "Alpha", "🔥"))
	assertRow("saved unchanged", rendered, "Alpha", "Alpha", "Alpha", "🔥", "🔥")

	// Another page renames; the outdated one changes the icon only.
	performSettingsSymptomsHTMXRequest(t, ctx, http.MethodPatch, path, page("Beta", "🔥", "Alpha", "🔥"))
	performSettingsSymptomsHTMXRequest(t, ctx, http.MethodPatch, path, page("Alpha", "💧", "Alpha", "🔥"))
	assertStored("outdated icon change", "Beta", "💧")

	conflict := page("Gamma", "🔥", "Alpha", "🔥")
	const message = "This symptom was changed elsewhere"

	status, body := send(conflict, map[string]string{"HX-Request": "true"})
	if status != http.StatusOK || !strings.Contains(body, "status-error") || !strings.Contains(body, message) {
		t.Fatalf("htmx conflict: status %d, want the refusal in the card", status)
	}
	// Typed name kept on the current base; the untouched icon shows the stored one.
	assertRow("htmx conflict", body, "Beta", "Gamma", "Beta", "💧", "💧")
	assertStored("htmx conflict", "Beta", "💧")

	status, body = send(conflict, map[string]string{"Accept": "application/json"})
	if status != http.StatusConflict || !strings.Contains(body, "symptom changed elsewhere") {
		t.Fatalf("json conflict: status %d body %s", status, body)
	}

	status, body = send(conflict, map[string]string{"Accept": "text/html"})
	if status != http.StatusConflict || !strings.Contains(body, message) {
		t.Fatalf("conflict without JavaScript: status %d, want 409 with the refusal", status)
	}
	assertRow("conflict without JavaScript", body, "Beta", "Gamma", "Beta", "💧", "💧")
	assertStored("conflict without JavaScript", "Beta", "💧")
	// The page was answered on an API route; its way back must be a page.
	if !strings.Contains(strings.ToLower(body), `href="/privacy?back=%2fsettings"`) {
		t.Fatal("conflict without JavaScript: the privacy link does not lead back to the settings page")
	}

	// Another refusal keeps the base the text was typed against.
	_, body = send(page("<", "💧", "Alpha", "💧"), map[string]string{"HX-Request": "true"})
	assertRow("invalid name", body, "<", "<", "Alpha", "💧", "💧")

	// A caller without base values behaves as before.
	status, _ = send(url.Values{"csrf_token": {ctx.csrfToken}, "name": {"Alpha"}, "icon": {"🔥"}}, map[string]string{"Accept": "application/json"})
	if status != http.StatusOK {
		t.Fatalf("caller without base values: status %d", status)
	}
	assertStored("caller without base values", "Alpha", "🔥")
}
