package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/net/html"
)

// assertPageSignOut holds a signed-in page to one sign-out form under hook, and
// to its shape: a confirmed plain POST to /logout with the CSRF field and a
// named button, never the raw API route.
func assertPageSignOut(t *testing.T, page, body, hook string) {
	t.Helper()

	if strings.Contains(body, `action="/api/v1/sessions/current"`) {
		t.Errorf("%s: sign-out must not post to the raw API route", page)
	}
	forms := htmlFindElements(mustParseHTMLDocument(t, body), func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "form" && htmlHasAttr(node, hook)
	})
	if len(forms) != 1 {
		t.Errorf("%s: expected one %s sign-out form, got %d", page, hook, len(forms))
		return
	}
	form := forms[0]
	if action, method := htmlAttr(form, "action"), htmlAttr(form, "method"); action != "/logout" || method != "post" {
		t.Errorf("%s: expected sign-out to POST to /logout, got %q %q", page, method, action)
	}
	if strings.TrimSpace(htmlAttr(form, "data-confirm")) == "" || strings.TrimSpace(htmlAttr(form, "data-confirm-accept")) == "" {
		t.Errorf("%s: expected sign-out to ask for confirmation with its own accept label", page)
	}
	if htmlHasAttr(form, "hx-post") || htmlHasAttr(form, "hx-confirm") {
		t.Errorf("%s: expected sign-out to stay a plain form POST", page)
	}
	token := htmlFindElement(form, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "input" && htmlAttr(node, "name") == "csrf_token"
	})
	if token == nil || htmlAttr(token, "type") != "hidden" {
		t.Errorf("%s: expected sign-out to carry a hidden csrf_token field", page)
	}
	button := htmlFindElement(form, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "button" && htmlAttr(node, "type") == "submit"
	})
	if button == nil || strings.TrimSpace(htmlAttr(button, "aria-label")+htmlNodeText(button)) == "" {
		t.Errorf("%s: expected sign-out to submit through a named button", page)
	}
}

// TestASVS_V7_4_4_EverySignedInPageCarriesSignOut covers the pages a session
// opens at will: the header carries sign-out wherever navigation is drawn, the
// footer where it is not. The one-time pages are held to the same shape where
// their own tests open them.
func TestASVS_V7_4_4_EverySignedInPageCarriesSignOut(t *testing.T) {
	app, database, handler := newOnboardingTestAppWithHandler(t)
	user := createOnboardingTestUser(t, database, "sign-out-everywhere@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	for _, path := range []string{"/", "/dashboard", "/calendar", "/stats", "/settings", "/settings/2fa", "/privacy"} {
		assertPageSignOut(t, path, fetchPageBody(t, app, path, authCookie), "data-header-sign-out")
	}
	assertPageSignOut(t, "/settings account card", fetchPageBody(t, app, "/settings", authCookie), "data-settings-sign-out")

	missing := httptest.NewRequest(http.MethodGet, "/no-such-page", nil)
	missing.Header.Set("Accept", "text/html")
	missing.Header.Set("Cookie", authCookie)
	notFound := mustAppResponse(t, app, missing)
	assertStatusCode(t, notFound, http.StatusNotFound)
	assertPageSignOut(t, "404", mustReadBodyString(t, notFound.Body), "data-header-sign-out")

	newcomer := createOnboardingTestUser(t, database, "sign-out-onboarding@example.com", "StrongPass1", false)
	newcomerCookie := loginAndExtractAuthCookie(t, app, newcomer.Email, "StrongPass1")
	assertPageSignOut(t, "/onboarding", fetchPageBody(t, app, "/onboarding", newcomerCookie), "data-footer-sign-out")

	handler.SetRequireTOTP(true)
	assertPageSignOut(t, "required /settings/2fa", fetchPageBody(t, app, "/settings/2fa", authCookie), "data-footer-sign-out")

	guest := fetchPageBody(t, app, "/privacy", "")
	if strings.Contains(guest, `action="/logout"`) {
		t.Error("a signed-out page must offer no sign-out")
	}
}

func TestDashboardHeaderShowsNoAccountIdentity(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "identity-owner@example.com", "StrongPass1", true)
	if err := database.Model(&models.User{}).Where("id = ?", user.ID).Update("display_name", "Maya").Error; err != nil {
		t.Fatalf("seed display name: %v", err)
	}
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("dashboard request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", response.StatusCode)
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read dashboard body: %v", err)
	}
	rendered := string(body)
	for _, identity := range []string{"identity-owner", "Maya"} {
		if strings.Contains(rendered, identity) {
			t.Fatalf("did not expect the account identity %q on the dashboard: the header names no account", identity)
		}
	}
}

func TestDashboardHeaderOmitsLanguageSwitch(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "lang-switch-labels@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	rendered := mustRenderDashboard(t, app, authCookie, "ru")
	for _, label := range []string{"RU", "EN", "ES"} {
		if strings.Contains(rendered, ">"+label+"</a>") {
			t.Fatalf("did not expect %s language shortcut in dashboard header", label)
		}
	}
}

func TestDashboardYesterdayLinkTargetsCalendarEditModeForSelectedDay(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "yesterday-link@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	rendered := mustRenderDashboard(t, app, authCookie, "en")
	yesterdayLinkPattern := regexp.MustCompile(`href="/calendar\?month=\d{4}-\d{2}&day=\d{4}-\d{2}-\d{2}&edit=1"`)
	if !yesterdayLinkPattern.MatchString(rendered) {
		t.Fatalf("expected yesterday link to target calendar selected day edit mode, got %q", rendered)
	}
	if strings.Contains(rendered, `selected=`) {
		t.Fatalf("did not expect legacy selected query parameter in dashboard links")
	}
}

func TestCalendarSelectedDayLoadsEditModeWhenRequested(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "calendar-edit-selected@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	request := httptest.NewRequest(http.MethodGet, "/calendar?month=2026-03&day=2026-03-12&edit=1", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("calendar request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", response.StatusCode)
	}

	rendered := mustReadBodyString(t, response.Body)
	if !strings.Contains(rendered, `data-selected-date="2026-03-12"`) {
		t.Fatalf("expected calendar page to keep the selected day in the view state, got %q", rendered)
	}
	dayEditor := htmlElementByID(mustParseHTMLDocument(t, rendered), "day-editor")
	if dayEditor == nil {
		t.Fatalf("expected a #day-editor container on the calendar page, got %q", rendered)
	}
	loader := htmlElementByAttr(dayEditor, "hx-trigger", "load")
	if loader == nil {
		t.Fatalf("expected #day-editor to hold an hx-trigger=load lazy-loader, got %q", rendered)
	}
	if got := htmlAttr(loader, "hx-get"); got != "/calendar/day/2026-03-12?mode=edit" {
		t.Fatalf("expected the #day-editor lazy-loader to fetch edit mode from /calendar/day/2026-03-12?mode=edit, got hx-get=%q", got)
	}
}

// navSectionHooks lists the section destinations a navigation landmark offers,
// in document order, by their stable data-nav-link hooks.
func navSectionHooks(root *html.Node) []string {
	links := htmlFindElements(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-nav-link")
	})
	hooks := make([]string, 0, len(links))
	for _, link := range links {
		hooks = append(hooks, htmlAttr(link, "data-nav-link"))
	}
	return hooks
}

// desktopPrimaryNavigation returns the header's desktop navigation landmark.
func desktopPrimaryNavigation(root *html.Node) *html.Node {
	return htmlElementByTagAndClass(root, "nav", "header-nav")
}

// pageHeader returns the page's banner: the brand, the section links and the
// header tools (theme switch, settings gear and sign-out).
func pageHeader(root *html.Node) *html.Node {
	return htmlFindElement(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "header"
	})
}

// settingsHrefTargets lists, in document order, the href values under root that
// lead to the settings page. A bare path, a query and a section fragment are
// the same destination as far as a reader of the navigation is concerned.
func settingsHrefTargets(root *html.Node) []string {
	links := htmlFindElements(root, func(node *html.Node) bool {
		if node.Type != html.ElementNode || !htmlHasAttr(node, "href") {
			return false
		}
		path, _, _ := strings.Cut(htmlAttr(node, "href"), "#")
		path, _, _ = strings.Cut(path, "?")
		return path == "/settings" || strings.HasPrefix(path, "/settings/")
	})
	targets := make([]string, 0, len(links))
	for _, link := range links {
		targets = append(targets, htmlAttr(link, "href"))
	}
	return targets
}

// TestDesktopHeaderOffersASingleSettingsEntry pins the one-entry contract for
// the header: beside the theme switch and sign-out stands a settings gear, and
// the gear is the header's only route to settings. A glyph-only
// link needs an accessible name of its own; the glyph stays out of the tree.
func TestDesktopHeaderOffersASingleSettingsEntry(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "single-settings-entry@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	for _, path := range []string{"/dashboard", "/calendar", "/stats", "/settings"} {
		document := mustParseHTMLDocument(t, fetchPageBody(t, app, path, authCookie))

		header := pageHeader(document)
		if header == nil {
			t.Fatalf("%s: expected the page header to render", path)
		}

		targets := settingsHrefTargets(header)
		if len(targets) != 1 {
			t.Errorf(
				"%s: the header offers %d controls leading to settings (%v); exactly one must",
				path, len(targets), targets,
			)
		}

		entry := headerSettingsLink(header)
		if entry == nil {
			t.Fatalf("%s: the header's settings entry must be the gear carrying data-header-settings-link", path)
		}
		if got := strings.TrimSpace(htmlAttr(entry, "aria-label")); got == "" {
			t.Errorf("%s: the settings gear must carry an accessible name", path)
		}
		if strings.TrimSpace(htmlNodeText(entry)) != "" {
			t.Errorf("%s: the settings gear draws a glyph only, got text %q", path, htmlNodeText(entry))
		}
	}
}

// navLinkIsActive reports whether a navigation element carries the active
// treatment: the nav-link-active / nav-user-chip-active class family plus the
// aria-current="page" semantics that make the marking readable to assistive
// technology.
func navLinkIsActive(node *html.Node, activeClass string) bool {
	styled, current := navActiveMarking(node, activeClass)
	return styled && current
}

// navActiveMarking splits an active-state marking into its two halves: the fill
// a sighted reader sees and the aria-current="page" a screen reader hears. Both
// are asserted separately because either one alone is the defect — a class with
// no attribute marks the current section for eyes only, an attribute with no
// class announces a page that does not look current.
func navActiveMarking(node *html.Node, activeClass string) (styled, current bool) {
	return slices.Contains(strings.Fields(htmlAttr(node, "class")), activeClass),
		htmlAttr(node, "aria-current") == "page"
}

// navCurrentEntries lists, in document order, the elements under root that
// declare themselves the current page.
func navCurrentEntries(root *html.Node) []*html.Node {
	return htmlFindElements(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlAttr(node, "aria-current") == "page"
	})
}

// headerSettingsLink returns the header's settings gear.
func headerSettingsLink(root *html.Node) *html.Node {
	return htmlFindElement(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-header-settings-link")
	})
}

// TestDesktopSettingsEntryMarksSettingsAsTheCurrentSection pins the gear's
// active state: on /settings it carries the selection fill and aria-current,
// computed with the same isActiveRoute call the section links use, and on every
// other section it carries neither.
func TestDesktopSettingsEntryMarksSettingsAsTheCurrentSection(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "settings-active-state@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	for _, path := range []string{"/dashboard", "/calendar", "/stats", "/settings"} {
		document := mustParseHTMLDocument(t, fetchPageBody(t, app, path, authCookie))

		desktop := desktopPrimaryNavigation(document)
		if desktop == nil {
			t.Fatalf("%s: expected the desktop primary navigation to render", path)
		}
		gear := headerSettingsLink(document)
		if gear == nil {
			t.Fatalf("%s: expected the header settings gear to render", path)
		}

		onSettings := path == "/settings"
		if got := navLinkIsActive(gear, "header-settings-link-active"); got != onSettings {
			t.Errorf(
				"%s: the header settings gear reports active=%t, expected %t (class=%q aria-current=%q)",
				path, got, onSettings, htmlAttr(gear, "class"), htmlAttr(gear, "aria-current"),
			)
		}

		// The mechanism is shared, so the section links must keep marking their
		// own page: an active chip that came at their cost is not the fix.
		insights := htmlElementByAttr(desktop, "data-nav-link", "insights")
		if insights == nil {
			t.Fatalf("%s: expected the insights section link to render", path)
		}
		if got, want := slices.Contains(strings.Fields(htmlAttr(insights, "class")), "nav-link-active"), path == "/stats"; got != want {
			t.Errorf("%s: the insights section link reports active=%t, expected %t", path, got, want)
		}
	}
}

// navEntrySection names the section a navigation entry leads to. Section links
// carry the stable data-nav-link hook; the header's settings gear is identified
// by its own hook instead.
func navEntrySection(node *html.Node) string {
	if hook := htmlAttr(node, "data-nav-link"); hook != "" {
		return hook
	}
	if htmlHasAttr(node, "data-header-settings-link") {
		return "settings"
	}
	return ""
}

// assertNavMarking pins both halves of one navigation entry's active state
// against what the requested page expects of it.
func assertNavMarking(t *testing.T, path, entry string, node *html.Node, activeClass string, want bool) {
	t.Helper()

	styled, current := navActiveMarking(node, activeClass)
	if styled != want || current != want {
		t.Errorf(
			"%s: the %s reports styled=%t aria-current=%t, expected %t for both (class=%q aria-current=%q)",
			path, entry, styled, current, want, htmlAttr(node, "class"), htmlAttr(node, "aria-current"),
		)
	}
}

// TestNavigationMarksTheCurrentSectionForAssistiveTechnology extends to the rest
// of the navigation the marking the desktop account chip already carried. Today,
// Calendar and Insights announced their own page through nav-link-active in the
// header and mobile-tabbar-link-active in the bottom bar, and the tab bar's
// settings icon through the latter alone — a fill and a weight, with nothing
// behind them, so a screen reader reading the four entries out had no way to say
// which page it was already on. Each landmark now marks exactly one entry, marks
// it both ways, and leaves the other three unmarked in both ways: an attribute
// left on an inactive link announces a second current page.
func TestNavigationMarksTheCurrentSectionForAssistiveTechnology(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "nav-aria-current@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	for _, current := range []struct{ path, section string }{
		{"/dashboard", "today"},
		{"/calendar", "calendar"},
		{"/stats", "insights"},
		{"/settings", "settings"},
	} {
		document := mustParseHTMLDocument(t, fetchPageBody(t, app, current.path, authCookie))

		desktop := desktopPrimaryNavigation(document)
		if desktop == nil {
			t.Fatalf("%s: expected the desktop primary navigation to render", current.path)
		}
		header := pageHeader(document)
		if header == nil {
			t.Fatalf("%s: expected the page header to render", current.path)
		}
		tabbar := htmlElementByTagAndClass(document, "nav", "mobile-tabbar")
		if tabbar == nil {
			t.Fatalf("%s: expected the bottom tab bar to render", current.path)
		}

		// The header counts as one surface: its section links and the settings
		// gear beside them together mark exactly one current page.
		for _, landmark := range []struct {
			name string
			root *html.Node
		}{
			{"header", header},
			{"bottom tab bar", tabbar},
		} {
			marked := navCurrentEntries(landmark.root)
			if len(marked) != 1 {
				t.Errorf(
					"%s: the %s marks %d entries with aria-current=\"page\", expected exactly one",
					current.path, landmark.name, len(marked),
				)
				continue
			}
			if got := navEntrySection(marked[0]); got != current.section {
				t.Errorf(
					"%s: the %s marks the %q entry as the current page, expected %q",
					current.path, landmark.name, got, current.section,
				)
			}
		}

		// The header reaches settings through the gear, which
		// TestDesktopSettingsEntryMarksSettingsAsTheCurrentSection pins; its
		// section links are the three page destinations.
		for _, section := range []string{"today", "calendar", "insights"} {
			link := htmlElementByAttr(desktop, "data-nav-link", section)
			if link == nil {
				t.Fatalf("%s: expected the desktop %s section link to render", current.path, section)
			}
			assertNavMarking(t, current.path, "desktop "+section+" link", link, "nav-link-active", section == current.section)
		}

		for _, section := range []string{"today", "calendar", "insights", "settings"} {
			link := htmlElementByAttr(tabbar, "data-nav-link", section)
			if link == nil {
				t.Fatalf("%s: expected the tab bar %s link to render", current.path, section)
			}
			assertNavMarking(t, current.path, "tab bar "+section+" link", link, "mobile-tabbar-link-active", section == current.section)
		}
	}
}

// TestMobileHeaderCarriesNoMenu pins the phone header to logo and theme: the
// «Menu» button and its account panel are gone, the bottom tab bar is the one
// route to every section (settings included, where sign-out lives), and the
// desktop navigation keeps its three section links.
func TestMobileHeaderCarriesNoMenu(t *testing.T) {
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "mobile-single-nav@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")

	sections := []string{"today", "calendar", "insights", "settings"}
	// The gear is a header tool, not a section link, so the desktop section
	// hooks stop at the three page destinations.
	desktopSections := []string{"today", "calendar", "insights"}

	for _, path := range []string{"/dashboard", "/calendar", "/stats", "/settings"} {
		document := mustParseHTMLDocument(t, fetchPageBody(t, app, path, authCookie))

		for _, gone := range []string{"data-mobile-menu", "data-mobile-menu-toggle", "data-nav-account-actions"} {
			if htmlFindElement(document, func(node *html.Node) bool {
				return node.Type == html.ElementNode && htmlHasAttr(node, gone)
			}) != nil {
				t.Errorf("%s: the header must no longer render [%s]", path, gone)
			}
		}
		if htmlElementByID(document, "mobile-menu") != nil {
			t.Errorf("%s: the header must no longer render #mobile-menu", path)
		}

		tabbar := htmlElementByTagAndClass(document, "nav", "mobile-tabbar")
		if tabbar == nil {
			t.Fatalf("%s: expected the bottom tab bar to stay in place", path)
		}
		if got := navSectionHooks(tabbar); !slices.Equal(got, sections) {
			t.Errorf("%s: the bottom tab bar must remain the mobile route to every section, got %v", path, got)
		}

		desktop := desktopPrimaryNavigation(document)
		if desktop == nil {
			t.Fatalf("%s: expected the desktop primary navigation to render", path)
		}
		if got := navSectionHooks(desktop); !slices.Equal(got, desktopSections) {
			t.Errorf("%s: desktop navigation must keep every section link, got %v", path, got)
		}
	}
}

func mustRenderDashboard(t *testing.T, app *fiber.App, authCookie string, languageCookie string) string {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Accept-Language", "en")
	if strings.TrimSpace(languageCookie) == "" {
		request.Header.Set("Cookie", authCookie)
	} else {
		request.Header.Set("Cookie", authCookie+"; ovumcy_lang="+languageCookie)
	}
	sendRequestTimezoneForTest(request, testRequestTimezone)

	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("dashboard request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", response.StatusCode)
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read dashboard body: %v", err)
	}
	return string(body)
}
