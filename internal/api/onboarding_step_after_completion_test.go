package api

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestOnboardingStepAfterCompletionLandsOnTheDashboard: the request user still
// reads as not onboarded, but the account completed first (another tab), so the
// step's write matches no row. The owner lands on the dashboard in every format
// — never the save error, and no audit line, since nothing was written.
func TestOnboardingStepAfterCompletionLandsOnTheDashboard(t *testing.T) {
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	errNoRow := models.ErrUserOwnerRequired
	recent := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02")

	routes := []struct {
		name    string
		path    string
		body    string
		handler func(*Handler) fiber.Handler
	}{
		{"step 1", "/api/v1/onboarding/steps/1", "last_period_start=" + recent, func(h *Handler) fiber.Handler { return h.OnboardingStep1 }},
		{"step 1 skipped", "/api/v1/onboarding/steps/1", onboardingSkipFieldName + "=1", func(h *Handler) fiber.Handler { return h.OnboardingStep1 }},
		{"step 2", "/api/v1/onboarding/steps/2", "cycle_length=35&period_length=7", func(h *Handler) fiber.Handler { return h.OnboardingStep2 }},
	}
	formats := []struct {
		name    string
		headers map[string]string
		check   func(t *testing.T, response *http.Response)
	}{
		{"no-JS", map[string]string{"Accept": "text/html"}, func(t *testing.T, response *http.Response) {
			if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/dashboard" {
				t.Fatalf("expected 303 to /dashboard, got %d %q", response.StatusCode, response.Header.Get("Location"))
			}
		}},
		{"HTMX", map[string]string{"HX-Request": "true"}, func(t *testing.T, response *http.Response) {
			if response.StatusCode >= http.StatusMultipleChoices || response.Header.Get("HX-Redirect") != "/dashboard" {
				t.Fatalf("expected a 2xx HX-Redirect to /dashboard, got %d %q", response.StatusCode, response.Header.Get("HX-Redirect"))
			}
		}},
		{"JSON", map[string]string{"Accept": "application/json"}, func(t *testing.T, response *http.Response) {
			if response.StatusCode != http.StatusOK {
				t.Fatalf("expected 200, got %d", response.StatusCode)
			}
		}},
	}

	for _, route := range routes {
		for _, format := range formats {
			t.Run(route.name+"/"+format.name, func(t *testing.T) {
				completed := false
				repository := stubOnboardingRepository{
					findByID: func(context.Context, uint) (models.User, error) {
						return models.User{ID: 4, Role: models.RoleOwner, OnboardingCompleted: true, LastPeriodStart: &start}, nil
					},
					saveStep1:  func(context.Context, uint, time.Time) error { return errNoRow },
					saveStep2:  func(context.Context, uint, int, int, bool, bool, string) error { return errNoRow },
					clearStart: func(context.Context, uint) error { return errNoRow },
					complete: func(context.Context, uint, *time.Time, time.Time, bool, string, string) error {
						completed = true
						return nil
					},
				}
				handler := &Handler{auditLogEnabled: true, location: time.UTC, onboardingSvc: services.NewOnboardingService(repository)}
				app := fiber.New()
				app.Post(route.path, func(c fiber.Ctx) error {
					c.Locals(contextUserKey, &models.User{ID: 4, Role: models.RoleOwner})
					return c.Next()
				}, route.handler(handler))

				originalWriter := log.Writer()
				defer log.SetOutput(originalWriter)
				var output bytes.Buffer
				log.SetOutput(&output)

				request := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.body))
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				for key, value := range format.headers {
					request.Header.Set(key, value)
				}
				response, err := app.Test(request, testConfigNoTimeout)
				if err != nil {
					t.Fatalf("request: %v", err)
				}
				defer func() { _ = response.Body.Close() }()

				format.check(t, response)
				if completed {
					t.Fatal("expected a step on a completed account to complete nothing")
				}
				if strings.Contains(output.String(), "outcome=") {
					t.Fatalf("expected no mutation audit for a step that wrote nothing, got %q", output.String())
				}
			})
		}
	}
}
