package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// ASVS V15.3.7: the export range comes from the query string and from nowhere
// else. A body beside the GET neither supplies a bound the URL leaves out nor
// replaces one it names.
func TestASVS_V15_3_7_ExportRangeIsReadFromTheQueryStringOnly(t *testing.T) {
	app := fiber.New()
	app.Get("/exprobe", func(c fiber.Ctx) error {
		from, to := exportRangeInputValues(c)
		cycles := "no cycles"
		if exportCyclesRequested(c) {
			cycles = "cycles"
		}
		return c.SendString(strings.Join([]string{from, to, cycles}, "|"))
	})

	const body = "from=2026-02-01&to=2026-02-28&cycles=1"
	for _, testCase := range []struct{ name, target, want string }{
		{"query", "/exprobe?from=2026-05-05&to=2026-05-25&cycles=on", "2026-05-05|2026-05-25|cycles"},
		{"body alone", "/exprobe", "||no cycles"},
		{"one bound in the query", "/exprobe?from=2026-05-05", "2026-05-05||no cycles"},
		{"repeated bound", "/exprobe?from=2026-05-05&from=2026-06-06", "2026-05-05||no cycles"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, testCase.target, strings.NewReader(body))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := mustAppResponse(t, app, request)
			if got := mustReadBodyString(t, response.Body); got != testCase.want {
				t.Fatalf("resolved %q, want %q", got, testCase.want)
			}
		})
	}
}
