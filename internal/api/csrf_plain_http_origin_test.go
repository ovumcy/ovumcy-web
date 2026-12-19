package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/csrf"
)

// TestPlainHTTPOriginRefusalMirrorsTheTLSRefererCheck pins each answer of the
// plain-HTTP Origin/Referer layer for a request the middleware validates.
func TestPlainHTTPOriginRefusalMirrorsTheTLSRefererCheck(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		origin   string
		referers []string
		want     error
	}{
		"own origin header":            {origin: "http://example.com", want: nil},
		"no origin and no referer":     {want: nil},
		"null origin and no referer":   {origin: "null", want: csrf.ErrRefererNotFound},
		"null origin and two referers": {origin: "null", referers: []string{"http://example.com/a", "http://example.com/b"}, want: csrf.ErrRefererInvalid},
		"unparsable referer":           {origin: "null", referers: []string{"http://[::1"}, want: csrf.ErrRefererInvalid},
		"foreign referer":              {origin: "null", referers: []string{"http://evil.example/x"}, want: csrf.ErrRefererNoMatch},
		"own referer default port":     {origin: "null", referers: []string{"http://example.com:80/x"}, want: nil},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got error
			app := fiber.New()
			app.Post("/", func(c fiber.Ctx) error {
				got = plainHTTPOriginRefusal(c)
				return c.SendStatus(http.StatusNoContent)
			})
			request := httptest.NewRequest(http.MethodPost, "http://example.com/", nil)
			if testCase.origin != "" {
				request.Header.Set("Origin", testCase.origin)
			}
			for _, referer := range testCase.referers {
				request.Header.Add("Referer", referer)
			}
			if _, err := app.Test(request); err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			if !errors.Is(got, testCase.want) || (testCase.want == nil && got != nil) {
				t.Fatalf("plainHTTPOriginRefusal = %v, want %v", got, testCase.want)
			}
		})
	}
}

func TestSameHTTPHostFoldsTheSchemeDefaultPort(t *testing.T) {
	t.Parallel()
	if !sameHTTPHost("Example.com:443", "example.com", "https") {
		t.Fatal("expected :443 to fold away under https")
	}
	if sameHTTPHost("example.com:443", "example.com", "http") {
		t.Fatal("did not expect :443 to fold away under http")
	}
}
