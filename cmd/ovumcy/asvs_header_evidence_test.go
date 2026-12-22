package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// headerEvidence sends requests to the production app as an HTTPS deployment
// configures it and holds every answer to the same header rules.
type headerEvidence struct {
	t        *testing.T
	address  string
	statuses map[int]int
	types    map[string]int
	cookies  map[string]int
}

func newHeaderEvidenceApp(t *testing.T, budget int) (*fiber.App, *api.Handler, *gorm.DB) {
	t.Helper()
	originalWriter := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(originalWriter) })
	handler, database := newRateLimitTestHandlerAndDBWith(t, time.UTC, true)
	return newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		CookieSecure:    true,
		HSTSEnabled:     true,
		RateLimits:      uniformRateLimits(t, budget, time.Hour),
	}, handler), handler, database
}

func newHeaderEvidence(t *testing.T, app *fiber.App) *headerEvidence {
	t.Helper()
	return &headerEvidence{
		t: t, address: listenRawTestApp(t, app),
		statuses: map[int]int{}, types: map[string]int{}, cookies: map[string]int{},
	}
}

// send writes one request with the given extra header lines and checks the answer.
func (evidence *headerEvidence) send(method, path, body string, headers ...string) (int, string) {
	evidence.t.Helper()
	conn, err := net.Dial("tcp", evidence.address)
	if err != nil {
		evidence.t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	lines := append([]string{method + " " + path + " HTTP/1.1", "Host: app.example.com", "Connection: close"}, headers...)
	if body != "" {
		lines = append(lines, fmt.Sprintf("Content-Length: %d", len(body)))
	}
	if _, err := io.WriteString(conn, strings.Join(lines, "\r\n")+"\r\n\r\n"+body); err != nil {
		evidence.t.Fatalf("%s %s: %v", method, path, err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		evidence.t.Fatalf("%s %s: read the answer: %v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		evidence.t.Fatalf("%s %s: read the body: %v", method, path, err)
	}
	evidence.check(fmt.Sprintf("%s %s -> %d", method, path, response.StatusCode), response, string(answer))
	return response.StatusCode, string(answer)
}

func (evidence *headerEvidence) check(name string, response *http.Response, body string) {
	evidence.t.Helper()
	evidence.statuses[response.StatusCode]++
	for header, want := range map[string]string{
		"Strict-Transport-Security": "max-age=31536000; includeSubDomains",
		"Content-Security-Policy":   contentSecurityPolicyDefault,
	} {
		if got := response.Header.Values(header); len(got) != 1 || got[0] != want {
			evidence.t.Errorf("%s: %s is %q, want it once as %q", name, header, got, want)
		}
	}
	for _, cookie := range response.Cookies() {
		evidence.cookies[cookie.Name]++
		hostOnly := strings.HasPrefix(cookie.Name, "__Host-") && cookie.Path == "/"
		narrow := strings.HasPrefix(cookie.Name, "__Secure-") && cookie.Path != "/" && cookie.Path != ""
		// The names used before the prefixes are only ever deleted.
		if !cookie.Secure || cookie.Domain != "" || !hostOnly && !narrow && !cookieIsExpired(cookie) {
			evidence.t.Errorf("%s: cookie %s: Secure %t, Path %q, Domain %q", name, cookie.Name, cookie.Secure, cookie.Path, cookie.Domain)
		}
	}
	if body == "" {
		return
	}
	mediaType, parameters, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		evidence.t.Errorf("%s: Content-Type %q: %v", name, response.Header.Get("Content-Type"), err)
		return
	}
	evidence.types[mediaType]++
	if found := contentOf(body); !strings.Contains(found, "|"+mediaType+"|") {
		evidence.t.Errorf("%s: Content-Type %s on a body that is %s: %.80q", name, mediaType, found, body)
	}
	isText := strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "xml") || mediaType == "application/json"
	if isText && !strings.EqualFold(parameters["charset"], "utf-8") {
		evidence.t.Errorf("%s: %s names no UTF-8 charset", name, mediaType)
	}
}

// contentOf names the media types a body may honestly be sent as.
func contentOf(body string) string {
	head := strings.ToLower(strings.TrimSpace(body[:min(len(body), 512)]))
	switch {
	case strings.HasPrefix(body, "\x89PNG"):
		return "|image/png|"
	case strings.HasPrefix(body, "\x00\x00\x01\x00"):
		return "|image/x-icon|image/vnd.microsoft.icon|"
	case strings.HasPrefix(body, "BEGIN:VCALENDAR"):
		return "|text/calendar|"
	case json.Valid([]byte(body)):
		return "|application/json|application/manifest+json|"
	case strings.HasPrefix(head, "<svg"), strings.HasPrefix(head, "<?xml"):
		return "|image/svg+xml|"
	case strings.HasPrefix(head, "<"):
		return "|text/html|"
	default:
		return "|text/plain|text/css|text/javascript|text/csv|text/markdown|"
	}
}

// ASVS V3.3.1, V3.3.3, V3.4.1, V3.4.3, V4.1.1: over every parameterless page and
// API read, every static file and each class of refusal, the answer carries
// HSTS and the content security policy, its Content-Type matches its body, and
// every cookie is Secure and prefixed.
func TestASVS_V3_4_1_EveryAnswerCarriesTheHeaderRules(t *testing.T) {
	app, _, database := newHeaderEvidenceApp(t, 100000)
	session := loginOnProductionStackNamed(t, app, database, "header-evidence@example.com", "__Host-ovumcy_csrf", "__Host-ovumcy_auth")
	var user models.User
	if err := database.First(&user).Error; err != nil {
		t.Fatalf("find the owner: %v", err)
	}
	feed := api.CalendarFeedRateLimitPrefix + "/" + armCalendarFeedToken(t, database, user.ID) + ".ics"
	evidence := newHeaderEvidence(t, app)

	today := time.Now().UTC().Format(time.DateOnly)
	paths := []string{"/calendar/day/" + today, "/api/v1/days/" + today, feed, api.CalendarFeedRateLimitPrefix + "/unknown.ics", "/absent", "/api/v1/absent", "/static/absent.js", "/static/"}
	for _, route := range app.GetRoutes(true) {
		if route.Method == http.MethodGet && !strings.ContainsAny(route.Path, ":*") {
			paths = append(paths, route.Path)
		}
	}
	if err := fs.WalkDir(embeddedStaticAssets(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			paths = append(paths, "/static/"+path)
		}
		return err
	}); err != nil {
		t.Fatalf("walk the static files: %v", err)
	}
	for _, path := range paths {
		for _, accept := range []string{"text/html", "application/json"} {
			evidence.send(http.MethodGet, path, "", "Accept: "+accept)
			evidence.send(http.MethodGet, path, "", "Accept: "+accept, "Cookie: "+session)
		}
	}
	if status, _ := evidence.send(http.MethodGet, feed, ""); status != http.StatusOK {
		t.Errorf("the calendar feed answers %d, want its file", status)
	}

	// Bytes the server refuses to read could reset the connection before its
	// answer is read, so the oversized body is announced and not sent.
	trailers := make([]string, 17)
	for i := range trailers {
		trailers[i] = fmt.Sprintf("X-T%d", i)
	}
	for _, refusal := range []struct {
		method, path, body string
		headers            []string
		want               int
	}{
		{http.MethodHead, "/login", "", nil, http.StatusOK},
		{http.MethodPost, "/api/v1/sessions", "{}", []string{"Content-Type: application/json"}, http.StatusForbidden},
		{http.MethodPost, "/api/v1/sessions", "", []string{fmt.Sprintf("Content-Length: %d", maxOrdinaryRequestBodyBytes+1)}, http.StatusRequestEntityTooLarge},
		{http.MethodGet, "/login", "", []string{"Trailer: " + strings.Join(trailers, ", ")}, http.StatusRequestHeaderFieldsTooLarge},
		{http.MethodGet, "/login", "", []string{"Content-Length: x"}, http.StatusBadRequest},
		{"PROPFIND", "/login", "", nil, http.StatusNotImplemented},
	} {
		if status, _ := evidence.send(refusal.method, refusal.path, refusal.body, refusal.headers...); status != refusal.want {
			t.Errorf("%s %s answers %d, want %d", refusal.method, refusal.path, status, refusal.want)
		}
	}

	connection, err := database.DB()
	if err != nil {
		t.Fatalf("database handle: %v", err)
	}
	_ = connection.Close()
	for _, path := range []string{"/dashboard", "/api/v1/users/current"} {
		if status, _ := evidence.send(http.MethodGet, path, "", "Cookie: "+session); status < http.StatusInternalServerError {
			t.Errorf("GET %s answers %d without its database", path, status)
		}
	}

	limited, _, _ := newHeaderEvidenceApp(t, 1)
	limitedEvidence := newHeaderEvidence(t, limited)
	limitedEvidence.send(http.MethodGet, "/api/v1/users/current", "", "Accept: application/json")
	if status, _ := limitedEvidence.send(http.MethodGet, "/api/v1/users/current", "", "Accept: application/json"); status != http.StatusTooManyRequests {
		t.Errorf("the request past the budget answers %d", status)
	}

	t.Logf("statuses %v; types %v; cookies %v", evidence.statuses, evidence.types, evidence.cookies)
	for _, mediaType := range []string{"text/html", "application/json", "text/csv", "text/calendar", "text/plain", "text/css", "text/javascript", "image/svg+xml", "image/png", "application/manifest+json"} {
		if evidence.types[mediaType] == 0 {
			t.Errorf("no answer was %s", mediaType)
		}
	}
	if len(evidence.cookies) == 0 {
		t.Error("no answer set a cookie")
	}
}

// ASVS V3.4.3: the policy names no plugin and no base element, and no source
// that would let markup carry its own script.
func TestASVS_V3_4_3_ThePolicyRefusesInlineScriptPluginsAndBase(t *testing.T) {
	for _, directive := range []string{"object-src 'none'", "base-uri 'none'", "default-src 'self'", "script-src 'self'"} {
		if !strings.Contains("; "+contentSecurityPolicyDefault+";", "; "+directive+";") {
			t.Errorf("the policy lacks %q", directive)
		}
	}
	if strings.Contains(contentSecurityPolicyDefault, "unsafe-") {
		t.Errorf("the policy allows an unsafe source: %s", contentSecurityPolicyDefault)
	}
}

// ASVS V13.4.4: a TRACE request is refused on every kind of path, and the answer
// repeats nothing of the request.
func TestASVS_V13_4_4_TraceIsRefusedAndEchoesNothing(t *testing.T) {
	app, _, _ := newHeaderEvidenceApp(t, 100000)
	evidence := newHeaderEvidence(t, app)
	for _, path := range []string{"/", "/login", "/dashboard", "/healthz", "/api/v1/users/current", "/static/js/app.js", "/absent"} {
		status, body := evidence.send(http.MethodTrace, path, "", "Cookie: canary=tracecanary", "X-Canary: tracecanary")
		if status < http.StatusBadRequest {
			t.Errorf("TRACE %s answers %d", path, status)
		}
		if strings.Contains(body, "tracecanary") {
			t.Errorf("TRACE %s repeats the request: %.200q", path, body)
		}
	}
}
