package api

import (
	"bytes"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/ovumcy/ovumcy-web/internal/templates"
	"golang.org/x/net/html"
)

// withTemplateDefaultsForTest drives withTemplateDefaults inside a real Fiber
// request context (needed for csrfToken and Locals) using a handler with a live
// i18n manager, and returns the augmented data map.
func withTemplateDefaultsForTest(t *testing.T, requestPath string, seed fiber.Map) fiber.Map {
	t.Helper()

	manager, err := i18n.NewManager("en")
	if err != nil {
		t.Fatalf("new i18n manager: %v", err)
	}
	handler := &Handler{i18n: manager, assetVersion: "testver"}

	var result fiber.Map
	app := fiber.New()
	app.Get("/*", func(c fiber.Ctx) error {
		result = handler.withTemplateDefaults(c, seed)
		return c.SendStatus(http.StatusOK)
	})
	request := httptest.NewRequest(http.MethodGet, requestPath, nil)
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("withTemplateDefaults request failed: %v", err)
	}
	_ = response.Body.Close()
	return result
}

// TestWithTemplateDefaultsPreservesSeededValues pins the "keep caller-provided
// value, else inject default" branches in withTemplateDefaults (survivors: the
// Messages / Lang / CurrentPath existence guards and the NoData fallback). A
// pre-seeded Messages/Lang/CurrentPath must survive untouched, while omitted
// keys are filled — a negated guard would clobber caller data or skip the
// default.
func TestWithTemplateDefaultsPreservesSeededValues(t *testing.T) {
	t.Parallel()

	seededMessages := map[string]string{"custom.key": "kept"}
	data := withTemplateDefaultsForTest(t, "/dashboard?tab=x", fiber.Map{
		"Messages":    seededMessages,
		"Lang":        "fr",
		"CurrentPath": "/explicit/path",
	})

	if got, _ := data["Messages"].(map[string]string); got == nil || got["custom.key"] != "kept" {
		t.Fatalf("expected seeded Messages preserved, got %v", data["Messages"])
	}
	if data["Lang"] != "fr" {
		t.Fatalf("expected seeded Lang preserved, got %v", data["Lang"])
	}
	if data["CurrentPath"] != "/explicit/path" {
		t.Fatalf("expected seeded CurrentPath preserved, got %v", data["CurrentPath"])
	}
}

// TestWithTemplateDefaultsFillsMissingDefaults pins the default-injection side
// of the same guards: with an empty seed the language falls back to the i18n
// default, the request path is captured, the asset version is threaded, and
// NoDataLabel falls back to "-" when the translation is absent (survivor: the
// `noData == "common.not_available"` fallback).
func TestWithTemplateDefaultsFillsMissingDefaults(t *testing.T) {
	t.Parallel()

	data := withTemplateDefaultsForTest(t, "/calendar?month=2026-02", fiber.Map{})

	if data["Lang"] != "en" {
		t.Fatalf("expected default language en, got %v", data["Lang"])
	}
	if data["CurrentPath"] != "/calendar?month=2026-02" {
		t.Fatalf("expected request path captured with its allowlisted query, got %v", data["CurrentPath"])
	}
	if data["AssetVersion"] != "testver" {
		t.Fatalf("expected asset version threaded, got %v", data["AssetVersion"])
	}
	if data["NoDataLabel"] != "-" {
		t.Fatalf("expected NoDataLabel to fall back to '-', got %v", data["NoDataLabel"])
	}
}

// TestWithTemplateDefaultsTruncatesANonAllowlistedQuery pins, at the seam that
// actually feeds the templates, that a parameter no page reads does not reach
// CurrentPath. `window` is such a parameter: nothing calls c.Query("window"), so
// /stats renders identically without it, and the address the layout echoes into
// every page must not carry it.
func TestWithTemplateDefaultsTruncatesANonAllowlistedQuery(t *testing.T) {
	t.Parallel()

	data := withTemplateDefaultsForTest(t, "/stats?window=90", fiber.Map{})

	if data["CurrentPath"] != "/stats" {
		t.Fatalf("expected the non-allowlisted query truncated to /stats, got %v", data["CurrentPath"])
	}
}

// TestWithTemplateDefaultsNoDataFallbackWhenUntranslated isolates the
// NoDataLabel fallback conditional (`noData == "common.not_available"`): when
// the active message set has no translation for that key, translateMessage
// returns the key itself and the helper must substitute "-". Seeding a message
// map without the key makes the two sides of the guard produce different output
// (the raw key vs "-"), so the mutant is killed rather than masked by the real
// bundle where the translation already equals "-".
func TestWithTemplateDefaultsNoDataFallbackWhenUntranslated(t *testing.T) {
	t.Parallel()

	data := withTemplateDefaultsForTest(t, "/dashboard", fiber.Map{
		"Messages": map[string]string{"unrelated.key": "value"},
	})
	if data["NoDataLabel"] != "-" {
		t.Fatalf("expected NoDataLabel '-' when translation missing, got %v", data["NoDataLabel"])
	}
}

// TestIsActiveTemplateRoute pins the nav active-state predicate used to
// highlight the current section. The rows cover the empty-path root special
// case, the "/" root prefix handling, and the exact / query / subpath matches
// for a non-root route, plus a sibling route that must NOT be considered a
// prefix match. Each surviving conditional in isActiveTemplateRoute flips one
// of these active/inactive decisions.
func TestIsActiveTemplateRoute(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		currentPath string
		route       string
		want        bool
	}{
		{"empty path matches root route", "", "/", true},
		{"empty path does not match non-root", "", "/settings", false},
		{"root route matches bare slash", "/", "/", true},
		{"root route matches slash with query", "/?tab=x", "/", true},
		{"root route not active on subpage", "/settings", "/", false},
		{"exact non-root match", "/settings", "/settings", true},
		{"non-root match with query", "/settings?tab=account", "/settings", true},
		{"non-root match on subpath", "/settings/profile", "/settings", true},
		{"sibling route is not a prefix match", "/settings-extra", "/settings", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isActiveTemplateRoute(tc.currentPath, tc.route); got != tc.want {
				t.Fatalf("isActiveTemplateRoute(%q, %q) = %v, want %v", tc.currentPath, tc.route, got, tc.want)
			}
		})
	}
}

// TestTemplateUserIdentityHelpers pins the nil-user guards and trimming in the
// display-name helpers (survivors: the `user == nil` conditionals): a nil user
// yields the empty identity / false, a blank-name user has no display name, and
// a real name is trimmed and reported present.
func TestTemplateUserIdentityHelpers(t *testing.T) {
	t.Parallel()

	if got := templateUserIdentity(nil); got != "" {
		t.Fatalf("templateUserIdentity(nil) = %q, want empty", got)
	}
	if templateHasDisplayName(nil) {
		t.Fatal("templateHasDisplayName(nil) = true, want false")
	}
	if got := templateUserIdentity(&models.User{DisplayName: "  Sam  "}); got != "Sam" {
		t.Fatalf("templateUserIdentity(trimmed) = %q, want \"Sam\"", got)
	}
	if templateHasDisplayName(&models.User{DisplayName: "   "}) {
		t.Fatal("templateHasDisplayName(blank) = true, want false")
	}
	if !templateHasDisplayName(&models.User{DisplayName: "Sam"}) {
		t.Fatal("templateHasDisplayName(name) = false, want true")
	}
}

// TestTemplateDictPairing pins templateDict: an even argument list builds the
// map and an odd list errors (survivor: the `len(values)%2 != 0` guard and the
// `index += 2` step). A wrong step would drop or mispair keys.
func TestTemplateDictPairing(t *testing.T) {
	t.Parallel()

	dict, err := templateDict("a", 1, "b", 2, "c", 3)
	if err != nil {
		t.Fatalf("templateDict even args errored: %v", err)
	}
	if len(dict) != 3 || dict["a"] != 1 || dict["b"] != 2 || dict["c"] != 3 {
		t.Fatalf("templateDict pairing wrong: %#v", dict)
	}

	if _, err := templateDict("a", 1, "b"); err == nil {
		t.Fatal("templateDict odd args = nil error, want error")
	}
}

// TestFormatTemplateFloat pins the one-decimal formatter used for BBT-style
// values. Integers and values that round to an integer render with no decimal
// (%.0f); fractional values keep one decimal (%.1f). The rows are chosen so the
// surviving arithmetic mutants change the output: a value*10 vs value/10 swap
// or a dropped rounding step moves 36.44 off "36.4", and the near-integer
// conditional decides whether 36.96 collapses to "37".
func TestFormatTemplateFloat(t *testing.T) {
	t.Parallel()

	cases := []struct {
		value float64
		want  string
	}{
		{37, "37"},
		{0, "0"},
		{36.5, "36.5"},
		{36.44, "36.4"},  // rounds down to one decimal, stays fractional
		{36.96, "37"},    // rounds up across the integer boundary -> no decimal
		{36.04, "36"},    // rounds down to the integer -> no decimal
		{-36.5, "-36.5"}, // negative fractional keeps one decimal
	}

	for _, tc := range cases {
		if got := formatTemplateFloat(tc.value); got != tc.want {
			t.Fatalf("formatTemplateFloat(%v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

// TestHasTemplateCycleFactor pins the template `hasCycleFactor` helper that
// decides whether a cycle-factor checkbox renders `checked`
// (components/symptom_options.html). A selected factor must report present and
// an unselected/false one absent — this kills the `len(selected) == 0`
// negation, which would report every factor absent for any non-empty selection
// and leave saved factors unchecked on the settings form.
func TestHasTemplateCycleFactor(t *testing.T) {
	t.Parallel()

	selected := map[string]bool{"pms": true, "cramps": false}

	if !hasTemplateCycleFactor(selected, "pms") {
		t.Fatal("a selected cycle factor must report present")
	}
	if hasTemplateCycleFactor(selected, "cramps") {
		t.Fatal("an explicitly false cycle factor must report absent")
	}
	if hasTemplateCycleFactor(selected, "missing") {
		t.Fatal("a factor absent from the selection must report absent")
	}
	if hasTemplateCycleFactor(nil, "pms") {
		t.Fatal("a nil selection must report absent")
	}
	if hasTemplateCycleFactor(map[string]bool{}, "pms") {
		t.Fatal("an empty selection must report absent")
	}
}

// TestBaseLayoutVersionsStaticAssets pins the cache-busting contract: every
// versioned static asset URL in the base layout carries the ?v=<build revision>
// exposed through the shared page data (Handler.assetVersion → AssetVersion in
// withTemplateDefaults). Structural attribute assertion only — the token value
// comes from SetAssetVersion so a release changes it and busts stale bundles.
// Paired with the /static Cache-Control max-age asserted in cmd/ovumcy.
func TestBaseLayoutVersionsStaticAssets(t *testing.T) {
	t.Parallel()

	const version = "testrev1"
	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{assetVersion: version})

	request := httptest.NewRequest(http.MethodGet, "/login", nil)
	request.Header.Set("Accept-Language", "en")
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	rendered := mustReadBodyString(t, response.Body)
	assertBodyContainsAll(t, rendered,
		bodyStringMatch{fragment: "/static/js/app.js?v=" + version, message: "expected app.js bundle to carry the build-revision cache-buster"},
		bodyStringMatch{fragment: "/static/css/tailwind.css?v=" + version, message: "expected tailwind.css to carry the build-revision cache-buster"},
		bodyStringMatch{fragment: "/static/js/htmx.min.js?v=" + version, message: "expected htmx bundle to carry the build-revision cache-buster"},
		bodyStringMatch{fragment: "/static/js/theme-bootstrap.js?v=" + version, message: "expected theme-bootstrap to carry the build-revision cache-buster"},
	)
	assertBodyNotContainsAll(t, rendered,
		bodyStringMatch{fragment: "app.js?v=20260612", message: "did not expect a hardcoded legacy asset version"},
	)
}

// TestChartScriptLoadsOnlyOnStats pins chart-lite.js to the one page that
// renders data-chart: every other page skips downloading and parsing it.
func TestChartScriptLoadsOnlyOnStats(t *testing.T) {
	t.Parallel()

	const version = "testrev1"
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{assetVersion: version})
	user := createOnboardingTestUser(t, database, "chart-script@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	chartScript := `<script defer src="/static/js/chart-lite.js?v=` + version + `"></script>`

	for _, page := range []struct {
		path   string
		cookie string
		want   bool
	}{
		{path: "/stats", cookie: authCookie, want: true},
		{path: "/dashboard", cookie: authCookie, want: false},
		{path: "/login", want: false},
	} {
		request := httptest.NewRequest(http.MethodGet, page.path, nil)
		request.Header.Set("Accept-Language", "en")
		if page.cookie != "" {
			request.Header.Set("Cookie", page.cookie)
		}
		response := mustAppResponse(t, app, request)
		assertStatusCode(t, response, http.StatusOK)
		rendered := mustReadBodyString(t, response.Body)
		if got := strings.Contains(rendered, chartScript); got != page.want {
			t.Fatalf("%s: chart-lite script present=%v, want %v", page.path, got, page.want)
		}
		if !page.want && strings.Contains(rendered, "chart-lite.js") {
			t.Fatalf("%s: did not expect any chart-lite.js reference", page.path)
		}
	}
}

// TestCycleSlidersSpeakTheirValueInWords pins the day-count sliders' screen
// reader contract: the visible readout is abbreviated ("28 d"), so each slider
// carries a full pluralised aria-valuetext, and the onboarding sliders point at
// their helper text. The data-day-count-* patterns feed the script's update.
func TestCycleSlidersSpeakTheirValueInWords(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	newcomer := createOnboardingTestUser(t, database, "slider-onboarding@example.com", "StrongPass1", false)
	owner := createOnboardingTestUser(t, database, "slider-settings@example.com", "StrongPass1", true)

	for _, page := range []struct {
		path      string
		email     string
		fragments []string
	}{
		{path: "/onboarding", email: newcomer.Email, fragments: []string{
			`aria-describedby="cycle-length-hint"`, `id="cycle-length-hint"`,
			`aria-describedby="period-length-hint"`, `id="period-length-hint"`,
		}},
		{path: "/settings", email: owner.Email},
	} {
		request := httptest.NewRequest(http.MethodGet, page.path, nil)
		request.Header.Set("Accept-Language", "en")
		request.Header.Set("Cookie", loginAndExtractAuthCookie(t, app, page.email, "StrongPass1"))
		response := mustAppResponse(t, app, request)
		assertStatusCode(t, response, http.StatusOK)
		rendered := mustReadBodyString(t, response.Body)
		for _, fragment := range append(page.fragments,
			`aria-valuetext="28 days"`, `aria-valuetext="5 days"`,
			`data-day-count-one="%d day"`, `data-day-count-other="%d days"`,
		) {
			if !strings.Contains(rendered, fragment) {
				t.Fatalf("%s: expected %s", page.path, fragment)
			}
		}
	}
}

// TestBaseLayoutAppliesThemeBeforeStylesheet pins the no-flash contract the
// client-side theme rests on. The bootstrap script resolves the stored
// preference onto html[data-theme]; the first paint is blocked by the
// stylesheet in <head>, so as long as the script is render-blocking *and*
// precedes that stylesheet, the very first frame is already themed. Move the
// script after the link, or add defer/async to it, and a cold start with a
// saved dark theme flashes the light default. Browser proof of the same
// invariant, measured against the recorded first paint:
// e2e/theme-dark-mode.spec.ts.
func TestBaseLayoutAppliesThemeBeforeStylesheet(t *testing.T) {
	t.Parallel()

	app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{assetVersion: "testrev1"})

	request := httptest.NewRequest(http.MethodGet, "/login", nil)
	request.Header.Set("Accept-Language", "en")
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)

	document := mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
	head := htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "head"
	})
	if head == nil {
		t.Fatal("expected a head element in the base layout")
	}

	ordered := htmlFindElements(head, func(node *html.Node) bool {
		if node.Type != html.ElementNode {
			return false
		}
		if node.Data == "script" {
			return strings.Contains(htmlAttr(node, "src"), "/static/js/theme-bootstrap.js")
		}
		return node.Data == "link" && strings.Contains(htmlAttr(node, "href"), "/static/css/tailwind.css")
	})
	if len(ordered) != 2 {
		t.Fatalf("expected exactly the theme bootstrap script and the stylesheet in head, got %d elements", len(ordered))
	}
	if ordered[0].Data != "script" {
		t.Fatal("expected the theme bootstrap script to precede the stylesheet in head")
	}
	if htmlHasAttr(ordered[0], "defer") || htmlHasAttr(ordered[0], "async") {
		t.Fatal("expected the theme bootstrap script to stay render-blocking (no defer/async)")
	}
}

// TestSetAssetVersionDelegatesToNormalizeAssetVersion pins the one thing the
// exported setter owes beyond storing a string: the composition root hands it a
// raw build revision, and what reaches the asset URL is normalizeAssetVersion's
// verdict on it. What that verdict is — the allow-list, the 16-rune cap, the
// fallback to the static default — belongs to
// TestNormalizeAssetVersionCharacterClasses below; restating its rows here made
// two tables that had to move together on every change to the allow-list, while
// the delegation itself was the only row this test uniquely earned.
func TestSetAssetVersionDelegatesToNormalizeAssetVersion(t *testing.T) {
	t.Parallel()

	// A revision that normalization must visibly change, so storing the raw
	// input cannot pass for delegation.
	const revision = "  0123456789abcdef0123-dirty  "

	handler := &Handler{}
	handler.SetAssetVersion(revision)
	if handler.assetVersion == revision {
		t.Fatalf("SetAssetVersion stored the raw revision %q", revision)
	}
	if want := normalizeAssetVersion(revision); handler.assetVersion != want {
		t.Fatalf("SetAssetVersion(%q) => %q, want normalizeAssetVersion's %q", revision, handler.assetVersion, want)
	}
}

// TestNormalizeAssetVersionCharacterClasses pins the exact allow-list applied
// to a raw build revision character by character. Each row isolates one
// boundary of the switch in normalizeAssetVersion: a char just outside a range
// ('/' below '0', ':' above '9', '@'/'[' around A-Z, backtick/'{' around a-z)
// is dropped, a char on a boundary ('0','9','a','z','A','Z') and the three
// literal separators ('-','.','_') are kept, and the 16-rune cap truncates.
// These are the mutation survivors on the composite case expression: a shifted
// range boundary or a negated separator equality changes which characters
// survive into the token.
func TestNormalizeAssetVersionCharacterClasses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		revision string
		want     string
	}{
		{name: "lowercase boundaries kept", revision: "az", want: "az"},
		{name: "uppercase boundaries kept", revision: "AZ", want: "AZ"},
		{name: "digit boundaries kept", revision: "09", want: "09"},
		{name: "dash dot underscore kept", revision: "-._", want: "-._"},
		{name: "slash below zero dropped", revision: "a/b", want: "ab"},
		{name: "colon above nine dropped", revision: "a:b", want: "ab"},
		{name: "at below uppercase A dropped", revision: "A@B", want: "AB"},
		{name: "bracket above uppercase Z dropped", revision: "A[B", want: "AB"},
		{name: "backtick below lowercase a dropped", revision: "a`b", want: "ab"},
		{name: "brace above lowercase z dropped", revision: "a{b", want: "ab"},
		{name: "sixteen valid chars kept whole", revision: "0123456789abcdef", want: "0123456789abcdef"},
		{name: "seventeenth char truncated", revision: "0123456789abcdefX", want: "0123456789abcdef"},
		{name: "invalid chars do not count toward cap", revision: "////0123456789abcdef", want: "0123456789abcdef"},
		{name: "surrounding space trimmed", revision: "  fe9c1a  ", want: "fe9c1a"},
		{name: "empty falls back to default", revision: "", want: defaultAssetVersion},
		{name: "all-invalid falls back to default", revision: "///", want: defaultAssetVersion},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := normalizeAssetVersion(tt.revision); got != tt.want {
				t.Fatalf("normalizeAssetVersion(%q) = %q, want %q", tt.revision, got, tt.want)
			}
		})
	}
}

// TestParsePartialTemplatesIncludesBaseHelpers pins the whole parse list
// parsePartialTemplates hands each partial: the partial itself, the shared
// components (nav_user_identity_chip, which the current_user_identity_oob
// partial delegates to, is declared in components/nav.html), and base.html.
//
// "base" is the only define base.html declares, so it is also the only lookup
// that can tell whether base.html is still in the list — asserting the chip
// alone leaves the test green with base.html dropped, because the chip resolves
// out of components/*.html on its own.
func TestParsePartialTemplatesIncludesBaseHelpers(t *testing.T) {
	t.Parallel()

	partials, err := parsePartialTemplates(newTemplateFuncMap(), []string{"current_user_identity_oob.html"})
	if err != nil {
		t.Fatalf("parse partial templates: %v", err)
	}

	parsed, ok := partials["current_user_identity_oob"]
	if !ok {
		t.Fatal("expected current_user_identity_oob partial to be parsed")
	}
	for _, source := range []struct {
		define string
		from   string
	}{
		{define: "current_user_identity_oob", from: "the partial itself"},
		{define: "nav_user_identity_chip", from: "components/nav.html"},
		{define: "base", from: "base.html"},
	} {
		if parsed.Lookup(source.define) == nil {
			t.Fatalf("expected the parsed partial set to include the %q define from %s", source.define, source.from)
		}
	}
}

func fetchInstanceNoticePage(t *testing.T, path string, mutate func(*http.Request)) *html.Node {
	t.Helper()
	return fetchInstanceNoticePageWith(t, onboardingTestAppOptions{}, path, mutate)
}

func fetchInstanceNoticePageWith(t *testing.T, options onboardingTestAppOptions, path string, mutate func(*http.Request)) *html.Node {
	t.Helper()
	app, _ := newOnboardingTestAppWithOptions(t, options)
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Accept-Language", "en")
	if mutate != nil {
		mutate(request)
	}
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	return mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
}

func instanceNoticeVariants(document *html.Node, variant string) []*html.Node {
	return htmlFindElements(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlAttr(node, "data-instance-notice") == variant
	})
}

// TestInstanceDataNoticeRendersOnSignInRegistrationAndPrivacy pins that the one
// shared "where your data lives" component is on all three pages: the one-line
// form on sign-in (naming the host the request arrived on, linking to the
// panel) and the full panel on registration and on the privacy page the panel's
// link points at. Structural hooks only; the panel's bullet count is the
// component's own fixed list.
func TestInstanceDataNoticeRendersOnSignInRegistrationAndPrivacy(t *testing.T) {
	t.Parallel()

	login := fetchInstanceNoticePage(t, "/login", func(r *http.Request) { r.Host = "diary.example.test" })
	lines := instanceNoticeVariants(login, "line")
	if len(lines) != 1 {
		t.Fatalf("expected one instance notice line on sign-in, got %d", len(lines))
	}
	if len(instanceNoticeVariants(login, "panel")) != 0 {
		t.Fatal("did not expect the full panel on sign-in")
	}
	text := htmlFindElement(lines[0], func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-instance-notice-text")
	})
	if text == nil || !strings.Contains(htmlNodeText(text), "diary.example.test") {
		t.Fatalf("expected the sign-in line to name the request host, got %v", text)
	}
	link := htmlFindElement(lines[0], func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-instance-notice-link")
	})
	if link == nil || htmlAttr(link, "href") != "/privacy#instance-data-notice" {
		t.Fatalf("expected the sign-in line to link to the privacy page panel, got %v", link)
	}

	for _, path := range []string{"/register", "/privacy"} {
		document := fetchInstanceNoticePage(t, path, nil)
		panels := instanceNoticeVariants(document, "panel")
		if len(panels) != 1 {
			t.Fatalf("%s: expected one instance notice panel, got %d", path, len(panels))
		}
		if htmlAttr(panels[0], "id") != "instance-data-notice" {
			t.Fatalf("%s: expected the panel to carry the anchor the sign-in link targets", path)
		}
		items := htmlFindElements(panels[0], func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.Data == "li"
		})
		if len(items) != 5 {
			t.Fatalf("%s: expected five statements in the panel, got %d", path, len(items))
		}
		if len(instanceNoticeVariants(document, "line")) != 0 {
			t.Fatalf("%s: did not expect the sign-in line", path)
		}
	}
}

// TestInstanceDataNoticeEscapesAHostileHostAndIgnoresAnUntrustedForwardedHost
// feeds the pre-auth page a Host that carries markup and an X-Forwarded-Host the
// test app does not trust. The host must reach the page as text, never as an
// element, and the forwarded value must not replace the real one.
func TestInstanceDataNoticeEscapesAHostileHostAndIgnoresAnUntrustedForwardedHost(t *testing.T) {
	t.Parallel()

	// Go's HTTP client refuses a Host holding < > or ", so the hostile value is
	// the markup-significant text the client does let through: character
	// references and quotes. Unescaped, the parser would decode "&lt;b&gt;" to
	// a literal "<b>" and the rendered text would differ from what was sent.
	const hostile = `x&lt;script&gt;&amp;'.example`
	baseline := fetchInstanceNoticePage(t, "/login", nil)
	document := fetchInstanceNoticePage(t, "/login", func(r *http.Request) {
		r.Host = hostile
		r.Header.Set("X-Forwarded-Host", "forwarded.example.test")
	})

	scripts := func(root *html.Node) int {
		return len(htmlFindElements(root, func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.Data == "script"
		}))
	}
	if got, want := scripts(document), scripts(baseline); got != want {
		t.Fatalf("a hostile Host added %d script element(s) to the sign-in page", got-want)
	}
	lines := instanceNoticeVariants(document, "line")
	if len(lines) != 1 {
		t.Fatalf("expected one instance notice line, got %d", len(lines))
	}
	rendered := htmlNodeText(lines[0])
	if !strings.Contains(rendered, hostile) {
		t.Fatalf("expected the hostile host to be shown verbatim as text, got %q", rendered)
	}
	if strings.Contains(rendered, "forwarded.example.test") {
		t.Fatalf("an untrusted X-Forwarded-Host must not be shown, got %q", rendered)
	}
	if children := htmlFindElements(lines[0], func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data != "p" && node.Data != "span" && node.Data != "a"
	}); len(children) != 0 {
		t.Fatalf("the notice line grew an unexpected element: %s", children[0].Data)
	}
}

// TestInstanceDataNoticeShowsTheForwardedHostFromATrustedProxy is the other
// half of the untrusted case above: behind a proxy the server trusts, the host
// the visitor typed arrives in X-Forwarded-Host, and the sign-in line must name
// that host rather than the upstream address the proxy dialled. A proxy chain
// appends to the header, and only the first, client-facing entry may show; a
// hostile value from a proxy that forwards the header unchanged reaches the
// page as text. The trust is configured through the shared test app, the way
// cmd/ovumcy/server.go configures an operator's proxy list.
func TestInstanceDataNoticeShowsTheForwardedHostFromATrustedProxy(t *testing.T) {
	t.Parallel()

	const hostile = `x&lt;script&gt;&amp;'.example`
	trusted := onboardingTestAppOptions{trustedProxies: []string{"0.0.0.0/0", "::/0"}}
	baseline := fetchInstanceNoticePageWith(t, trusted, "/login", nil)
	scripts := func(root *html.Node) int {
		return len(htmlFindElements(root, func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.Data == "script"
		}))
	}

	for _, tc := range []struct {
		name, forwarded, want string
		absent                []string
	}{
		{name: "single", forwarded: "diary.example.test", want: "diary.example.test", absent: []string{"upstream.internal"}},
		{name: "chain", forwarded: "diary.example.test, inner.proxy.internal", want: "diary.example.test", absent: []string{"upstream.internal", "inner.proxy.internal"}},
		{name: "hostile", forwarded: hostile, want: hostile, absent: []string{"upstream.internal"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			document := fetchInstanceNoticePageWith(t, trusted, "/login", func(r *http.Request) {
				r.Host = "upstream.internal"
				r.Header.Set("X-Forwarded-Host", tc.forwarded)
			})
			if got, want := scripts(document), scripts(baseline); got != want {
				t.Fatalf("the forwarded host added %d script element(s) to the sign-in page", got-want)
			}
			lines := instanceNoticeVariants(document, "line")
			if len(lines) != 1 {
				t.Fatalf("expected one instance notice line, got %d", len(lines))
			}
			rendered := htmlNodeText(lines[0])
			if !strings.Contains(rendered, tc.want) {
				t.Fatalf("expected %q on the sign-in line, got %q", tc.want, rendered)
			}
			for _, absent := range tc.absent {
				if strings.Contains(rendered, absent) {
					t.Fatalf("the sign-in line named %q behind a trusted proxy: %q", absent, rendered)
				}
			}
		})
	}
}

// TestInstanceDataNoticeAddsNothingThatFetches pins the component as purely
// informational: no element in it can issue a request (script, image, frame,
// form, stylesheet) and its only link stays on this site.
func TestInstanceDataNoticeAddsNothingThatFetches(t *testing.T) {
	t.Parallel()

	closed := onboardingTestAppOptions{registrationMode: services.RegistrationModeClosed}
	for _, page := range []struct {
		path, variant string
		fetch         func() *html.Node
	}{
		{"/login", "line", func() *html.Node { return fetchInstanceNoticePage(t, "/login", nil) }},
		{"/register (closed)", "line", func() *html.Node { return fetchInstanceNoticePageWith(t, closed, "/register", nil) }},
		{"/register", "panel", func() *html.Node { return fetchInstanceNoticePage(t, "/register", nil) }},
		{"/privacy", "panel", func() *html.Node { return fetchInstanceNoticePage(t, "/privacy", nil) }},
		{"/settings", "settings", func() *html.Node { return fetchSettingsInstanceNoticePage(t, nil) }},
	} {
		document := page.fetch()
		roots := instanceNoticeVariants(document, page.variant)
		if len(roots) != 1 {
			t.Fatalf("%s: expected one notice, got %d", page.path, len(roots))
		}
		fetching := htmlFindElements(roots[0], func(node *html.Node) bool {
			if node.Type != html.ElementNode {
				return false
			}
			switch node.Data {
			case "script", "img", "iframe", "form", "link", "object", "embed", "video", "audio", "source":
				return true
			}
			return false
		})
		if len(fetching) != 0 {
			t.Fatalf("%s: the notice contains a <%s> element", page.path, fetching[0].Data)
		}
		for _, anchor := range htmlFindElements(roots[0], func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.Data == "a"
		}) {
			if href := htmlAttr(anchor, "href"); !strings.HasPrefix(href, "/") || strings.HasPrefix(href, "//") {
				t.Fatalf("%s: the notice links off-site: %q", page.path, href)
			}
		}
	}
}

// TestInstanceDataNoticeLineNamesTheHostInEveryLocale pins the one placeholder
// the sign-in line's string carries: a locale that drops it or adds a second
// verb would print a Go format error on the public sign-in page.
func TestInstanceDataNoticeLineNamesTheHostInEveryLocale(t *testing.T) {
	t.Parallel()

	const host = "diary.example.test"
	for _, language := range []string{"en", "de", "es", "fr", "it", "ru"} {
		document := fetchInstanceNoticePage(t, "/login", func(r *http.Request) {
			r.Host = host
			r.Header.Set("Accept-Language", language)
		})
		lines := instanceNoticeVariants(document, "line")
		if len(lines) != 1 {
			t.Fatalf("%s: expected one instance notice line, got %d", language, len(lines))
		}
		rendered := htmlNodeText(lines[0])
		if !strings.Contains(rendered, host) {
			t.Fatalf("%s: expected the line to name the host, got %q", language, rendered)
		}
		if strings.Contains(rendered, "%!") || strings.Contains(rendered, "%s") {
			t.Fatalf("%s: the line carries a format artefact: %q", language, rendered)
		}
	}
}

func registerPageTitle(document *html.Node) *html.Node {
	return htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "h1"
	})
}

// TestClosedRegistrationSaysSoAndNamesTheHost pins the closed /register page:
// its heading states that registration is closed instead of inviting the
// visitor to create an account, and it carries the same one-line notice as the
// sign-in screen, naming the host and linking to the full panel. The open page
// keeps its heading and the panel, and gains no line.
func TestClosedRegistrationSaysSoAndNamesTheHost(t *testing.T) {
	t.Parallel()

	closed := onboardingTestAppOptions{registrationMode: services.RegistrationModeClosed}
	document := fetchInstanceNoticePageWith(t, closed, "/register", func(r *http.Request) { r.Host = "diary.example.test" })
	title := registerPageTitle(document)
	if title == nil || htmlAttr(title, "data-title-key") != "auth.registration_closed" {
		t.Fatalf("expected the closed register page heading to carry auth.registration_closed, got %v", title)
	}
	if got := strings.TrimSpace(htmlNodeText(title)); got != "Registration is closed" {
		t.Fatalf("expected the closed heading copy, got %q", got)
	}
	lines := instanceNoticeVariants(document, "line")
	if len(lines) != 1 {
		t.Fatalf("expected one instance notice line on closed registration, got %d", len(lines))
	}
	if !strings.Contains(htmlNodeText(lines[0]), "diary.example.test") {
		t.Fatalf("expected the closed-registration line to name the host, got %q", htmlNodeText(lines[0]))
	}
	link := htmlFindElement(lines[0], func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-instance-notice-link")
	})
	if link == nil || htmlAttr(link, "href") != "/privacy#instance-data-notice" {
		t.Fatalf("expected the closed-registration line to link to the privacy page panel, got %v", link)
	}
	if len(instanceNoticeVariants(document, "panel")) != 0 {
		t.Fatal("did not expect the panel on closed registration")
	}

	open := fetchInstanceNoticePage(t, "/register", nil)
	if title := registerPageTitle(open); title == nil || htmlAttr(title, "data-title-key") != "auth.create_account" {
		t.Fatalf("expected the open register page to keep auth.create_account, got %v", title)
	}
	if len(instanceNoticeVariants(open, "line")) != 0 {
		t.Fatal("did not expect the sign-in line on open registration")
	}
}

// TestClosedRegistrationTitleAndLineRenderInEveryLocale keeps the closed page's
// heading a translated sentence (never the raw key) and its line free of a Go
// format artefact in every language.
func TestClosedRegistrationTitleAndLineRenderInEveryLocale(t *testing.T) {
	t.Parallel()

	const host = "diary.example.test"
	closed := onboardingTestAppOptions{registrationMode: services.RegistrationModeClosed}
	for _, language := range []string{"en", "de", "es", "fr", "it", "ru"} {
		document := fetchInstanceNoticePageWith(t, closed, "/register", func(r *http.Request) {
			r.Host = host
			r.Header.Set("Accept-Language", language)
		})
		title := registerPageTitle(document)
		if title == nil {
			t.Fatalf("%s: expected a heading on closed registration", language)
		}
		if got := strings.TrimSpace(htmlNodeText(title)); got == "" || got == "auth.registration_closed" {
			t.Fatalf("%s: the closed heading is untranslated: %q", language, got)
		}
		lines := instanceNoticeVariants(document, "line")
		if len(lines) != 1 {
			t.Fatalf("%s: expected one instance notice line, got %d", language, len(lines))
		}
		rendered := htmlNodeText(lines[0])
		if !strings.Contains(rendered, host) || strings.Contains(rendered, "%!") || strings.Contains(rendered, "%s") {
			t.Fatalf("%s: the closed-registration line does not name the host cleanly: %q", language, rendered)
		}
	}
}

// fetchSettingsInstanceNoticePage signs a fresh owner in and returns the
// settings page as parsed HTML; mutate may set the Host or forwarded headers.
func fetchSettingsInstanceNoticePage(t *testing.T, mutate func(*http.Request)) *html.Node {
	t.Helper()
	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "instance-notice-settings@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	request := httptest.NewRequest(http.MethodGet, "/settings", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", authCookie)
	if mutate != nil {
		mutate(request)
	}
	response := mustAppResponse(t, app, request)
	assertStatusCode(t, response, http.StatusOK)
	return mustParseHTMLDocument(t, mustReadBodyString(t, response.Body))
}

func instanceNoticeText(t *testing.T, root *html.Node) string {
	t.Helper()
	text := htmlFindElement(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-instance-notice-text")
	})
	if text == nil {
		t.Fatal("expected the notice to carry its data-instance-notice-text sentence")
	}
	return strings.TrimSpace(htmlNodeText(text))
}

// TestInstanceDataNoticePanelNamesTheHost pins the panel's opening sentence on
// registration and privacy: it names the host the request arrived on, in place
// of the host-less "this instance's server".
func TestInstanceDataNoticePanelNamesTheHost(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"/register", "/privacy"} {
		document := fetchInstanceNoticePage(t, path, func(r *http.Request) { r.Host = "diary.example.test" })
		panels := instanceNoticeVariants(document, "panel")
		if len(panels) != 1 {
			t.Fatalf("%s: expected one instance notice panel, got %d", path, len(panels))
		}
		if got, want := instanceNoticeText(t, panels[0]), "Your data is stored on the server at diary.example.test."; got != want {
			t.Fatalf("%s: expected the panel to open with %q, got %q", path, want, got)
		}
	}
}

// TestInstanceDataNoticePanelFallsBackWithoutAHost keeps the host-less sentence
// when the component gets no host, rather than "the server at ." or a Go format
// artefact. The request path always carries one (the test transport fills in
// localhost), so the component is executed directly.
func TestInstanceDataNoticePanelFallsBackWithoutAHost(t *testing.T) {
	t.Parallel()

	manager, err := i18n.NewManager("en")
	if err != nil {
		t.Fatalf("new i18n manager: %v", err)
	}
	source, err := templates.Files.ReadFile("components/instance_data_notice.html")
	if err != nil {
		t.Fatalf("read instance notice component: %v", err)
	}
	icons, err := templates.Files.ReadFile("components/icons.html")
	if err != nil {
		t.Fatalf("read icon component: %v", err)
	}
	component := template.Must(template.Must(template.New("notice").Funcs(newTemplateFuncMap()).Parse(string(source))).Parse(string(icons)))
	for _, variant := range []string{"panel", "settings"} {
		var rendered bytes.Buffer
		data := map[string]any{"Messages": manager.Messages("en"), "Variant": variant, "Host": ""}
		if err := component.ExecuteTemplate(&rendered, "instance_data_notice", data); err != nil {
			t.Fatalf("%s: execute instance notice: %v", variant, err)
		}
		roots := instanceNoticeVariants(mustParseHTMLDocument(t, rendered.String()), variant)
		if len(roots) != 1 {
			t.Fatalf("%s: expected one notice, got %d", variant, len(roots))
		}
		if got, want := instanceNoticeText(t, roots[0]), "Your data lives on this instance's server."; got != want {
			t.Fatalf("%s: expected the host-less sentence %q, got %q", variant, want, got)
		}
	}
}

// TestInstanceDataNoticeSettingsLineNamesTheHost pins the one fixed sentence in
// the settings data section for a signed-in owner: it names the host and links
// to the full panel on the privacy page.
func TestInstanceDataNoticeSettingsLineNamesTheHost(t *testing.T) {
	t.Parallel()

	document := fetchSettingsInstanceNoticePage(t, func(r *http.Request) { r.Host = "diary.example.test" })
	section := htmlFindElement(document, func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlAttr(node, "id") == "settings-data"
	})
	if section == nil {
		t.Fatal("expected the settings data section")
	}
	notices := instanceNoticeVariants(section, "settings")
	if len(notices) != 1 {
		t.Fatalf("expected one instance notice in the settings data section, got %d", len(notices))
	}
	if got, want := instanceNoticeText(t, notices[0]), "Your data is stored on the server at diary.example.test."; got != want {
		t.Fatalf("expected the settings sentence %q, got %q", want, got)
	}
	link := htmlFindElement(notices[0], func(node *html.Node) bool {
		return node.Type == html.ElementNode && htmlHasAttr(node, "data-instance-notice-link")
	})
	if link == nil || htmlAttr(link, "href") != "/privacy#instance-data-notice" {
		t.Fatalf("expected the settings sentence to link to the privacy page panel, got %v", link)
	}
	if got := len(instanceNoticeVariants(document, "settings")); got != 1 {
		t.Fatalf("expected the settings sentence only in the data section, got %d on the page", got)
	}
}

// TestInstanceDataNoticeEscapesAHostileHostInEveryPlacement repeats the
// sign-in line's hostile-host check for every other place the host is shown:
// the value reaches the page as text, adds no element, and an X-Forwarded-Host
// the test app does not trust never replaces it.
func TestInstanceDataNoticeEscapesAHostileHostInEveryPlacement(t *testing.T) {
	t.Parallel()

	const hostile = `x&lt;script&gt;&amp;'.example`
	hostileRequest := func(r *http.Request) {
		r.Host = hostile
		r.Header.Set("X-Forwarded-Host", "forwarded.example.test")
	}
	closed := onboardingTestAppOptions{registrationMode: services.RegistrationModeClosed}
	scripts := func(root *html.Node) int {
		return len(htmlFindElements(root, func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.Data == "script"
		}))
	}
	for _, page := range []struct {
		name, variant string
		fetch         func(func(*http.Request)) *html.Node
	}{
		{"closed register", "line", func(m func(*http.Request)) *html.Node {
			return fetchInstanceNoticePageWith(t, closed, "/register", m)
		}},
		{"register", "panel", func(m func(*http.Request)) *html.Node { return fetchInstanceNoticePage(t, "/register", m) }},
		{"privacy", "panel", func(m func(*http.Request)) *html.Node { return fetchInstanceNoticePage(t, "/privacy", m) }},
		{"settings", "settings", func(m func(*http.Request)) *html.Node { return fetchSettingsInstanceNoticePage(t, m) }},
	} {
		baseline := page.fetch(nil)
		document := page.fetch(hostileRequest)
		if got, want := scripts(document), scripts(baseline); got != want {
			t.Fatalf("%s: a hostile Host added %d script element(s)", page.name, got-want)
		}
		roots := instanceNoticeVariants(document, page.variant)
		if len(roots) != 1 {
			t.Fatalf("%s: expected one %s notice, got %d", page.name, page.variant, len(roots))
		}
		rendered := instanceNoticeText(t, roots[0])
		if !strings.Contains(rendered, hostile) {
			t.Fatalf("%s: expected the hostile host verbatim as text, got %q", page.name, rendered)
		}
		if strings.Contains(htmlNodeText(roots[0]), "forwarded.example.test") {
			t.Fatalf("%s: an untrusted X-Forwarded-Host must not be shown", page.name)
		}
		if children := htmlFindElements(roots[0], func(node *html.Node) bool {
			if node.Type != html.ElementNode {
				return false
			}
			switch node.Data {
			case "p", "span", "a", "div", "h2", "ul", "li":
				return false
			}
			return true
		}); len(children) != 0 {
			t.Fatalf("%s: the notice grew an unexpected element: %s", page.name, children[0].Data)
		}
	}
}

// TestInstanceDataNoticePanelNamesTheHostInEveryLocale pins the one
// placeholder the panel's opening sentence (shared with the settings line)
// carries, in every language.
func TestInstanceDataNoticePanelNamesTheHostInEveryLocale(t *testing.T) {
	t.Parallel()

	const host = "diary.example.test"
	for _, language := range []string{"en", "de", "es", "fr", "it", "ru"} {
		document := fetchInstanceNoticePage(t, "/privacy", func(r *http.Request) {
			r.Host = host
			r.Header.Set("Accept-Language", language)
		})
		panels := instanceNoticeVariants(document, "panel")
		if len(panels) != 1 {
			t.Fatalf("%s: expected one instance notice panel, got %d", language, len(panels))
		}
		rendered := instanceNoticeText(t, panels[0])
		if !strings.Contains(rendered, host) {
			t.Fatalf("%s: expected the panel to name the host, got %q", language, rendered)
		}
		if strings.Contains(rendered, "%!") || strings.Contains(rendered, "%s") || strings.Contains(rendered, "instance_notice.") {
			t.Fatalf("%s: the panel sentence carries a format artefact or raw key: %q", language, rendered)
		}
	}
}
