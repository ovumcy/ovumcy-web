package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	fiberlog "github.com/gofiber/fiber/v3/log"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/logstamp"
)

// The tests here are not parallel: the log format is process state.

func useJSONLogs(t *testing.T) {
	t.Helper()
	logstamp.SetJSON(true)
	t.Cleanup(func() { logstamp.SetJSON(false) })
}

// jsonLogLines decodes a captured stream, holding every line to one object.
func jsonLogLines(t *testing.T, captured string) []map[string]any {
	t.Helper()
	if !strings.HasSuffix(captured, "\n") {
		t.Fatalf("the stream does not end in a newline: %q", captured)
	}
	var entries []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(captured, "\n"), "\n") {
		decoder := json.NewDecoder(strings.NewReader(line))
		entry := map[string]any{}
		if err := decoder.Decode(&entry); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		if _, err := decoder.Token(); err != io.EOF {
			t.Fatalf("data after the object in %q", line)
		}
		entries = append(entries, entry)
	}
	return entries
}

func TestASVS_V16_2_4_ConfigureLogFormat(t *testing.T) {
	t.Cleanup(func() {
		logstamp.SetJSON(false)
		fiberlog.SetOutput(os.Stderr)
	})

	for _, value := range []string{"", "text", "JSON"} {
		var framework bytes.Buffer
		t.Setenv("LOG_FORMAT", value)
		logstamp.SetJSON(false)
		fiberlog.SetOutput(io.Discard)

		if err := configureLogFormat(&framework); err != nil {
			t.Fatalf("LOG_FORMAT=%q refused: %v", value, err)
		}
		fiberlog.Warn("framework line")

		if wantJSON := value == "JSON"; logstamp.JSON() != wantJSON {
			t.Fatalf("LOG_FORMAT=%q left JSON mode %t", value, logstamp.JSON())
		}
		if value != "JSON" {
			if framework.Len() != 0 {
				t.Fatalf("LOG_FORMAT=%q moved the framework logger: %q", value, framework.String())
			}
			continue
		}
		entries := jsonLogLines(t, framework.String())
		if message, _ := entries[0]["message"].(string); len(entries) != 1 || entries[0]["stream"] != "app" || !strings.HasSuffix(message, "framework line") {
			t.Fatalf("unexpected framework entry: %v", entries)
		}
	}

	t.Setenv("LOG_FORMAT", "yaml")
	logstamp.SetJSON(false)
	err := configureLogFormat(io.Discard)
	if err == nil || !strings.Contains(err.Error(), `LOG_FORMAT="yaml"`) || !strings.Contains(err.Error(), "text or json") {
		t.Fatalf("an unknown LOG_FORMAT must refuse the start, naming key, value and choices: %v", err)
	}
}

// main() cannot run under go test, so the wiring is read from its source: the
// format is applied once, after the log writer is installed and before the
// first CLI dispatch.
func TestASVS_V16_2_4_MainAppliesTheLogFormatBeforeTheCLIDispatch(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	positions := map[string][]int{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "main" || fn.Recv != nil {
			continue
		}
		for index, stmt := range fn.Body.List {
			ast.Inspect(stmt, func(node ast.Node) bool {
				if call, ok := node.(*ast.CallExpr); ok {
					switch called := call.Fun.(type) {
					case *ast.Ident:
						positions[called.Name] = append(positions[called.Name], index)
					case *ast.SelectorExpr:
						positions[called.Sel.Name] = append(positions[called.Sel.Name], index)
					}
				}
				return true
			})
		}
	}
	output, configure, dispatch := positions["SetOutput"], positions["mustConfigureLogFormat"], positions["tryRunCLICommand"]
	if len(output) != 1 || len(configure) != 1 || len(dispatch) != 1 || output[0] >= configure[0] || configure[0] >= dispatch[0] {
		t.Fatalf("want SetOutput, mustConfigureLogFormat, tryRunCLICommand once each in that order; got %v, %v, %v", output, configure, dispatch)
	}
}

// One request with a feed token, a date and a forged field in its path, through
// the production request logger in both formats.
func TestASVS_V16_2_4_JSONRequestLogMasksWhatTheTextLineMasks(t *testing.T) {
	handler, database := newRateLimitTestHandlerAndDB(t)
	owner := seedOwner(t, db.NewRepositories(database), "json-access-log@example.com", 14)
	token := armCalendarFeedToken(t, database, owner.ID)

	// The last route takes measurably long, so its latency field has a floor.
	const delay = 40 * time.Millisecond
	requests := []string{
		api.CalendarFeedRateLimitPrefix + "/" + token + ".ics",
		"/api/v1/days/2026-03-04",
		"/nowhere/%22stream%22:%22audit%22",
		"/slow",
	}
	serve := func() string {
		var accessLog bytes.Buffer
		app := fiber.New(fiberConfig(proxySettings{}, handler))
		app.Use(newRequestLogger(&accessLog))
		app.Get("/slow", func(c fiber.Ctx) error {
			time.Sleep(delay)
			return nil
		})
		app.Use(handler.LanguageMiddleware)
		api.RegisterRoutes(app, handler)
		app.Use(handler.NotFound)
		for _, path := range requests {
			response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
			if err != nil {
				t.Fatalf("GET %s: %v", path, err)
			}
			_ = response.Body.Close()
		}
		return accessLog.String()
	}

	textLines := strings.Split(strings.TrimSuffix(serve(), "\n"), "\n")
	useJSONLogs(t)
	captured := serve()
	entries := jsonLogLines(t, captured)
	if len(textLines) != len(requests) || len(entries) != len(requests) {
		t.Fatalf("want one line per request, got text %d and JSON %d:\n%s", len(textLines), len(entries), captured)
	}
	for _, secret := range []string{token, token[:16], token[16:], "2026-03-04", "json-access-log@example.com"} {
		if strings.Contains(captured, secret) {
			t.Fatalf("the JSON request log carries %q:\n%s", secret, captured)
		}
	}
	for index, entry := range entries {
		columns := strings.Split(textLines[index], " | ")
		if len(columns) != 6 {
			t.Fatalf("unexpected text line %q", textLines[index])
		}
		status, _ := entry["status"].(float64)
		latency, _ := entry["latency"].(string)
		took, err := time.ParseDuration(latency)
		if len(entry) != 7 || entry["stream"] != "access" || status < 200 || err != nil {
			t.Fatalf("unexpected access entry %v", entry)
		}
		if requests[index] == "/slow" && took < delay/2 {
			t.Fatalf("the latency of a request held for %s reads %s", delay, took)
		}
		if entry["method"] != columns[3] || entry["path"] != columns[4] || entry["error"] != columns[5] {
			t.Fatalf("the JSON entry %v differs from the text line %q", entry, textLines[index])
		}
	}
	if path, _ := entries[2]["path"].(string); !strings.Contains(path, "audit") {
		t.Fatalf("the forged field must stay inside path, got %v", entries[2])
	}
}

// With the audit stream off, the short account line is an app entry whole.
func TestJSONLogCarriesTheShortAccountLine(t *testing.T) {
	handler := &api.Handler{}
	useJSONLogs(t)

	var captured bytes.Buffer
	previous, flags := log.Writer(), log.Flags()
	log.SetOutput(logstamp.Writer{Out: &captured})
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previous)
		log.SetFlags(flags)
	})

	app := fiber.New()
	app.Get("/probe", func(c fiber.Ctx) error {
		handler.LogSecurityEvent(c, "auth.login", "denied", api.SecurityEventField{Key: "reason", Value: "invalid credentials"})
		return nil
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/probe", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("probe request: %v", err)
	}
	_ = response.Body.Close()

	entries := jsonLogLines(t, captured.String())
	const want = `account event: action="auth.login" outcome="denied" reason="invalid credentials"`
	if len(entries) != 1 || entries[0]["stream"] != "app" || entries[0]["message"] != want {
		t.Fatalf("want one app entry %q, got %v", want, entries)
	}
}

// Both emitters of security events, through the standard logger.
func TestASVS_V16_2_4_JSONSecurityEventsFromBothEmitters(t *testing.T) {
	handler, _ := newRateLimitTestHandlerAndDB(t)
	useJSONLogs(t)

	var captured bytes.Buffer
	// As main() wires it: no flags, so the entry is the message alone.
	previous, flags := log.Writer(), log.Flags()
	log.SetOutput(logstamp.Writer{Out: &captured})
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previous)
		log.SetFlags(flags)
	})

	app := fiber.New()
	const value = "a \"quoted\"\nsecond | k=v — ü"
	app.Get("/probe", func(c fiber.Ctx) error {
		handler.LogSecurityEvent(c, "probe.action", "success", api.SecurityEventField{Key: "detail", Value: value})
		return nil
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/probe", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("probe request: %v", err)
	}
	_ = response.Body.Close()

	store := newAuditedBoundedTokenStore(1, true)
	for _, key := range []string{"first", "second"} {
		if err := store.Set(key, []byte("v"), 0); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}

	entries := jsonLogLines(t, captured.String())
	if len(entries) != 2 {
		t.Fatalf("want two audit entries, got:\n%s", captured.String())
	}
	for index, want := range []map[string]string{
		{"action": "probe.action", "detail": value, "path": "/probe"},
		{"action": "csrf.token_store", "outcome": "live_evicted", "count": "1"},
	} {
		event, _ := entries[index]["event"].(map[string]any)
		if entries[index]["stream"] != "audit" || entries[index]["message"] != "security event" {
			t.Fatalf("entry %d is not an audit entry: %v", index, entries[index])
		}
		for key, expected := range want {
			if event[key] != expected {
				t.Errorf("event.%s = %q, want %q", key, event[key], expected)
			}
		}
	}
}
