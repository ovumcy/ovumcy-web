package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// A path that matches no route is chosen by the client up to the request header
// limit, and "/1" grows when it is masked as "/:id". The log line stays bounded,
// and the cut never exposes a token the masking would have hidden.
func TestSafeRequestLogPathBoundsAnUnroutedPath(t *testing.T) {
	loggedFor := func(t *testing.T, target string) string {
		t.Helper()
		app := fiber.New(fiber.Config{ReadBufferSize: 64 << 10})
		var logged string
		app.Use(func(c fiber.Ctx) error {
			logged = SafeRequestLogPath(c)
			return c.SendStatus(fiber.StatusNotFound)
		})
		response, err := app.Test(httptest.NewRequest("GET", target, nil))
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		_ = response.Body.Close()
		return logged
	}
	const marker = "...(truncated)"

	long := loggedFor(t, strings.Repeat("/1", 8000))
	if len(long) != maxLoggedRawPathBytes+len(marker) || !strings.HasPrefix(long, "/:id/:id/") || !strings.HasSuffix(long, marker) {
		t.Fatalf("a 16000-byte path logged %d bytes: %.60q", len(long), long)
	}

	if short := loggedFor(t, "/no/such/page"); short != "/no/such/page" {
		t.Fatalf("an ordinary unknown path logged as %q", short)
	}

	token := "Zk9" + strings.Repeat("aB3dE6gH", 5)
	straddling := loggedFor(t, "/"+strings.Repeat("a.b/", 254)+token)
	if strings.Contains(straddling, "Zk9") {
		t.Fatalf("the cut left the head of a token: %q", straddling[len(straddling)-60:])
	}

	if cut := truncateLogPath("/" + strings.Repeat("é", maxLoggedRawPathBytes)); !utf8.ValidString(cut) {
		t.Fatalf("the cut split a character: %q", cut[len(cut)-30:])
	}
	if exact := strings.Repeat("a", maxLoggedRawPathBytes); truncateLogPath(exact) != exact {
		t.Fatal("a path of exactly the bound was cut")
	}
}
