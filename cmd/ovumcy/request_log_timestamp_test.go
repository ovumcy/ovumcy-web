package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// A request-log line names its instant: RFC 3339 in UTC, not a bare local
// time of day.
func TestRequestLogLineStartsWithAnRFC3339UTCTimestamp(t *testing.T) {
	var out bytes.Buffer
	app := fiber.New()
	app.Use(newRequestLogger(&out))
	app.Get("/ping", func(c fiber.Ctx) error { return c.SendStatus(http.StatusNoContent) })

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/ping", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = response.Body.Close()

	stamp, _, found := strings.Cut(out.String(), " | ")
	if !found {
		t.Fatalf("unexpected log line %q", out.String())
	}
	parsed, err := time.Parse(time.RFC3339, stamp)
	if err != nil || !strings.HasSuffix(stamp, "Z") || parsed.Location() != time.UTC {
		t.Fatalf("timestamp %q is not RFC 3339 UTC (err %v)", stamp, err)
	}
}
